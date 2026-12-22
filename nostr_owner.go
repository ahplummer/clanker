package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

const (
	// forwardWindow is how old an unanswered message may be and still be
	// forwarded, such as after an outage or when forwarding is first turned on.
	forwardWindow = 7 * 24 * time.Hour

	maxNoticeTries = 20
)

// notice is a short direct message to the owner about their answers.
type notice struct {
	text  string
	at    time.Time
	tries int
}

// parseOwner reads NOSTR_OWNER, a public key as npub or hex.
func parseOwner(s string) (nostr.PubKey, error) {
	if pk, err := nostr.PubKeyFromHex(s); err == nil {
		return pk, nil
	}
	if strings.HasPrefix(s, "npub1") {
		if _, v, err := nip19.Decode(s); err == nil {
			if pk, ok := v.(nostr.PubKey); ok {
				return pk, nil
			}
		}
	}
	// It may be a private key by mistake, so do not repeat it.
	return nostr.PubKey{}, errors.New("NOSTR_OWNER must be a public key: an npub, or 64 hex characters")
}

func (b *nostrBot) hasOwner() bool { return b.owner != nostr.PubKey{} }

// canAnswer reports whether m is one that the owner answers over Nostr.
func (b *nostrBot) canAnswer(m Message) bool {
	return m.Nostr != nil && m.Nostr.PubKey != b.owner.Hex()
}

// messageCode is the short name of a message in the chat with the owner.
func messageCode(id string) string { return "#" + strings.TrimPrefix(id, "m_")[:4] }

// oneLine makes a name from a stranger safe to put in a heading.
func oneLine(s string) string { return strings.Join(strings.Fields(printable(s)), " ") }

func senderOf(m Message) string { return cmp.Or(oneLine(m.FromName), "unnamed") }

func forwardText(m Message) string {
	code := messageCode(m.ID)
	return fmt.Sprintf("%s from %s\n\n%s\n\nTo answer, reply to this message, or start with %s.", code, senderOf(m), printable(m.Body), code)
}

// forward sends a new direct message on to the owner, unless that was done
// before. Messages that came over MCP go to the owner through Telegram.
func (b *nostrBot) forward(ctx context.Context, m Message, now time.Time) error {
	if !b.canAnswer(m) || m.Answer != nil || now.Sub(m.ReceivedAt) > forwardWindow {
		return nil
	}
	d, err := b.inbox.store.delivery(m.ID, forwardFile)
	if err != nil {
		return err
	}
	if d.Status == "" {
		d = Delivery{Status: "waiting", FirstTry: now.UTC()}
	}
	if !d.due(now) {
		return nil
	}
	// The time and text do not depend on when this runs, so an app can hide a
	// copy that is sent twice.
	rumor, wrap, err := wrapDM(b.sk, b.owner, forwardText(m), m.ReceivedAt, nil)
	if err == nil {
		err = b.deliver(ctx, b.owner.Hex(), wrap)
	}
	d.EventIDs = []string{rumor.ID.Hex(), wrap.ID.Hex()}
	d.tried(err, now)
	log.Printf("nostr: forward %s: %s %q", m.ID, d.Status, d.Error)
	return b.inbox.store.putDelivery(m.ID, forwardFile, d)
}

// tell queues a notice for the owner.
func (b *nostrBot) tell(now time.Time, format string, args ...any) {
	b.noticeMu.Lock()
	defer b.noticeMu.Unlock()
	b.notices = append(b.notices, notice{text: fmt.Sprintf(format, args...), at: now})
}

// sendNotices sends what was queued. Notices are lost in a restart; the answers
// that they are about are not.
func (b *nostrBot) sendNotices(ctx context.Context) {
	b.noticeMu.Lock()
	queue := b.notices
	b.notices = nil
	b.noticeMu.Unlock()
	for i, n := range queue {
		_, wrap, err := wrapDM(b.sk, b.owner, n.text, n.at, nil)
		if err == nil {
			err = b.deliver(ctx, b.owner.Hex(), wrap)
		}
		if err == nil {
			continue
		}
		log.Printf("nostr: could not send a notice: %q", err.Error())
		// The owner's relays are down, so the rest would fail too.
		rest := slices.Clone(queue[i:])
		if rest[0].tries++; rest[0].tries >= maxNoticeTries {
			rest = rest[1:]
		}
		b.noticeMu.Lock()
		b.notices = append(rest, b.notices...)
		b.noticeMu.Unlock()
		return
	}
}

var codeRe = regexp.MustCompile(`(?i)^#([a-z0-9]{4})(?:[\s:,]+|$)`)

// ownerSays handles a direct message from the owner: an answer to a message
// that was forwarded. It returns an error only if trying again could help.
func (b *nostrBot) ownerSays(rumor nostr.Event, now time.Time) error {
	msgs, err := b.inbox.all()
	if err != nil {
		return err
	}
	text := strings.TrimSpace(rumor.Content)
	target, text, err := b.answerTarget(msgs, rumor, text)
	if err != nil {
		return err
	}
	if target == nil {
		b.tell(now, "I could not tell which message that answers, so nothing was sent. Reply to one of the forwarded messages, or start with its code, such as: #abcd Yes.")
		return nil
	}
	code := messageCode(target.ID)
	if text == "" {
		b.tell(now, "%s: the answer was empty, so nothing was sent.", code)
		return nil
	}
	before, saved, err := b.inbox.answerAt(target.ID, text, rumor.CreatedAt.Time())
	switch {
	case err != nil:
		return err
	case !saved:
		b.tell(now, "%s already has a newer answer, so this one was not used.", code)
		return nil
	}
	log.Printf("nostr: the owner answered %s", target.ID)
	b.tell(now, "%s: %s. Sending it to %s.", code, savedText(before), senderOf(*target))
	return nil
}

func savedText(before Message) string {
	if before.Answer != nil {
		return "Saved in place of the earlier answer"
	}
	return "Saved"
}

// answerTarget finds the one message that the owner is answering, and removes
// the code from the text. It returns nil if that is not certain: a guess could
// send a private answer to the wrong person.
func (b *nostrBot) answerTarget(msgs []Message, rumor nostr.Event, text string) (*Message, string, error) {
	if match := codeRe.FindStringSubmatch(text); match != nil {
		var found []Message
		for _, m := range msgs {
			if messageCode(m.ID) == "#"+strings.ToLower(match[1]) && b.canAnswer(m) {
				found = append(found, m)
			}
		}
		if len(found) == 1 {
			return &found[0], strings.TrimSpace(text[len(match[0]):]), nil
		}
		return nil, text, nil
	}

	// Apps mark the message being answered in different ways: an e tag, one of
	// several e tags marked "reply", or a q tag.
	var refs, marked []string
	for _, tag := range rumor.Tags {
		if len(tag) < 2 || (tag[0] != "e" && tag[0] != "q") {
			continue
		}
		refs = append(refs, tag[1])
		if tag[0] == "e" && len(tag) > 3 && tag[3] == "reply" {
			marked = append(marked, tag[1])
		}
	}
	if len(marked) > 0 {
		refs = marked
	}
	if len(refs) == 0 {
		return nil, text, nil
	}
	var found []Message
	for _, m := range msgs {
		d, err := b.inbox.store.delivery(m.ID, forwardFile)
		if err != nil {
			return nil, text, err
		}
		if slices.ContainsFunc(d.EventIDs, func(id string) bool { return slices.Contains(refs, id) }) {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		return nil, text, nil
	}
	return &found[0], text, nil
}
