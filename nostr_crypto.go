package main

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip44"
	"fiatjaf.com/nostr/nip59"
)

// maxWrap is the largest encrypted message to accept, in bytes.
const maxWrap = 64 << 10

// parseNostrKey reads a private key in hex. Its errors never include the key.
func parseNostrKey(s string) (nostr.SecretKey, error) {
	var sk nostr.SecretKey
	bad := errors.New("NOSTR_KEY must be a private key as 64 hex characters")
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != len(sk) {
		return sk, bad
	}
	copy(sk[:], raw)
	if _, err := nip44.GenerateConversationKey(sk.Public(), sk); err != nil {
		return sk, bad
	}
	return sk, nil
}

func nostrDecrypt(sk nostr.SecretKey, from nostr.PubKey, text string) (string, error) {
	key, err := nip44.GenerateConversationKey(from, sk)
	if err != nil {
		return "", errors.New("bad public key") // the library's error includes the private key
	}
	return nip44.Decrypt(text, key)
}

func nostrEncrypt(sk nostr.SecretKey, to nostr.PubKey, text string) (string, error) {
	key, err := nip44.GenerateConversationKey(to, sk)
	if err != nil {
		return "", errors.New("bad public key")
	}
	return nip44.Encrypt(text, key)
}

// parseEvent reads an event written by a stranger. The library's own parser
// uses unsafe code on the raw text, so this one does not rely on it.
func parseEvent(text string) (nostr.Event, error) {
	var in struct {
		PubKey    string     `json:"pubkey"`
		CreatedAt int64      `json:"created_at"`
		Kind      uint16     `json:"kind"`
		Tags      [][]string `json:"tags"`
		Content   string     `json:"content"`
		Sig       string     `json:"sig"`
	}
	if err := json.Unmarshal([]byte(text), &in); err != nil {
		return nostr.Event{}, err
	}
	e := nostr.Event{CreatedAt: nostr.Timestamp(in.CreatedAt), Kind: nostr.Kind(in.Kind), Content: in.Content, Tags: nostr.Tags{}}
	pub, err := hex.DecodeString(in.PubKey)
	if err != nil || len(pub) != len(e.PubKey) {
		return nostr.Event{}, errors.New("bad pubkey")
	}
	copy(e.PubKey[:], pub)
	if in.Sig != "" {
		sig, err := hex.DecodeString(in.Sig)
		if err != nil || len(sig) != len(e.Sig) {
			return nostr.Event{}, errors.New("bad signature")
		}
		copy(e.Sig[:], sig)
	}
	for _, tag := range in.Tags {
		e.Tags = append(e.Tags, nostr.Tag(tag))
	}
	e.ID = e.GetID()
	return e, nil
}

// openWrap decrypts a NIP-17 message to sk and checks who wrote it.
func openWrap(sk nostr.SecretKey, wrap nostr.Event) (rumor nostr.Event, err error) {
	// A message that crashed the process would be delivered again after the
	// restart, and crash it again.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	switch {
	case wrap.Kind != nostr.KindGiftWrap:
		return rumor, errors.New("not a gift wrap")
	case len(wrap.Content) > maxWrap:
		return rumor, errors.New("too large")
	case !wrap.CheckID() || !wrap.VerifySignature():
		return rumor, errors.New("bad wrap signature")
	}
	text, err := nostrDecrypt(sk, wrap.PubKey, wrap.Content)
	if err != nil {
		return rumor, err
	}
	seal, err := parseEvent(text)
	if err != nil {
		return rumor, err
	}
	if seal.Kind != nostr.KindSeal || len(seal.Tags) != 0 || !seal.VerifySignature() {
		return rumor, errors.New("bad seal")
	}
	if text, err = nostrDecrypt(sk, seal.PubKey, seal.Content); err != nil {
		return rumor, err
	}
	if rumor, err = parseEvent(text); err != nil {
		return nostr.Event{}, err
	}
	me := sk.Public()
	switch {
	case rumor.PubKey != seal.PubKey:
		return nostr.Event{}, errors.New("the author did not sign it")
	case rumor.PubKey == me:
		return nostr.Event{}, errors.New("written by this server")
	case rumor.Kind != nostr.KindDirectMessage:
		return nostr.Event{}, errors.New("not a text message")
	}
	toMe := false
	for _, tag := range rumor.Tags {
		if len(tag) < 2 || tag[0] != "p" || tag[1] == rumor.PubKey.Hex() {
			continue
		}
		if tag[1] != me.Hex() {
			return nostr.Event{}, errors.New("a group message")
		}
		toMe = true
	}
	if !toMe {
		return nostr.Event{}, errors.New("not addressed to this server")
	}
	return rumor, nil
}

// wrapAnswer encrypts the answer to m. The inner event depends only on the
// message and the answer, so an app can hide a copy that is sent twice.
func wrapAnswer(sk nostr.SecretKey, m Message) (nostr.Event, error) {
	to, err := nostr.PubKeyFromHex(m.Nostr.PubKey)
	if err != nil {
		return nostr.Event{}, err
	}
	rumor := nostr.Event{
		PubKey:    sk.Public(),
		CreatedAt: nostr.Timestamp(m.Answer.AnsweredAt.Unix()),
		Kind:      nostr.KindDirectMessage,
		Tags:      nostr.Tags{{"p", to.Hex()}, {"e", m.Nostr.EventID}},
		Content:   m.Answer.Text,
	}
	rumor.SetID()
	return nip59.GiftWrap(rumor, to,
		func(text string) (string, error) { return nostrEncrypt(sk, to, text) },
		func(e *nostr.Event) error { return e.Sign(sk) },
		nil)
}

// dmID is the message id for a Nostr event. The same event always gets the
// same id, so it cannot be stored twice.
func dmID(event nostr.ID) string {
	sum := sha256.Sum256(slices.Concat([]byte("nostr:"), event[:]))
	return "m_" + strings.ToLower(base32.StdEncoding.EncodeToString(sum[:])[:26])
}
