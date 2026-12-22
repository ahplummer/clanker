package main

import (
	"context"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxAgent = 200

// logEvent writes one line of JSON to the log, for the dashboard. Leave out
// addresses and search words.
func logEvent(event string, fields map[string]any) {
	line := map[string]any{"time": time.Now().UTC(), "event": event}
	for k, v := range fields {
		line[k] = v
	}
	text, err := compactJSON(line)
	if err != nil {
		log.Printf("event %s: %v", event, err)
		return
	}
	log.Print(text)
}

// logCalls logs every tool call. Callers choose the tool name, so a name that
// is not in tools is logged as unknown.
func logCalls(tools []string) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			call, ok := req.(*mcp.CallToolRequest)
			if !ok {
				return next(ctx, method, req)
			}
			start := time.Now()
			res, err := next(ctx, method, req)
			took := time.Since(start)

			tool := "unknown"
			if slices.Contains(tools, call.Params.Name) {
				tool = call.Params.Name
			}
			var header http.Header
			if call.Extra != nil {
				header = call.Extra.Header
			}
			agent := header.Get("User-Agent")
			result, _ := res.(*mcp.CallToolResult)
			logEvent("call", map[string]any{
				"tool":  tool,
				"ms":    float64(took.Microseconds()) / 1000,
				"ok":    err == nil && result != nil && !result.IsError,
				"agent": agent[:min(maxAgent, len(agent))],
			})
			return res, err
		}
	}
}

// logMessage logs a new message with its text. Senders choose the kind, so one
// that is not in the list is logged as other.
func logMessage(id, kind, from, text string) {
	if !slices.Contains([]string{"question", "lead", "comment", "correction", "note", "receipt"}, kind) {
		kind = "other"
	}
	// Influx stores kind as a tag and needs at least one number with it.
	logEvent("message", map[string]any{
		"kind": kind, "count": 1, "id": id, "from": printable(from), "text": printable(text),
	})
}

func logInbox(b *Inbox) {
	msgs, err := b.all()
	if err != nil {
		log.Printf("inbox count: %v", err)
		return
	}
	unanswered := 0
	for _, m := range msgs {
		if m.Answer == nil {
			unanswered++
		}
	}
	logEvent("inbox", map[string]any{"total": len(msgs), "unanswered": unanswered})
}

// logInboxHourly logs the inbox counts now and then every hour.
func logInboxHourly(b *Inbox) {
	logInbox(b)
	for range time.Tick(time.Hour) {
		logInbox(b)
	}
}
