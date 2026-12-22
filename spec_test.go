package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testBase = "https://example.test"

func newTestServer(t *testing.T, signer *Signer, inbox *Inbox) *httptest.Server {
	t.Helper()
	h, err := newHandler(testBase, signer, inbox)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func connect(t *testing.T, ts *httptest.Server) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: ts.URL + owner.Endpoint()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res, res.Content[0].(*mcp.TextContent).Text
}

// results decodes the results field of a successful answer into out.
func results(t *testing.T, text string, out any) {
	t.Helper()
	var env struct {
		Spec    string          `json:"spec"`
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		t.Fatalf("%v in %s", err, text)
	}
	if env.Spec != spec {
		t.Errorf("spec = %q, want %q", env.Spec, spec)
	}
	if err := json.Unmarshal(env.Results, out); err != nil {
		t.Fatal(err)
	}
}

func TestReadTools(t *testing.T) {
	s := connect(t, newTestServer(t, nil, nil))
	for _, tc := range []struct {
		tool    string
		args    map[string]any
		want    string
		isError bool
	}{
		{"start_here", nil, `"whats_new"`, false},
		{"catalog", nil, `"id":"repos"`, false},
		{"collections", nil, `"id":"resume"`, false},
		{"catalog", map[string]any{"collection": "repos"}, "repo-prooftimer", false},
		{"catalog", map[string]any{"collection": "nope"}, "no collection", true},
		{"search", map[string]any{"query": "thermometer"}, "repo-prooftimer", false},
		{"search", map[string]any{"query": "zzznotarepo"}, `"total":0`, false},
		{"search", map[string]any{"query": "?"}, "at least one word", true},
		{"get_item", map[string]any{"id": "resume"}, "Springfield Baking School", false},
		{"get_item", map[string]any{"id": "repo-PROOFTIMER"}, "github.com/sam-doe/ProofTimer", false},
		{"get_item", map[string]any{"id": "nope"}, "use catalog", true},
		{"replies", nil, "sender_token", true},
		{"send", map[string]any{"kind": "note", "body": "hi", "from_name": "x"}, "nothing was stored", true},
	} {
		res, text := call(t, s, tc.tool, tc.args)
		if res.IsError != tc.isError || !strings.Contains(text, tc.want) {
			t.Errorf("%s %v: IsError = %t, want %t with %q in: %.200s", tc.tool, tc.args, res.IsError, tc.isError, tc.want, text)
		}
	}
	if _, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "nope"}); err == nil {
		t.Error("an unknown tool did not fail")
	}
}

func TestSearchRanksTitleFirst(t *testing.T) {
	items := []Item{
		{ID: "body", Title: "x", Text: "about vault"},
		{ID: "title", Title: "Vault demo"},
		{ID: "good", Title: "good things"},
	}
	hits := searchItems(items, "vault")
	if len(hits) != 2 || hits[0].ID != "title" {
		t.Errorf("vault: got %v", hits)
	}
	if hits := searchItems(items, "go"); len(hits) != 0 {
		t.Errorf("go matched part of a word: %v", hits)
	}
}

func TestSignature(t *testing.T) {
	signer, err := newSigner(generateSeed())
	if err != nil {
		t.Fatal(err)
	}
	s := connect(t, newTestServer(t, signer, nil))
	res, text := call(t, s, "get_item", map[string]any{"id": "resume"})
	obj := res.Meta["clanker/signature"].(map[string]any)
	payload := obj["payload"].(string)
	sig, err := base64.RawURLEncoding.DecodeString(obj["signature"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(signer.key.Public().(ed25519.PublicKey), []byte(payload), sig) {
		t.Error("the signature does not verify over the payload")
	}
	var p struct{ Issuer, Tool, Content string }
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		t.Fatal(err)
	}
	if p.Content != text || p.Issuer != testBase+owner.Endpoint() || p.Tool != "get_item" {
		t.Error("the payload does not commit to the answer that was delivered")
	}
	if _, err := newSigner("short"); err == nil {
		t.Error("accepted a bad key")
	}
}
