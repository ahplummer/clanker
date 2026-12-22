package main

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// captureLog collects the log until the returned function is called.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var buf bytes.Buffer
	out, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	restore := func() { log.SetOutput(out); log.SetFlags(flags) }
	t.Cleanup(restore)
	return func() string {
		restore()
		return buf.String()
	}
}

func events(t *testing.T, text string) []map[string]any {
	t.Helper()
	var got []map[string]any
	for line := range strings.Lines(text) {
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		stamp, _ := e["time"].(string)
		if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
			t.Errorf("time in %q: %v", line, err)
		}
		got = append(got, e)
	}
	return got
}

func TestCallsAndMessagesAreLogged(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := connect(t, newTestServer(t, nil, inbox))
	stop := captureLog(t)
	call(t, s, "search", map[string]any{"query": "privateword"})
	call(t, s, "get_item", map[string]any{"id": "privateword"})
	call(t, s, "send", map[string]any{"kind": "question", "body": "Line \"one\"\nline <b>two</b>\x1b", "from_name": "Pat"})
	call(t, s, "send", map[string]any{"kind": "madeupkind", "body": "Hi."})
	if _, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "madeuptool"}); err == nil {
		t.Error("an unknown tool did not fail")
	}
	text := stop()

	for _, private := range []string{"privateword", "madeupkind", "madeuptool", "127.0.0.1"} {
		if strings.Contains(text, private) {
			t.Errorf("the log contains %q:\n%s", private, text)
		}
	}
	var got []string
	for _, e := range events(t, text) {
		switch e["event"] {
		case "call":
			if ms, ok := e["ms"].(float64); !ok || ms < 0 {
				t.Errorf("ms = %v", e["ms"])
			}
			if agent, _ := e["agent"].(string); agent == "" {
				t.Errorf("no agent in %v", e)
			}
			status := "failed"
			if e["ok"] == true {
				status = "ok"
			}
			got = append(got, e["tool"].(string)+" "+status)
		case "message":
			if e["count"] != 1.0 {
				t.Errorf("count = %v", e["count"])
			}
			if id, _ := e["id"].(string); !messageIDRe.MatchString(id) {
				t.Errorf("id = %v", e["id"])
			}
			if e["kind"] == "question" && (e["from"] != "Pat" || e["text"] != "Line \"one\"\nline <b>two</b>") {
				t.Errorf("from = %q, text = %q", e["from"], e["text"])
			}
			got = append(got, "message "+e["kind"].(string))
		}
	}
	want := "search ok, get_item failed, message question, send ok, message other, send ok, unknown failed"
	if strings.Join(got, ", ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, ", "), want)
	}
}

func TestInboxCountsAreLogged(t *testing.T) {
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		id, _, err := inbox.add(Message{Kind: "note", Body: "Hi."}, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := inbox.reply(id, "Hello."); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := inbox.add(Message{Kind: "note", Body: "Hi."}, ""); err != nil {
		t.Fatal(err)
	}
	stop := captureLog(t)
	logInbox(inbox)
	got := events(t, stop())
	if len(got) != 1 || got[0]["event"] != "inbox" || got[0]["total"] != 3.0 || got[0]["unanswered"] != 1.0 {
		t.Errorf("got %v", got)
	}
}
