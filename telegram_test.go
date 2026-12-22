package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// testTelegram stands in for the bot API. It fails the first sends if asked to.
func testTelegram(t *testing.T, failures int) (*telegram, chan string) {
	t.Helper()
	sent := make(chan string, 20)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/bot7:TOKEN/sendMessage" || in.ChatID != "42" {
			t.Errorf("unexpected request: %s %+v", r.URL.Path, in)
		}
		if failures--; failures >= 0 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		sent <- in.Text
	}))
	t.Cleanup(api.Close)
	return &telegram{api: api.URL, token: "7:TOKEN", chatID: "42", client: api.Client(), waits: []time.Duration{0, 0}}, sent
}

func next(t *testing.T, sent chan string) string {
	t.Helper()
	select {
	case text := <-sent:
		return text
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent")
		return ""
	}
}

func TestNewMessageSendsAlert(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tg, sent := testTelegram(t, 2)
	inbox.onMessage = tg.alert

	if _, _, err := inbox.add(Message{Kind: "not a kind", Body: "x", FromName: "x"}, ""); err == nil {
		t.Fatal("stored a bad message")
	}
	id, _, err := inbox.add(Message{Kind: "question", Body: "Available in\nMarch?", FromName: "Pat\nSmith"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := next(t, sent), "question from Pat Smith\n\nAvailable in\nMarch?\n\nReply to this message to answer.\n"+id; got != want {
		t.Errorf("alert = %q, want %q", got, want)
	}
}

func TestNostrAlertLeavesOutTheMessage(t *testing.T) {
	m := Message{ID: newID("m_"), Kind: "dm", Body: "secret words", FromName: "npub1pat", Nostr: &NostrRef{}}
	if got := alertText(m); strings.Contains(got, "secret") || strings.Contains(got, "npub1") || !strings.Contains(got, m.ID) {
		t.Errorf("alert = %q", got)
	}
}

func TestLongAlertKeepsTheID(t *testing.T) {
	for _, char := range []string{"x", "\U0001F600"} {
		m := Message{ID: newID("m_"), Kind: "note", Body: strings.Repeat(char, maxBody), FromName: strings.Repeat(char, maxName)}
		got := alertText(m)
		if n := utf16Len(got); n > maxTelegramText || n < maxTelegramText-10 || !strings.HasSuffix(got, "\n"+m.ID) || !strings.Contains(got, "(cut:") {
			t.Errorf("%q: %d units, ends with %q", char, n, got[len(got)-60:])
		}
	}
}

func TestTelegramReplies(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tg := &telegram{token: "7:TOKEN", chatID: "42"}
	add := func(body string) Message {
		id, _, err := inbox.add(Message{Kind: "question", Body: body, FromName: "Pat"}, "")
		if err != nil {
			t.Fatal(err)
		}
		m, err := inbox.get(id)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	other := add("other")
	m := add("Reply to this message to answer.\n" + other.ID) // must not be taken for the id
	direct := Message{ID: newID("m_"), Kind: "dm", Body: "x", Nostr: &NostrRef{}}
	if err := inbox.store.put(direct); err != nil {
		t.Fatal(err)
	}

	reply := func(change func(*telegramMessage)) telegramMessage {
		msg := telegramMessage{Date: now.Unix(), Text: " Yes. ", ReplyTo: &telegramMessage{Text: alertText(m)}}
		msg.From.ID, msg.Chat.ID, msg.Chat.Type, msg.ReplyTo.From.ID = 42, 42, "private", 7
		if change != nil {
			change(&msg)
		}
		return msg
	}
	for name, tc := range map[string]struct {
		change func(*telegramMessage)
		want   string
	}{
		"another user":        {func(m *telegramMessage) { m.From.ID, m.Chat.ID = 43, 43 }, ""},
		"another user here":   {func(m *telegramMessage) { m.From.ID = 43 }, ""},
		"a group":             {func(m *telegramMessage) { m.Chat.Type = "group" }, ""},
		"not a reply":         {func(m *telegramMessage) { m.ReplyTo = nil }, "To answer a message"},
		"an old message":      {func(m *telegramMessage) { m.ReplyTo = nil; m.Date -= 3600 }, ""},
		"reply to oneself":    {func(m *telegramMessage) { m.ReplyTo.From.ID = 42 }, "not an alert"},
		"reply to other text": {func(m *telegramMessage) { m.ReplyTo.Text = "Grafana alert" }, "not an alert"},
		"a photo":             {func(m *telegramMessage) { m.Text = "" }, "Only text"},
		"a deleted message":   {func(m *telegramMessage) { m.ReplyTo.Text = newID("m_") }, "no longer in the inbox"},
		"a Nostr message":     {func(m *telegramMessage) { m.ReplyTo.Text = alertText(direct) }, "came over Nostr"},
	} {
		got := tg.takeReply(inbox, reply(tc.change), now)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: said %q, want %q", name, got, tc.want)
		}
	}
	msgs, err := inbox.all()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Answer != nil {
			t.Fatalf("saved an answer that it should not have: %+v", m)
		}
	}

	at := func(text string, ago time.Duration) telegramMessage {
		return reply(func(m *telegramMessage) { m.Text = text; m.Date = now.Add(-ago).Unix() })
	}
	for _, tc := range []struct {
		msg          telegramMessage
		said, answer string
	}{
		{at("Yes.", 3*time.Minute), "Saved. The agent of Pat", "Yes."},
		{at("Yes.", 3*time.Minute), "", "Yes."}, // the same one, after a restart
		{at("Late.", 4*time.Minute), "newer answer", "Yes."},
		{at("No.", time.Minute), "in place of the earlier answer", "No."},
	} {
		got := tg.takeReply(inbox, tc.msg, now)
		if (tc.said == "") != (got == "") || !strings.Contains(got, tc.said) {
			t.Errorf("%q: said %q, want %q", tc.msg.Text, got, tc.said)
		}
		if saved, _ := inbox.get(m.ID); saved.Answer == nil || saved.Answer.Text != tc.answer {
			t.Errorf("%q: answer = %+v, want %q", tc.msg.Text, saved.Answer, tc.answer)
		}
	}
	if o, _ := inbox.get(other.ID); o.Answer != nil {
		t.Errorf("the answer went to the wrong message: %+v", o)
	}
}

func TestTakeRepliesConfirmsEachUpdate(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := inbox.add(Message{Kind: "note", Body: "Hi.", FromName: "Pat"}, "")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := inbox.get(id)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	offsets, sent := make(chan int64, 2), make(chan string, 2)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Offset int64  `json:"offset"`
			Text   string `json:"text"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sent <- in.Text
			return
		}
		offsets <- in.Offset
		if in.Offset != 0 {
			<-ctx.Done()
			return
		}
		text, _ := json.Marshal(alertText(m))
		fmt.Fprintf(w, `{"ok":true,"result":[{"update_id":8},{"update_id":9,"message":{"date":%d,"text":"Hello.",
			"from":{"id":42},"chat":{"id":42,"type":"private"},"reply_to_message":{"from":{"id":7},"text":%s}}}]}`, time.Now().Unix(), text)
	}))
	defer api.Close()
	defer cancel()
	done := make(chan struct{})
	go func() {
		(&telegram{api: api.URL, token: "7:TOKEN", chatID: "42", client: api.Client()}).takeReplies(ctx, inbox)
		close(done)
	}()
	if got := next(t, sent); !strings.HasPrefix(got, "Saved.") {
		t.Errorf("said %q", got)
	}
	if first, second := <-offsets, <-offsets; first != 0 || second != 10 {
		t.Errorf("offsets %d, %d, want 0, 10", first, second)
	}
	if m, _ := inbox.get(id); m.Answer == nil || m.Answer.Text != "Hello." {
		t.Errorf("answer = %+v", m.Answer)
	}
	cancel()
	<-done
}

func TestAlertErrorsHideTheToken(t *testing.T) {
	refused := httptest.NewServer(http.NotFoundHandler())
	refused.Close()
	rejects := httptest.NewServer(http.NotFoundHandler())
	defer rejects.Close()
	for _, api := range []string{refused.URL, rejects.URL} {
		err := (&telegram{api: api, token: "TOKEN", chatID: "42", client: http.DefaultClient}).send("hi")
		if err == nil || strings.Contains(err.Error(), "TOKEN") {
			t.Errorf("want an error without the token, got %v", err)
		}
	}
}

func TestTelegramFromEnv(t *testing.T) {
	for _, tc := range []struct {
		token, chat string
		on, bad     bool
	}{{"", "", false, false}, {"a", "b", true, false}, {"a", "", false, true}, {"", "b", false, true}} {
		t.Setenv("TELEGRAM_BOT_TOKEN", tc.token)
		t.Setenv("TELEGRAM_CHAT_ID", tc.chat)
		got, err := telegramFromEnv()
		if (got != nil) != tc.on || (err != nil) != tc.bad {
			t.Errorf("%+v: got %v, %v", tc, got, err)
		}
	}
}
