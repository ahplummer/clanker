package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMessageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	open := func() *Inbox {
		inbox, err := openInbox(dir)
		if err != nil {
			t.Fatal(err)
		}
		return inbox
	}
	s := connect(t, newTestServer(t, nil, open()))

	var receipt struct {
		MessageID   string `json:"message_id"`
		SenderToken string `json:"sender_token"`
	}
	_, text := call(t, s, "send", map[string]any{"kind": "question", "body": "Available in March?", "from_name": "Pat"})
	results(t, text, &receipt)
	if !strings.Contains(text, "do not expire") {
		t.Error("the receipt does not say that the id and token keep working")
	}

	_, text = call(t, s, "status", map[string]any{"message_id": receipt.MessageID})
	if !strings.Contains(text, `"status":"received"`) {
		t.Errorf("before the answer: %s", text)
	}

	// A server started later on the same directory must still have it.
	inbox := open()
	if err := inbox.reply(receipt.MessageID, "Yes."); err != nil {
		t.Fatal(err)
	}
	if err := inbox.reply(newID("m_"), "Yes."); !errors.Is(err, errNoMessage) {
		t.Errorf("reply to a missing message: %v", err)
	}
	msgs, err := inbox.all()
	if err != nil || len(msgs) != 1 || msgs[0].Body != "Available in March?" || msgs[0].FromName != "Pat" {
		t.Errorf("all = %+v, %v", msgs, err)
	}

	s = connect(t, newTestServer(t, nil, inbox))
	for _, args := range []map[string]any{
		{"sender_token": receipt.SenderToken},
		{"message_ids": []string{receipt.MessageID}},
	} {
		var got struct {
			Replies []messageStatus `json:"replies"`
			Pending []string        `json:"pending"`
		}
		_, text = call(t, s, "replies", args)
		results(t, text, &got)
		if len(got.Replies) != 1 || got.Replies[0].Answer.Text != "Yes." || len(got.Pending) != 0 {
			t.Errorf("replies %v: %s", args, text)
		}
	}

	for tool, args := range map[string]map[string]any{
		"status":  {"message_id": "../" + receipt.MessageID},
		"replies": {"sender_token": "st_somebodyelsestokenxxxxxxxx"},
		"send":    {"kind": "not a kind", "body": "x", "from_name": "x"},
	} {
		if res, text := call(t, s, tool, args); !res.IsError || strings.Contains(text, "fault") {
			t.Errorf("%s %v: want an error the caller can act on, got %s", tool, args, text)
		}
	}
}

func TestSendAcceptsMessagesFromOtherServers(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := connect(t, newTestServer(t, nil, inbox))
	for _, args := range []map[string]any{
		{"kind": "receipt", "body": "Delivered.", "from_name": "Adam", "reply_via": map[string]string{"clanker": "https://example.com/adam"}, "in_reply_to": "m_W2lg6ckgq8lO"},
		{"kind": "boost", "body": "No name."},
	} {
		if res, text := call(t, s, "send", args); res.IsError {
			t.Errorf("send %v: %s", args, text)
		}
	}
	if msgs, err := inbox.all(); err != nil || len(msgs) != 2 {
		t.Errorf("all = %+v, %v", msgs, err)
	}
}

func TestSendIsRateLimited(t *testing.T) {
	s, err := newFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := range maxSendsPerHour {
		if !s.allowSend(now) {
			t.Fatalf("refused send %d", i+1)
		}
	}
	if s.allowSend(now) {
		t.Error("allowed a send over the limit")
	}
	if !s.allowSend(now.Add(time.Hour)) {
		t.Error("refused a send an hour later")
	}
}
