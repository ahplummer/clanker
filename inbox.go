package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxBody         = 4000
	maxName         = 100
	maxSendsPerHour = 60
)

var (
	// Other servers have kinds of their own, such as receipt, so any word will do.
	messageKindRe = regexp.MustCompile(`^[a-z]{1,20}$`)
	messageIDRe   = regexp.MustCompile(`^m_[a-z0-9]{26}$`)

	errNoMessage = errors.New("no such message")
)

// Message is one message to the owner. Only a hash of the sender token is kept.
type Message struct {
	ID         string    `json:"message_id"`
	Kind       string    `json:"kind"`
	Body       string    `json:"body"`
	FromName   string    `json:"from_name"`
	About      string    `json:"about,omitempty"`
	ReplyTo    string    `json:"reply_to,omitempty"`
	TokenHash  string    `json:"token_hash"`
	ReceivedAt time.Time `json:"received_at"`
	Answer     *Answer   `json:"answer,omitempty"`
	Nostr      *NostrRef `json:"nostr,omitempty"` // set if it came over Nostr
}

// Answer is the owner's answer to a message.
type Answer struct {
	Text       string    `json:"text"`
	AnsweredAt time.Time `json:"answered_at"`
}

// Inbox validates messages and keeps them on disk.
type Inbox struct {
	store *fileStore
	// onMessage, if set, runs in the background after a message is stored.
	onMessage func(Message)
}

func openInbox(dir string) (*Inbox, error) {
	s, err := newFileStore(dir)
	return &Inbox{store: s}, err
}

// inputError is a problem with a message that its sender can fix.
type inputError struct{ error }

func newID(prefix string) string { return prefix + strings.ToLower(rand.Text()) }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validate(m Message, token string) error {
	switch {
	case !messageKindRe.MatchString(m.Kind):
		return errors.New("kind must be one lowercase word, such as question, lead, comment, correction or note")
	case m.Body == "" || utf8.RuneCountInString(m.Body) > maxBody:
		return fmt.Errorf("body must be 1 to %d characters", maxBody)
	case utf8.RuneCountInString(m.FromName) > maxName:
		return fmt.Errorf("from_name must be at most %d characters", maxName)
	case len(m.About) > maxName || len(m.ReplyTo) > maxName:
		return errors.New("about and reply_to must be item or message ids")
	case token != "" && (len(token) < 24 || len(token) > 200):
		return errors.New("sender_token must be 24 to 200 characters; leave it out to get a new one")
	}
	return nil
}

// add stores a message. It returns the message id and the sender token, which
// is new unless the caller passed one.
func (b *Inbox) add(m Message, token string) (string, string, error) {
	m.Body, m.FromName = strings.TrimSpace(m.Body), strings.TrimSpace(m.FromName)
	if err := validate(m, token); err != nil {
		return "", "", inputError{err}
	}
	now := time.Now().UTC().Truncate(time.Second)
	if !b.store.allowSend(now) {
		return "", "", inputError{errors.New("rate_limited: too many messages this hour; try again later")}
	}
	if token == "" {
		token = newID("st_")
	}
	m.ID, m.TokenHash, m.ReceivedAt = newID("m_"), hashToken(token), now
	if err := b.store.put(m); err != nil {
		return m.ID, token, err
	}
	if b.onMessage != nil {
		go b.onMessage(m)
	}
	return m.ID, token, nil
}

func (b *Inbox) get(id string) (Message, error) {
	if !messageIDRe.MatchString(id) {
		return Message{}, errNoMessage
	}
	return b.store.get(id)
}

func (b *Inbox) reply(id, text string) error {
	if !messageIDRe.MatchString(id) {
		return errNoMessage
	}
	return b.store.setAnswer(id, Answer{Text: text, AnsweredAt: time.Now().UTC().Truncate(time.Second)})
}

// answerAt saves an answer that the owner wrote at the given time. Answers can
// arrive late and in any order, so one that is not newer than the present
// answer is not used. It returns the message as it was before.
func (b *Inbox) answerAt(id, text string, at time.Time) (before Message, saved bool, err error) {
	before, err = b.get(id)
	if err != nil {
		return before, false, err
	}
	at = at.UTC().Truncate(time.Second)
	if now := time.Now().UTC().Truncate(time.Second); at.After(now) {
		at = now // the clock of the other side is ahead
	}
	if before.Answer != nil && !at.After(before.Answer.AnsweredAt) {
		return before, false, nil
	}
	return before, true, b.store.setAnswer(id, Answer{Text: text, AnsweredAt: at})
}

func oldestFirst(msgs []Message, err error) ([]Message, error) {
	slices.SortStableFunc(msgs, func(x, y Message) int { return x.ReceivedAt.Compare(y.ReceivedAt) })
	return msgs, err
}

func (b *Inbox) byToken(token string) ([]Message, error) {
	return oldestFirst(b.store.byToken(hashToken(token)))
}

func (b *Inbox) all() ([]Message, error) {
	return oldestFirst(b.store.all())
}
