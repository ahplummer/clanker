package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	h, err := newHandler("https://example.test")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts
}

func TestHTTPRoutes(t *testing.T) {
	ts := newTestServer(t)
	for _, tc := range []struct {
		path   string
		status int
		want   string
	}{
		{"/", 200, "https://example.test/mcp"},
		{"/llms.txt", 200, "https://example.test/repos/gostafson"},
		{"/resume.md", 200, "73 Prime, LLC"},
		{"/repos.json", 200, `"name": "gostafson"`},
		{"/repos/gostafson", 200, "## README"},
		{"/repos/nope", 404, ""},
		{"/nope", 404, ""},
	} {
		resp, err := http.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.status {
			t.Errorf("%s: status %d, want %d", tc.path, resp.StatusCode, tc.status)
		}
		if !strings.Contains(string(body), tc.want) {
			t.Errorf("%s: body does not contain %q", tc.path, tc.want)
		}
	}
}

func TestMCPTools(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 3 {
		t.Errorf("got %d tools, want 3", len(tools.Tools))
	}

	for _, tc := range []struct {
		tool    string
		args    map[string]any
		want    string
		isError bool
	}{
		{"get_resume", nil, "LSU-Shreveport", false},
		{"list_repos", map[string]any{"query": "sprinkler"}, "pirain", false},
		{"list_repos", map[string]any{"query": "zzznotarepo"}, `"repos":[]`, false},
		{"get_repo", map[string]any{"name": "GOSTAFSON"}, "github.com/ahplummer/gostafson", false},
		{"get_repo", map[string]any{"name": "nope"}, "list_repos", true},
	} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Errorf("%s: %v", tc.tool, err)
			continue
		}
		if res.IsError != tc.isError {
			t.Errorf("%s %v: IsError = %t, want %t", tc.tool, tc.args, res.IsError, tc.isError)
		}
		text, ok := res.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(text.Text, tc.want) {
			t.Errorf("%s %v: result does not contain %q", tc.tool, tc.args, tc.want)
		}
	}
}

func TestSearchRepos(t *testing.T) {
	repos := []Repo{
		{RepoSummary: RepoSummary{Name: "a", Language: "Go"}, Readme: "Vault and AWS"},
		{RepoSummary: RepoSummary{Name: "b", Language: "Python"}, Readme: "aws only"},
	}
	for _, tc := range []struct {
		query, language string
		want            int
	}{
		{"", "", 2}, {"aws", "", 2}, {"aws vault", "", 1}, {"", "go", 1}, {"vault", "python", 0},
	} {
		if got := len(searchRepos(repos, tc.query, tc.language)); got != tc.want {
			t.Errorf("searchRepos(%q, %q) = %d results, want %d", tc.query, tc.language, got, tc.want)
		}
	}
}
