package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"fiatjaf.com/nostr/nip59"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// testRelay is a small relay that keeps events in memory.
type testRelay struct {
	url       string
	needsAuth bool

	mu     sync.Mutex
	events []nostr.Event
	sinces []int64 // from each request for gift wraps
	conns  map[*websocket.Conn]map[string]nostr.Filter
	logins int
}

func newTestRelay(t *testing.T, needsAuth bool) *testRelay {
	t.Helper()
	r := &testRelay{needsAuth: needsAuth, conns: map[*websocket.Conn]map[string]nostr.Filter{}}
	ts := httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(func() { r.dropAll(); ts.Close() })
	r.url = strings.Replace(ts.URL, "http://", "ws://", 1)
	return r
}

func (r *testRelay) dropAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.conns {
		c.CloseNow()
	}
}

func (r *testRelay) add(e nostr.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	for c, subs := range r.conns {
		for id, f := range subs {
			if f.Matches(e) {
				wsjson.Write(context.Background(), c, []any{"EVENT", id, e})
			}
		}
	}
}

func (r *testRelay) stored(kind nostr.Kind) []nostr.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(r.events), func(e nostr.Event) bool { return e.Kind != kind })
}

func (r *testRelay) serve(w http.ResponseWriter, req *http.Request) {
	c, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := context.Background()
	r.mu.Lock()
	r.conns[c] = map[string]nostr.Filter{}
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.conns, c); r.mu.Unlock() }()

	loggedIn := !r.needsAuth
	if r.needsAuth {
		wsjson.Write(ctx, c, []any{"AUTH", "challenge"})
	}
	for {
		var msg []json.RawMessage
		if wsjson.Read(ctx, c, &msg) != nil {
			return
		}
		var kind string
		json.Unmarshal(msg[0], &kind)
		switch kind {
		case "AUTH", "EVENT":
			var e nostr.Event
			json.Unmarshal(msg[1], &e)
			switch {
			case kind == "AUTH":
				loggedIn = e.VerifySignature() && e.Kind == nostr.KindClientAuthentication
				r.mu.Lock()
				r.logins++
				r.mu.Unlock()
				wsjson.Write(ctx, c, []any{"OK", e.ID, loggedIn, ""})
			case !loggedIn:
				wsjson.Write(ctx, c, []any{"OK", e.ID, false, "auth-required: log in"})
			default:
				r.add(e)
				wsjson.Write(ctx, c, []any{"OK", e.ID, true, ""})
			}
		case "REQ":
			var id string
			var f nostr.Filter
			json.Unmarshal(msg[1], &id)
			json.Unmarshal(msg[2], &f)
			if !loggedIn {
				wsjson.Write(ctx, c, []any{"CLOSED", id, "auth-required: log in"})
				continue
			}
			r.mu.Lock()
			r.conns[c][id] = f
			if slices.Contains(f.Kinds, nostr.KindGiftWrap) {
				r.sinces = append(r.sinces, int64(f.Since))
			}
			for _, e := range r.events {
				if f.Matches(e) {
					wsjson.Write(ctx, c, []any{"EVENT", id, e})
				}
			}
			wsjson.Write(ctx, c, []any{"EOSE", id})
			r.mu.Unlock()
		}
	}
}

func newTestBot(t *testing.T, relays ...string) *nostrBot {
	t.Helper()
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seen, err := openSeen(inbox.store.dir, time.Now().Add(-nostrWindow))
	if err != nil {
		t.Fatal(err)
	}
	return &nostrBot{
		sk: nostr.Generate(), inbox: inbox, seen: seen, relays: relays, lookups: relays,
		client: http.DefaultClient, allowed: func(string) bool { return true },
	}
}

// dm is a message to the bot. change, if set, can spoil it before it is sealed.
func dm(t *testing.T, from nostr.SecretKey, to nostr.PubKey, text string, change func(*nostr.Event)) nostr.Event {
	t.Helper()
	rumor := nostr.Event{
		PubKey: from.Public(), CreatedAt: nostr.Now(), Kind: nostr.KindDirectMessage,
		Tags: nostr.Tags{{"p", to.Hex()}}, Content: text,
	}
	if change != nil {
		change(&rumor)
	}
	rumor.SetID()
	wrap, err := nip59.GiftWrap(rumor, to,
		func(s string) (string, error) { return nostrEncrypt(from, to, s) },
		func(e *nostr.Event) error { return e.Sign(from) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return wrap
}

func signed(t *testing.T, sk nostr.SecretKey, kind nostr.Kind, tags nostr.Tags) nostr.Event {
	t.Helper()
	e := nostr.Event{Kind: kind, CreatedAt: nostr.Now(), Tags: tags}
	if err := e.Sign(sk); err != nil {
		t.Fatal(err)
	}
	return e
}

func (b *nostrBot) messages(t *testing.T) []Message {
	t.Helper()
	msgs, err := b.inbox.all()
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestDirectMessageRoundTrip(t *testing.T) {
	t.Parallel()
	for _, needsAuth := range []bool{false, true} {
		relay := newTestRelay(t, needsAuth)
		b := newTestBot(t, relay.url)
		alerts := make(chan Message, 1)
		b.inbox.onMessage = func(m Message) { alerts <- m }
		pat := nostr.Generate()
		if !needsAuth {
			relay.add(signed(t, pat, nostr.KindDMRelayList, nostr.Tags{{"relay", relay.url}}))
		}
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		wg.Go(func() { b.listen(ctx, relay.url) })
		waitFor(t, "a connection", func() bool { return b.connected.Load() == 1 })

		wrap := dm(t, pat, b.sk.Public(), " Available in March? ", nil)
		relay.add(wrap)
		waitFor(t, "the message", func() bool { return len(b.messages(t)) == 1 })
		m := b.messages(t)[0]
		if m.Body != "Available in March?" || m.Kind != "dm" || m.FromName != nip19.EncodeNpub(pat.Public()) || !messageIDRe.MatchString(m.ID) {
			t.Errorf("stored %+v", m)
		}
		if got := <-alerts; got.ID != m.ID {
			t.Errorf("alert for %s, want %s", got.ID, m.ID)
		}

		if needsAuth {
			if relay.logins == 0 {
				t.Error("did not log in")
			}
			cancel()
			wg.Wait()
			continue
		}

		if err := b.inbox.reply(m.ID, "Yes."); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		b.sendAnswers(ctx, now)
		b.sendAnswers(ctx, now) // must not send it twice
		var toPat []nostr.Event
		for _, e := range relay.stored(nostr.KindGiftWrap) {
			if e.Tags.ContainsAny("p", []string{pat.Public().Hex()}) {
				toPat = append(toPat, e)
			}
		}
		if len(toPat) != 1 {
			t.Fatalf("%d answers were sent, want 1", len(toPat))
		}
		answer, err := openWrap(pat, toPat[0])
		if err != nil || answer.Content != "Yes." || answer.PubKey != b.sk.Public() || !answer.Tags.ContainsAny("e", []string{m.Nostr.EventID}) {
			t.Errorf("answer = %v, %v", answer, err)
		}
		m, _ = b.inbox.get(m.ID)
		if got := b.inbox.deliveryStatus(m); got != "sent" {
			t.Errorf("delivery = %q", got)
		}

		if err := b.inbox.reply(m.ID, "Yes, from the 9th."); err != nil {
			t.Fatal(err)
		}
		b.sendAnswers(ctx, now)
		if n := len(relay.stored(nostr.KindGiftWrap)); n != 3 { // the message and two answers
			t.Errorf("%d gift wraps after a second answer, want 3", n)
		}
		cancel()
		wg.Wait()
	}
}

func TestPublishLogsInWhenAsked(t *testing.T) {
	t.Parallel()
	relay := newTestRelay(t, true)
	b := newTestBot(t)
	if err := b.publish(t.Context(), relay.url, signed(t, b.sk, 1, nil)); err != nil {
		t.Fatal(err)
	}
	if len(relay.stored(1)) != 1 {
		t.Error("the event was not stored")
	}
}

func TestReconnectAsksForBackdatedMessages(t *testing.T) {
	t.Parallel()
	relay := newTestRelay(t, false)
	b := newTestBot(t, relay.url)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { b.listen(ctx, relay.url) })
	defer func() { cancel(); wg.Wait() }()
	waitFor(t, "a connection", func() bool { return b.connected.Load() == 1 })
	relay.dropAll()
	waitFor(t, "a disconnection", func() bool { return b.connected.Load() == 0 })

	wrap := dm(t, nostr.Generate(), b.sk.Public(), "Sent while away.", nil)
	relay.add(wrap)
	waitFor(t, "the missed message", func() bool { return len(b.messages(t)) == 1 })
	relay.mu.Lock()
	defer relay.mu.Unlock()
	want := time.Now().Add(-nostrWindow).Unix()
	for _, since := range relay.sinces {
		if since < want-60 || since > want {
			t.Errorf("asked for events since %d, want about %d", since, want)
		}
	}
	if len(relay.sinces) != 2 {
		t.Errorf("%d requests, want 2", len(relay.sinces))
	}
}

func TestBadDirectMessagesAreIgnored(t *testing.T) {
	b := newTestBot(t)
	me, pat, other := b.sk.Public(), nostr.Generate(), nostr.Generate().Public()
	forged := dm(t, pat, me, "x", nil)
	forged.Sig[0] ^= 1
	for name, wrap := range map[string]nostr.Event{
		"false author":  dm(t, pat, me, "x", func(e *nostr.Event) { e.PubKey = other }),
		"wrong kind":    dm(t, pat, me, "x", func(e *nostr.Event) { e.Kind = 444 }),
		"group":         dm(t, pat, me, "x", func(e *nostr.Event) { e.Tags = append(e.Tags, nostr.Tag{"p", other.Hex()}) }),
		"no recipient":  dm(t, pat, me, "x", func(e *nostr.Event) { e.Tags = nil }),
		"for another":   dm(t, pat, other, "x", nil),
		"empty":         dm(t, pat, me, "  ", nil),
		"too long":      dm(t, pat, me, strings.Repeat("x", maxBody+1), nil),
		"too large":     dm(t, pat, me, strings.Repeat("x", 60_000), nil),
		"own message":   dm(t, b.sk, me, "x", nil),
		"bad signature": forged,
		"not a wrap":    signed(t, pat, 1, nil),
		"not encrypted": signed(t, pat, nostr.KindGiftWrap, nostr.Tags{{"p", me.Hex()}}),
	} {
		b.ignored.Store(0)
		b.receive(wrap, time.Now())
		if n := len(b.messages(t)); n != 0 || b.ignored.Load() != 1 {
			t.Fatalf("%s: %d messages stored, %d ignored", name, n, b.ignored.Load())
		}
	}

	// The seal must be signed by its author too.
	seal := nostr.Event{Kind: nostr.KindSeal, PubKey: other, Tags: nostr.Tags{}, Content: "x"}
	seal.SetID()
	text, err := nostrEncrypt(pat, me, seal.String())
	if err != nil {
		t.Fatal(err)
	}
	wrap := nostr.Event{Kind: nostr.KindGiftWrap, CreatedAt: nostr.Now(), Tags: nostr.Tags{{"p", me.Hex()}}, Content: text}
	if err := wrap.Sign(pat); err != nil {
		t.Fatal(err)
	}
	if _, err := openWrap(b.sk, wrap); err == nil || err.Error() != "bad seal" {
		t.Errorf("unsigned seal: %v", err)
	}
}

func TestDirectMessageIsStoredOnce(t *testing.T) {
	b := newTestBot(t)
	now := time.Now()
	wrap := dm(t, nostr.Generate(), b.sk.Public(), "Hi.", nil)
	b.receive(wrap, now)
	id := b.messages(t)[0].ID
	if err := b.inbox.reply(id, "Hello."); err != nil {
		t.Fatal(err)
	}

	// As if the process had stopped before it marked the message as seen.
	b.seen.ids = map[nostr.ID]int64{}
	b.receive(wrap, now)
	if m := b.messages(t); len(m) != 1 || m[0].Answer == nil {
		t.Errorf("after a repeat: %+v", m)
	}

	// A deleted message must not come back, also after a restart.
	if err := os.Remove(b.inbox.store.path(id)); err != nil {
		t.Fatal(err)
	}
	var err error
	if b.seen, err = openSeen(b.inbox.store.dir, now.Add(-nostrWindow)); err != nil {
		t.Fatal(err)
	}
	b.receive(wrap, now)
	if err := b.seen.prune(now.Add(nostrWindow)); err != nil {
		t.Fatal(err)
	}
	b.receive(wrap, now.Add(2*nostrWindow)) // forgotten, but too old
	if m := b.messages(t); len(m) != 0 {
		t.Errorf("a deleted message came back: %+v", m)
	}
}

func TestDirectMessageLimits(t *testing.T) {
	b := newTestBot(t)
	now := time.Now()
	pat := nostr.Generate()
	for range maxDMsPerSenderHour + 2 {
		b.receive(dm(t, pat, b.sk.Public(), nostr.Generate().Hex(), nil), now)
	}
	if n := len(b.messages(t)); n != maxDMsPerSenderHour || b.dropped.Load() != 2 {
		t.Errorf("one sender: %d stored, %d dropped", n, b.dropped.Load())
	}
	for range maxDMsPerHour {
		b.receive(dm(t, nostr.Generate(), b.sk.Public(), "Hi.", nil), now)
	}
	if n := len(b.messages(t)); n != maxDMsPerHour {
		t.Errorf("all senders: %d stored, want %d", n, maxDMsPerHour)
	}
	b.receive(dm(t, pat, b.sk.Public(), "Later.", nil), now.Add(time.Hour))
	if n := len(b.messages(t)); n != maxDMsPerHour+1 {
		t.Error("refused a message an hour later")
	}
}

func TestDirectMessagesStayPrivate(t *testing.T) {
	b := newTestBot(t)
	pat := nostr.Generate()
	stop := captureLog(t)
	b.receive(dm(t, pat, b.sk.Public(), "secret words", nil), time.Now())
	text := stop()
	m := b.messages(t)[0]
	for _, private := range []string{"secret words", m.FromName, pat.Public().Hex()} {
		if strings.Contains(text, private) {
			t.Errorf("the log contains %q:\n%s", private, text)
		}
	}
	got := events(t, text)
	if len(got) != 1 || got[0]["event"] != "message" || got[0]["kind"] != "dm" || got[0]["id"] != m.ID || got[0]["text"] != dmPlaceholder || got[0]["count"] != 1.0 {
		t.Errorf("logged %v", got)
	}

	if err := b.inbox.reply(m.ID, "private answer"); err != nil {
		t.Fatal(err)
	}
	s := connect(t, newTestServer(t, nil, b.inbox))
	for tool, args := range map[string]map[string]any{
		"status":  {"message_id": m.ID},
		"replies": {"message_ids": []string{m.ID}},
	} {
		if res, text := call(t, s, tool, args); !res.IsError || !strings.Contains(text, errNoMessage.Error()) {
			t.Errorf("%s shows a Nostr message: %s", tool, text)
		}
	}
}

func TestUndeliverableAnswerIsRetriedThenReported(t *testing.T) {
	t.Parallel()
	relay := newTestRelay(t, false)
	b := newTestBot(t, relay.url)
	now := time.Now()
	b.receive(dm(t, nostr.Generate(), b.sk.Public(), "Hi.", nil), now)
	id := b.messages(t)[0].ID
	if err := b.inbox.reply(id, "Hello."); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		m, err := b.inbox.get(id)
		if err != nil {
			t.Fatal(err)
		}
		return b.inbox.deliveryStatus(m)
	}
	if got := status(); got != "waiting" {
		t.Errorf("before the first try: %q", got)
	}
	b.sendAnswers(t.Context(), now)
	if got := status(); !strings.HasPrefix(got, "waiting: the sender has not published") {
		t.Errorf("after the first try: %q", got)
	}
	b.sendAnswers(t.Context(), now.Add(time.Second))
	if d, _ := b.inbox.store.delivery(id); d.Tries != 1 {
		t.Errorf("%d tries, want 1: it did not wait", d.Tries)
	}
	b.sendAnswers(t.Context(), now.Add(answerRetryFor))
	if got := status(); !strings.HasPrefix(got, "not delivered: ") {
		t.Errorf("after a day: %q", got)
	}
}

func TestAnswersOnlyGoToPublicRelays(t *testing.T) {
	for url, want := range map[string]bool{
		"wss://nos.lol": true, "wss://relay.example.com:7777/path": true,
		"ws://nos.lol": false, "https://nos.lol": false, "wss://": false, "wss://user@nos.lol": false, "nos.lol": false,
	} {
		if got := isPublicRelayURL(url); got != want {
			t.Errorf("isPublicRelayURL(%q) = %t", url, got)
		}
	}
	for addr, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.0.10.225": false, "192.168.1.1": false, "172.16.0.1": false, "169.254.169.254": false,
		"100.84.41.32": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false,
		"::ffff:127.0.0.1": false, "64:ff9b::7f00:1": false,
	} {
		if got := isPublicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("isPublicAddr(%s) = %t", addr, got)
		}
	}
	local := httptest.NewServer(http.NotFoundHandler())
	defer local.Close()
	if _, err := publicOnlyClient().Get(local.URL); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Errorf("connected to %s: %v", local.URL, err)
	}

	// The list that the sender published is filtered.
	relay := newTestRelay(t, false)
	b := newTestBot(t, relay.url)
	b.allowed = isPublicRelayURL
	pat := nostr.Generate()
	relay.add(signed(t, pat, nostr.KindDMRelayList, nostr.Tags{
		{"relay", "ws://a.example"}, {"relay", "wss://b.example"}, {"relay"}, {"relay", "wss://b.example"},
		{"relay", "wss://c.example"}, {"relay", "wss://d.example"}, {"relay", "wss://e.example"},
	}))
	got, err := b.dmRelays(t.Context(), pat.Public().Hex())
	if want := []string{"wss://b.example", "wss://c.example", "wss://d.example"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("relays = %v, %v, want %v", got, err, want)
	}
}

func TestNostrKeyErrorsHideTheKey(t *testing.T) {
	for _, key := range []string{"", "abc123", strings.Repeat("0", 64), strings.Repeat("f", 64), "nsec1" + strings.Repeat("q", 58)} {
		if _, err := parseNostrKey(key); err == nil || (key != "" && strings.Contains(err.Error(), key)) {
			t.Errorf("%q: %v", key, err)
		}
	}
	sk := nostr.Generate()
	if got, err := parseNostrKey(sk.Hex() + "\n"); err != nil || got != sk {
		t.Error("refused a good key")
	}
}

// The example from https://github.com/nostr-protocol/nips/blob/master/17.md,
// made by another implementation.
func TestOpensTheExampleInTheSpec(t *testing.T) {
	const receiver = "nsec12ywtkplvyq5t6twdqwwygavp5lm4fhuang89c943nf2z92eez43szvn4dt"
	const example = `{"id":"2886780f7349afc1344047524540ee716f7bdc1b64191699855662330bf235d8","pubkey":"8f8a7ec43b77d25799281207e1a47f7a654755055788f7482653f9c9661c6d51","created_at":1703128320,"kind":1059,"tags":[["p","918e2da906df4ccd12c8ac672d8335add131a4cf9d27ce42b3bb3625755f0788"]],"content":"AsqzdlMsG304G8h08bE67dhAR1gFTzTckUUyuvndZ8LrGCvwI4pgC3d6hyAK0Wo9gtkLqSr2rT2RyHlE5wRqbCOlQ8WvJEKwqwIJwT5PO3l2RxvGCHDbd1b1o40ZgIVwwLCfOWJ86I5upXe8K5AgpxYTOM1BD+SbgI5jOMA8tgpRoitJedVSvBZsmwAxXM7o7sbOON4MXHzOqOZpALpS2zgBDXSAaYAsTdEM4qqFeik+zTk3+L6NYuftGidqVluicwSGS2viYWr5OiJ1zrj1ERhYSGLpQnPKrqDaDi7R1KrHGFGyLgkJveY/45y0rv9aVIw9IWF11u53cf2CP7akACel2WvZdl1htEwFu/v9cFXD06fNVZjfx3OssKM/uHPE9XvZttQboAvP5UoK6lv9o3d+0GM4/3zP+yO3C0NExz1ZgFmbGFz703YJzM+zpKCOXaZyzPjADXp8qBBeVc5lmJqiCL4solZpxA1865yPigPAZcc9acSUlg23J1dptFK4n3Tl5HfSHP+oZ/QS/SHWbVFCtq7ZMQSRxLgEitfglTNz9P1CnpMwmW/Y4Gm5zdkv0JrdUVrn2UO9ARdHlPsW5ARgDmzaxnJypkfoHXNfxGGXWRk0sKLbz/ipnaQP/eFJv/ibNuSfqL6E4BnN/tHJSHYEaTQ/PdrA2i9laG3vJti3kAl5Ih87ct0w/tzYfp4SRPhEF1zzue9G/16eJEMzwmhQ5Ec7jJVcVGa4RltqnuF8unUu3iSRTQ+/MNNUkK6Mk+YuaJJs6Fjw6tRHuWi57SdKKv7GGkr0zlBUU2Dyo1MwpAqzsCcCTeQSv+8qt4wLf4uhU9Br7F/L0ZY9bFgh6iLDCdB+4iABXyZwT7Ufn762195hrSHcU4Okt0Zns9EeiBOFxnmpXEslYkYBpXw70GmymQfJlFOfoEp93QKCMS2DAEVeI51dJV1e+6t3pCSsQN69Vg6jUCsm1TMxSs2VX4BRbq562+VffchvW2BB4gMjsvHVUSRl8i5/ZSDlfzSPXcSGALLHBRzy+gn0oXXJ/447VHYZJDL3Ig8+QW5oFMgnWYhuwI5QSLEyflUrfSz+Pdwn/5eyjybXKJftePBD9Q+8NQ8zulU5sqvsMeIx/bBUx0fmOXsS3vjqCXW5IjkmSUV7q54GewZqTQBlcx+90xh/LSUxXex7UwZwRnifvyCbZ+zwNTHNb12chYeNjMV7kAIr3cGQv8vlOMM8ajyaZ5KVy7HpSXQjz4PGT2/nXbL5jKt8Lx0erGXsSsazkdoYDG3U","sig":"a3c6ce632b145c0869423c1afaff4a6d764a9b64dedaf15f170b944ead67227518a72e455567ca1c2a0d187832cecbde7ed478395ec4c95dd3e71749ed66c480"}`
	_, sk, err := nip19.Decode(receiver)
	if err != nil {
		t.Fatal(err)
	}
	var wrap nostr.Event
	if err := json.Unmarshal([]byte(example), &wrap); err != nil {
		t.Fatal(err)
	}
	rumor, err := openWrap(sk.(nostr.SecretKey), wrap)
	if err != nil || rumor.Content != "Hola, que tal?" {
		t.Errorf("got %q, %v", rumor.Content, err)
	}
}
