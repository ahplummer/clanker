package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

// newOwnedBot is a bot whose owner can be reached on a test relay.
func newOwnedBot(t *testing.T) (*nostrBot, nostr.SecretKey, *testRelay) {
	t.Helper()
	relay := newTestRelay(t, false)
	b := newTestBot(t, relay.url)
	owner := nostr.Generate()
	b.owner = owner.Public()
	relay.add(signed(t, owner, nostr.KindDMRelayList, nostr.Tags{{"relay", relay.url}}))
	return b, owner, relay
}

// received opens the direct messages to sk, oldest first.
func received(t *testing.T, relay *testRelay, sk nostr.SecretKey) []nostr.Event {
	t.Helper()
	var got []nostr.Event
	for _, wrap := range relay.stored(nostr.KindGiftWrap) {
		if wrap.Tags.ContainsAny("p", []string{sk.Public().Hex()}) {
			rumor, err := openWrap(sk, wrap)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, rumor)
		}
	}
	return got
}

// directMessage puts a message from a new Nostr key in the inbox.
func directMessage(t *testing.T, b *nostrBot, text string) string {
	t.Helper()
	wrap := dm(t, nostr.Generate(), b.sk.Public(), text, nil)
	rumor, err := openWrap(b.sk, wrap)
	if err != nil {
		t.Fatal(err)
	}
	b.receive(wrap, time.Now())
	return dmID(rumor.ID)
}

func answerTo(t *testing.T, b *nostrBot, id string) string {
	t.Helper()
	m, err := b.inbox.get(id)
	if err != nil {
		t.Fatal(err)
	}
	if m.Answer == nil {
		return ""
	}
	return m.Answer.Text
}

func TestOwnerAnswersForwardedMessages(t *testing.T) {
	t.Parallel()
	b, owner, relay := newOwnedBot(t)
	now := time.Now()
	pat := nostr.Generate()
	relay.add(signed(t, pat, nostr.KindDMRelayList, nostr.Tags{{"relay", relay.url}}))
	b.receive(dm(t, pat, b.sk.Public(), "Hi from Pat.", nil), now)
	fromPat := b.messages(t)[0].ID
	fromSam := directMessage(t, b, "Hi from Sam.")

	b.sendDue(t.Context(), now)
	b.sendDue(t.Context(), now) // must not forward them twice
	got := received(t, relay, owner)
	if len(got) != 2 {
		t.Fatalf("%d messages were forwarded, want 2", len(got))
	}
	i := slices.IndexFunc(got, func(e nostr.Event) bool { return strings.HasPrefix(e.Content, messageCode(fromPat)+" ") })
	if i < 0 || !strings.Contains(got[i].Content, nip19.EncodeNpub(pat.Public())) || !strings.Contains(got[i].Content, "Hi from Pat.") {
		t.Fatalf("forwarded %v", got)
	}

	// One answer by replying, one by code.
	b.receive(dm(t, owner, b.sk.Public(), "Hello Pat.", func(e *nostr.Event) {
		e.Tags = append(e.Tags, nostr.Tag{"e", got[i].ID.Hex(), "", "reply"})
	}), now)
	b.receive(dm(t, owner, b.sk.Public(), strings.ToUpper(messageCode(fromSam))+" Hello Sam.", nil), now)
	if got := answerTo(t, b, fromPat); got != "Hello Pat." {
		t.Errorf("answer to Pat = %q", got)
	}
	if got := answerTo(t, b, fromSam); got != "Hello Sam." {
		t.Errorf("answer to Sam = %q", got)
	}
	if n := len(b.messages(t)); n != 2 {
		t.Errorf("%d messages in the inbox, want 2: the owner's answers do not belong there", n)
	}

	b.sendDue(t.Context(), now)
	if got := received(t, relay, pat); len(got) != 1 || got[0].Content != "Hello Pat." {
		t.Errorf("Pat got %v", got)
	}
	var notices []string
	for _, e := range received(t, relay, owner)[2:] {
		notices = append(notices, e.Content)
	}
	text := strings.Join(notices, "\n")
	for _, want := range []string{
		messageCode(fromPat) + ": Saved. Sending it to npub1",
		messageCode(fromSam) + ": Saved. Sending it to npub1",
		messageCode(fromSam) + ": your answer is not delivered yet", // Sam has no relay list
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no notice %q in %q", want, notices)
		}
	}
}

func TestUnclearAnswersAreNotSent(t *testing.T) {
	t.Parallel()
	b, owner, _ := newOwnedBot(t)
	now := time.Now()
	one, two := directMessage(t, b, "a"), directMessage(t, b, "b")
	b.sendDue(t.Context(), now)
	event := func(id string) string {
		d, err := b.inbox.store.delivery(id, forwardFile)
		if err != nil || len(d.EventIDs) != 2 {
			t.Fatalf("%+v, %v", d, err)
		}
		return d.EventIDs[0]
	}
	for name, change := range map[string]func(*nostr.Event){
		"no reference": func(e *nostr.Event) {},
		"unknown code": func(e *nostr.Event) { e.Content = "#zzzz Yes." },
		"unknown event": func(e *nostr.Event) {
			e.Tags = append(e.Tags, nostr.Tag{"e", nostr.Generate().Hex()})
		},
		"two messages": func(e *nostr.Event) {
			e.Tags = append(e.Tags, nostr.Tag{"e", event(one)}, nostr.Tag{"e", event(two)})
		},
		"only a code": func(e *nostr.Event) { e.Content = messageCode(one) },
	} {
		b.notices = nil
		b.receive(dm(t, owner, b.sk.Public(), "Yes.", change), now)
		if answerTo(t, b, one)+answerTo(t, b, two) != "" || len(b.notices) != 1 || !strings.Contains(b.notices[0].text, "nothing was sent") {
			t.Errorf("%s: answers %q and %q, notices %v", name, answerTo(t, b, one), answerTo(t, b, two), b.notices)
		}
	}

	// A stranger cannot answer, even with the code.
	b.receive(dm(t, nostr.Generate(), b.sk.Public(), messageCode(one)+" Forged.", nil), now)
	if got := answerTo(t, b, one); got != "" {
		t.Errorf("a stranger answered: %q", got)
	}
	// A marked reply wins over the first message of the thread.
	b.receive(dm(t, owner, b.sk.Public(), "For two.", func(e *nostr.Event) {
		e.Tags = append(e.Tags, nostr.Tag{"e", event(one), "", "root"}, nostr.Tag{"e", event(two), "", "reply"})
	}), now)
	if answerTo(t, b, one) != "" || answerTo(t, b, two) != "For two." {
		t.Errorf("answers %q and %q", answerTo(t, b, one), answerTo(t, b, two))
	}
}

func TestNewestAnswerFromOwnerWins(t *testing.T) {
	b := newTestBot(t)
	owner := nostr.Generate()
	b.owner = owner.Public()
	now := time.Now()
	id := directMessage(t, b, "Hi.")
	say := func(text string, at time.Time) nostr.Event {
		return dm(t, owner, b.sk.Public(), messageCode(id)+" "+text, func(e *nostr.Event) { e.CreatedAt = nostr.Timestamp(at.Unix()) })
	}
	// Relays often return the newest event first.
	b.receive(say("corrected", now.Add(-time.Minute)), now)
	b.receive(say("first try", now.Add(-2*time.Minute)), now)
	if got := answerTo(t, b, id); got != "corrected" {
		t.Errorf("answer = %q", got)
	}
	again := say("final", now)
	b.receive(again, now)
	if got := answerTo(t, b, id); got != "final" {
		t.Errorf("answer = %q", got)
	}

	// The same message in another wrap is not handled twice.
	n := len(b.notices)
	b.receive(say("final", now), now)
	if len(b.notices) != n {
		t.Error("handled a repeated answer")
	}
}

func TestWhatIsNotForwarded(t *testing.T) {
	t.Parallel()
	b, owner, relay := newOwnedBot(t)
	now := time.Now()
	answered := directMessage(t, b, "Hi.")
	if err := b.inbox.reply(answered, "Hello."); err != nil {
		t.Fatal(err)
	}
	pat := &NostrRef{PubKey: nostr.Generate().Public().Hex()}
	old := Message{ID: newID("m_"), Kind: "dm", Body: "Old.", ReceivedAt: now.Add(-forwardWindow - time.Hour), Nostr: pat}
	overMCP := Message{ID: newID("m_"), Kind: "note", Body: "MCP.", ReceivedAt: now}
	own := Message{ID: newID("m_"), Kind: "dm", Body: "Test.", ReceivedAt: now, Nostr: &NostrRef{PubKey: b.owner.Hex()}}
	for _, m := range []Message{old, overMCP, own} {
		if err := b.inbox.store.put(m); err != nil {
			t.Fatal(err)
		}
	}
	b.sendDue(t.Context(), now)
	for _, e := range received(t, relay, owner) {
		if strings.Contains(e.Content, "To answer, reply") { // other notices are fine
			t.Errorf("forwarded %q", e.Content)
		}
	}

	// The owner answers MCP messages in Telegram, so a code cannot reach one here.
	b.receive(dm(t, owner, b.sk.Public(), messageCode(overMCP.ID)+" Yes.", nil), now)
	if got := answerTo(t, b, overMCP.ID); got != "" {
		t.Errorf("answered an MCP message: %q", got)
	}
}

func TestOwnerHearsAboutUndeliveredAnswers(t *testing.T) {
	t.Parallel()
	b, owner, relay := newOwnedBot(t)
	now := time.Now()
	pat := nostr.Generate() // has no relay list yet
	b.receive(dm(t, pat, b.sk.Public(), "Hi.", nil), now)
	id := b.messages(t)[0].ID
	if err := b.inbox.reply(id, "Hello."); err != nil {
		t.Fatal(err)
	}
	b.sendDue(t.Context(), now)
	relay.add(signed(t, pat, nostr.KindDMRelayList, nostr.Tags{{"relay", relay.url}}))
	b.sendDue(t.Context(), now.Add(time.Hour))
	got := received(t, relay, owner)
	if len(got) != 2 || !strings.Contains(got[0].Content, "not delivered yet") || !strings.Contains(got[1].Content, "delivered now") {
		t.Errorf("owner got %v", got)
	}
}

func TestParseOwner(t *testing.T) {
	sk := nostr.Generate()
	pk := sk.Public()
	for _, s := range []string{pk.Hex(), nip19.EncodeNpub(pk)} {
		if got, err := parseOwner(s); err != nil || got != pk {
			t.Errorf("parseOwner(%q) = %v, %v", s, got, err)
		}
	}
	nsec := nip19.EncodeNsec(sk)
	for _, s := range []string{"allen", "npub1xyz", nsec} {
		if _, err := parseOwner(s); err == nil || strings.Contains(err.Error(), s) {
			t.Errorf("parseOwner(%q): %v", s, err)
		}
	}
}
