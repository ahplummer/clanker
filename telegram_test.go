package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewMessageSendsAlert(t *testing.T) {
	type request struct{ path, body string }
	got := make(chan request, 2)
	api := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- request{r.URL.Path, string(body)}
	}))
	defer api.Close()

	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inbox.onMessage = (&telegram{api: api.URL, token: "TOKEN", chatID: "42", client: api.Client()}).alert

	if _, _, err := inbox.add(Message{Kind: "not a kind", Body: "x", FromName: "x"}, ""); err == nil {
		t.Fatal("stored a bad message")
	}
	id, _, err := inbox.add(Message{Kind: "question", Body: "secret words", FromName: "Pat"}, "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-got:
		if r.path != "/botTOKEN/sendMessage" || !strings.Contains(r.body, `"chat_id":"42"`) || !strings.Contains(r.body, id) {
			t.Errorf("unexpected request: %+v", r)
		}
		if strings.Contains(r.body, "secret words") || strings.Contains(r.body, "Pat") {
			t.Errorf("the alert includes the message or its sender: %s", r.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no alert was sent")
	}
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
