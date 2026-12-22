package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

const (
	defaultNostrRelays = "wss://auth.nostr1.com,wss://nos.lol"

	// Senders backdate messages by up to two days, so the window is two days
	// longer than the longest outage it covers.
	nostrWindow = 7 * 24 * time.Hour

	maxDMsPerHour       = 30
	maxDMsPerSenderHour = 5
	maxDMRelays         = 3
	retryFor            = 24 * time.Hour

	// dmPlaceholder stands in for the text of a direct message in the log.
	dmPlaceholder = "(encrypted DM: read it with clanker inbox)"
)

// nostrLookupRelays hold the relay lists of many users.
var nostrLookupRelays = []string{"wss://purplepag.es", "wss://relay.primal.net"}

// NostrRef is where a direct message came from.
type NostrRef struct {
	PubKey  string `json:"pubkey"`
	EventID string `json:"event_id"`
}

// nostrBot takes direct messages from Nostr and sends the answers back.
type nostrBot struct {
	sk      nostr.SecretKey
	inbox   *Inbox
	seen    *seenFile
	relays  []string // where messages to this server arrive
	lookups []string // where to look for a sender's relays
	client  *http.Client
	// allowed reports whether an answer may go to a relay the sender chose.
	allowed func(url string) bool
	// owner, if set, gets the direct messages and can answer them with one.
	owner nostr.PubKey

	connected atomic.Int64
	dropped   atomic.Int64 // over a limit
	ignored   atomic.Int64 // not a valid message to this server

	mu     sync.Mutex // one message at a time
	recent []dmSent

	noticeMu sync.Mutex
	notices  []notice
}

type dmSent struct {
	from nostr.PubKey
	at   time.Time
}

func runNostr() error {
	if err := checkContent(); err != nil {
		return err
	}
	sk, err := parseNostrKey(os.Getenv("NOSTR_KEY"))
	if err != nil {
		return err
	}
	inbox, err := requireInbox()
	if err != nil {
		return err
	}
	alerts, err := telegramFromEnv()
	if err != nil {
		return err
	}
	if alerts != nil {
		inbox.onMessage = alerts.alert
		log.Print("telegram alerts are on")
	}
	seen, err := openSeen(inbox.store.dir, time.Now().Add(-nostrWindow))
	if err != nil {
		return err
	}
	// The library logs whole events, and strangers choose what is in them.
	nostr.InfoLogger.SetOutput(io.Discard)

	b := &nostrBot{sk: sk, inbox: inbox, seen: seen, client: publicOnlyClient(), allowed: isPublicRelayURL}
	for _, r := range strings.Split(cmp.Or(os.Getenv("NOSTR_RELAYS"), defaultNostrRelays), ",") {
		if r = strings.TrimSpace(r); !isPublicRelayURL(r) {
			return fmt.Errorf("NOSTR_RELAYS: %q is not a wss:// address", r)
		}
		b.relays = append(b.relays, r)
	}
	b.lookups = slices.Concat(nostrLookupRelays, b.relays)
	if s := strings.TrimSpace(os.Getenv("NOSTR_OWNER")); s != "" {
		if b.owner, err = parseOwner(s); err != nil {
			return err
		}
		if b.owner == sk.Public() {
			return errors.New("NOSTR_OWNER must be your own key, not the server's")
		}
		log.Printf("nostr: forwarding direct messages to %s", nip19.EncodeNpub(b.owner))
	}

	npub := nip19.EncodeNpub(sk.Public())
	log.Printf("nostr: receiving messages to %s on %s", npub, strings.Join(b.relays, ", "))
	if !owner.HasNostr() {
		log.Print("nostr: content/owner.json has no nostr identity, so the site does not show this one")
	} else if npub != owner.Nostr.Npub {
		log.Printf("nostr: this is not the key that the site shows (%s)", owner.Nostr.Npub)
	}
	b.run(context.Background())
	return nil
}

// run works until ctx ends.
func (b *nostrBot) run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, r := range b.relays {
		wg.Go(func() { b.listen(ctx, r) })
	}
	wg.Go(func() { every(ctx, 10*time.Second, func() { b.sendDue(ctx, time.Now()) }) })
	wg.Go(func() {
		// Leave time to connect before the first count.
		if !sleep(ctx, time.Minute) {
			return
		}
		b.logStats()
		every(ctx, time.Hour, func() {
			b.logStats()
			if err := b.seen.prune(time.Now().Add(-nostrWindow)); err != nil {
				log.Printf("nostr: %v", err)
			}
		})
	})
	wg.Wait()
}

func (b *nostrBot) logStats() {
	logEvent("nostr", map[string]any{
		"relays": b.connected.Load(), "dropped": b.dropped.Swap(0), "ignored": b.ignored.Swap(0),
	})
}

// sleep reports whether the full time passed before ctx ended.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func every(ctx context.Context, d time.Duration, f func()) {
	for sleep(ctx, d) {
		f()
	}
}

// listen stays connected to one relay. The library can reconnect by itself, but
// it then asks only for events dated from that moment and misses backdated ones.
func (b *nostrBot) listen(ctx context.Context, relay string) {
	const shortest, longest = 5 * time.Second, 5 * time.Minute
	wait := shortest
	for {
		start := time.Now()
		err := b.receiveFrom(ctx, relay)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > longest {
			wait = shortest
		}
		log.Printf("nostr: %s: %q, reconnecting in %s", relay, fmt.Sprint(err), wait)
		if !sleep(ctx, wait) {
			return
		}
		wait = min(wait*2, longest)
	}
}

// receiveFrom takes messages from one relay until the connection ends.
func (b *nostrBot) receiveFrom(ctx context.Context, url string) error {
	r, err := b.connect(ctx, url)
	if err != nil {
		return err
	}
	defer r.Close()

	filter := nostr.Filter{
		Kinds: []nostr.Kind{nostr.KindGiftWrap},
		Tags:  nostr.TagMap{"p": []string{b.sk.Public().Hex()}},
		Since: nostr.Timestamp(time.Now().Add(-nostrWindow).Unix()),
	}
	// Some relays send nothing, rather than an error, to a client that has not
	// logged in. So log in first if the relay asks for it.
	loggedIn := b.login(ctx, r, 2*time.Second) == nil
	for {
		// By default the library drops stored events that were not read in time.
		sub, err := r.Subscribe(ctx, filter, nostr.SubscriptionOptions{MaxWaitForEOSE: math.MaxInt64})
		if err != nil {
			return err
		}
		log.Printf("nostr: connected to %s", url)
		b.connected.Add(1)
		for e := range sub.Events {
			b.receive(e, time.Now())
		}
		b.connected.Add(-1)

		reason := ""
		select {
		case reason = <-sub.ClosedReason:
		default:
			return cmp.Or(context.Cause(r.Context()), errors.New("subscription ended"))
		}
		if loggedIn || !strings.HasPrefix(reason, "auth-required:") {
			return errors.New(reason)
		}
		if err := b.login(ctx, r, 5*time.Second); err != nil {
			return fmt.Errorf("log in: %w", err)
		}
		loggedIn = true
	}
}

func (b *nostrBot) connect(ctx context.Context, url string) (*nostr.Relay, error) {
	r := nostr.NewRelay(ctx, url, nostr.RelayOptions{NoticeHandler: func(*nostr.Relay, string) {}})
	dial, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := r.ConnectWithClient(dial, b.client); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

// login answers the relay's NIP-42 challenge, waiting for it if needed.
func (b *nostrBot) login(ctx context.Context, r *nostr.Relay, wait time.Duration) error {
	sign := func(_ context.Context, e *nostr.Event) error { return e.Sign(b.sk) }
	for deadline := time.Now().Add(wait); ; {
		err := r.Auth(ctx, sign)
		if !errors.Is(err, nostr.ErrNoChallenge) || time.Now().After(deadline) || !sleep(ctx, 100*time.Millisecond) {
			return err
		}
	}
}

// receive stores the message in a gift wrap, unless it was handled before.
func (b *nostrBot) receive(wrap nostr.Event, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// The seen file only covers the window, so refuse anything outside it.
	at := wrap.CreatedAt.Time()
	if at.Before(now.Add(-nostrWindow)) || at.After(now.Add(time.Hour)) || b.seen.has(wrap.ID) {
		return
	}
	if err := b.store(wrap, now); err != nil {
		// Not marked as seen, so the next connection tries it again.
		log.Printf("nostr: could not store a message: %v", err)
		return
	}
	if err := b.seen.add(wrap.ID, at); err != nil {
		log.Printf("nostr: %v", err)
	}
}

// store returns an error only if trying again could help.
func (b *nostrBot) store(wrap nostr.Event, now time.Time) error {
	rumor, err := openWrap(b.sk, wrap)
	if err != nil {
		b.ignored.Add(1)
		return nil
	}
	if b.hasOwner() && rumor.PubKey == b.owner {
		// An app may wrap the same message once for each relay.
		if b.seen.has(rumor.ID) {
			return nil
		}
		if err := b.ownerSays(rumor, now); err != nil {
			return err
		}
		return b.seen.add(rumor.ID, now)
	}
	m := Message{
		ID:         dmID(rumor.ID),
		Kind:       "dm",
		Body:       strings.TrimSpace(rumor.Content),
		FromName:   nip19.EncodeNpub(rumor.PubKey),
		TokenHash:  hashToken(newID("st_")), // no one gets the token
		ReceivedAt: now.UTC().Truncate(time.Second),
		Nostr:      &NostrRef{PubKey: rumor.PubKey.Hex(), EventID: rumor.ID.Hex()},
	}
	if validate(m, "") != nil {
		b.ignored.Add(1)
		return nil
	}
	if _, err := b.inbox.get(m.ID); err == nil {
		return nil // stored earlier; it may have an answer by now
	} else if !errors.Is(err, errNoMessage) {
		return err
	}
	if !b.allow(rumor.PubKey, now) {
		b.dropped.Add(1)
		return nil
	}
	if err := b.inbox.store.put(m); err != nil {
		return err
	}
	logEvent("message", map[string]any{
		"kind": m.Kind, "count": 1, "id": m.ID, "from": "nostr", "text": dmPlaceholder,
	})
	if b.inbox.onMessage != nil {
		go b.inbox.onMessage(m)
	}
	return nil
}

// allow counts a message and reports whether it is within the hourly limits.
func (b *nostrBot) allow(from nostr.PubKey, now time.Time) bool {
	b.recent = slices.DeleteFunc(b.recent, func(s dmSent) bool { return now.Sub(s.at) >= time.Hour })
	mine := 0
	for _, s := range b.recent {
		if s.from == from {
			mine++
		}
	}
	if len(b.recent) >= maxDMsPerHour || mine >= maxDMsPerSenderHour {
		return false
	}
	b.recent = append(b.recent, dmSent{from, now})
	return true
}

// Delivery is the state of something that goes out over Nostr. It has a file of
// its own, so that saving it cannot undo a "clanker reply" made meanwhile.
type Delivery struct {
	Answer   string    `json:"answer,omitempty"`    // hash of the answer this is about
	EventIDs []string  `json:"event_ids,omitempty"` // of a forwarded message
	Status   string    `json:"status"`              // sent, waiting or failed
	Error    string    `json:"error,omitempty"`
	Tries    int       `json:"tries"`
	FirstTry time.Time `json:"first_try"`
	NextTry  time.Time `json:"next_try,omitzero"`
}

func (d *Delivery) due(now time.Time) bool { return d.Status == "waiting" && !now.Before(d.NextTry) }

// tried records the result of an attempt and sets the time of the next one.
func (d *Delivery) tried(err error, now time.Time) {
	d.Tries++
	d.Status, d.Error, d.NextTry = "sent", "", time.Time{}
	if err == nil {
		return
	}
	d.Status, d.Error = "waiting", err.Error()
	d.NextTry = now.UTC().Add(min(30*time.Second<<min(d.Tries, 10), time.Hour))
	if d.NextTry.Sub(d.FirstTry) > retryFor {
		d.Status, d.NextTry = "failed", time.Time{}
	}
}

func answerHash(a Answer) string {
	sum := sha256.Sum256([]byte(a.AnsweredAt.UTC().Format(time.RFC3339) + "\n" + a.Text))
	return hex.EncodeToString(sum[:])
}

// deliveryStatus describes what happened to the answer to m.
func (b *Inbox) deliveryStatus(m Message) string {
	d, err := b.store.delivery(m.ID, answerFile)
	switch {
	case err != nil:
		return "unknown: " + err.Error()
	case d.Answer != answerHash(*m.Answer):
		return "waiting"
	case d.Error != "":
		return map[string]string{"waiting": "waiting", "failed": "not delivered"}[d.Status] + ": " + d.Error
	}
	return d.Status
}

// sendDue sends every answer, forward and notice that is due.
func (b *nostrBot) sendDue(ctx context.Context, now time.Time) {
	msgs, err := b.inbox.all()
	if err != nil {
		log.Printf("nostr: %v", err)
		return
	}
	for _, m := range msgs {
		if m.Nostr != nil && m.Answer != nil {
			if err := b.sendAnswer(ctx, m, now); err != nil {
				log.Printf("nostr: %v", err)
			}
		}
		if b.hasOwner() {
			if err := b.forward(ctx, m, now); err != nil {
				log.Printf("nostr: %v", err)
			}
		}
	}
	if b.hasOwner() {
		b.sendNotices(ctx)
	}
}

// sendAnswer sends the answer to m, unless that was done before.
func (b *nostrBot) sendAnswer(ctx context.Context, m Message, now time.Time) error {
	d, err := b.inbox.store.delivery(m.ID, answerFile)
	if err != nil {
		return err
	}
	if hash := answerHash(*m.Answer); d.Answer != hash {
		d = Delivery{Answer: hash, Status: "waiting", FirstTry: now.UTC()}
	}
	if !d.due(now) {
		return nil
	}
	to, err := nostr.PubKeyFromHex(m.Nostr.PubKey)
	if err == nil {
		var wrap nostr.Event
		_, wrap, err = wrapDM(b.sk, to, m.Answer.Text, m.Answer.AnsweredAt, nostr.Tags{{"e", m.Nostr.EventID}})
		if err == nil {
			err = b.deliver(ctx, to.Hex(), wrap)
		}
	}
	d.tried(err, now)
	log.Printf("nostr: answer to %s: %s %q", m.ID, d.Status, d.Error)
	if b.hasOwner() {
		switch code := messageCode(m.ID); {
		case d.Status == "failed":
			b.tell(now, "%s: your answer was not delivered: %s", code, d.Error)
		case d.Status == "waiting" && d.Tries == 1:
			b.tell(now, "%s: your answer is not delivered yet, and I will keep trying for a day: %s", code, d.Error)
		case d.Status == "sent" && d.Tries > 1:
			b.tell(now, "%s: your answer is delivered now.", code)
		}
	}
	return b.inbox.store.putDelivery(m.ID, answerFile, d)
}

// deliver succeeds if at least one of the relays of pubkey takes the event.
func (b *nostrBot) deliver(ctx context.Context, pubkey string, wrap nostr.Event) error {
	relays, err := b.dmRelays(ctx, pubkey)
	if err != nil {
		return err
	}
	errs := make([]error, len(relays))
	var wg sync.WaitGroup
	for i, r := range relays {
		wg.Go(func() { errs[i] = b.publish(ctx, r, wrap) })
	}
	wg.Wait()
	if slices.Contains(errs, nil) {
		return nil
	}
	return errors.Join(errs...)
}

func (b *nostrBot) publish(ctx context.Context, url string, e nostr.Event) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := b.connect(ctx, url)
	if err != nil {
		return err
	}
	defer r.Close()
	err = r.Publish(ctx, e)
	if err != nil && strings.Contains(err.Error(), "auth-required:") {
		if err = b.login(ctx, r, 5*time.Second); err == nil {
			err = r.Publish(ctx, e)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}

// dmRelays finds where someone accepts direct messages: their newest event of
// kind 10050.
func (b *nostrBot) dmRelays(ctx context.Context, pubkey string) ([]string, error) {
	author, err := nostr.PubKeyFromHex(pubkey)
	if err != nil {
		return nil, err
	}
	filter := nostr.Filter{Kinds: []nostr.Kind{nostr.KindDMRelayList}, Authors: []nostr.PubKey{author}}
	found := make([]nostr.Event, len(b.lookups))
	errs := make([]error, len(b.lookups))
	var wg sync.WaitGroup
	for i, url := range b.lookups {
		wg.Go(func() { found[i], errs[i] = b.newest(ctx, url, filter) })
	}
	wg.Wait()
	list := slices.MaxFunc(found, func(x, y nostr.Event) int { return cmp.Compare(x.CreatedAt, y.CreatedAt) })
	if list.CreatedAt == 0 {
		if !slices.Contains(errs, nil) {
			return nil, errors.New("could not look up the relays for this account")
		}
		return nil, errors.New("no relay list for direct messages is published for this account")
	}
	var relays []string
	for _, tag := range list.Tags {
		if len(tag) >= 2 && tag[0] == "relay" && b.allowed(tag[1]) && !slices.Contains(relays, tag[1]) {
			relays = append(relays, tag[1])
		}
	}
	if len(relays) == 0 {
		return nil, errors.New("the relay list of this account has no usable relay")
	}
	return relays[:min(maxDMRelays, len(relays))], nil
}

// newest returns the latest event that matches, or an empty one if there is none.
func (b *nostrBot) newest(ctx context.Context, url string, f nostr.Filter) (nostr.Event, error) {
	var latest nostr.Event
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	r, err := b.connect(ctx, url)
	if err != nil {
		return latest, err
	}
	defer r.Close()
	sub, err := r.Subscribe(ctx, f, nostr.SubscriptionOptions{MaxWaitForEOSE: math.MaxInt64})
	if err != nil {
		return latest, err
	}
	for {
		select {
		case e, ok := <-sub.Events:
			if !ok {
				return latest, errors.New("the relay closed the request")
			}
			if e.CreatedAt > latest.CreatedAt {
				latest = e
			}
		case <-sub.EndOfStoredEvents:
			return latest, nil
		}
	}
}

func isPublicRelayURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "wss" && u.Hostname() != "" && u.User == nil && len(s) <= 200
}

// notPublic lists ranges that netip has no check for.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT and Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // these three contain IPv4 addresses
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() &&
		!slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(a) })
}

// publicOnlyClient refuses to connect to private addresses. Senders choose the
// relays that answers go to, and could name an internal one. The check runs on
// the address after the DNS lookup.
func publicOnlyClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if !isPublicAddr(ap.Addr()) {
				return errors.New("not a public address")
			}
			return nil
		},
	}
	return &http.Client{
		Transport:     &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
