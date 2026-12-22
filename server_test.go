package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestHTTPRoutes(t *testing.T) {
	signer, err := newSigner(generateSeed())
	if err != nil {
		t.Fatal(err)
	}
	ts := newTestServer(t, signer, nil)
	for _, tc := range []struct {
		path   string
		status int
		want   string
	}{
		{"/", 200, testBase + "/sam"},
		{"/sam", 200, "For agents"},
		{"/llms.txt", 200, testBase + "/repos/ProofTimer"},
		{"/resume.md", 200, "Doe Bread"},
		{"/repos.json", 200, `"name": "ProofTimer"`},
		{"/repos/ProofTimer", 200, "## README"},
		{"/.well-known/mcp.json", 200, testBase + "/sam"},
		{"/.well-known/key", 200, signer.kid},
		{"/sam/.well-known/key", 200, signer.kid},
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
		if resp.StatusCode != tc.status || !strings.Contains(string(body), tc.want) {
			t.Errorf("%s: status %d, want %d with %q in the body", tc.path, resp.StatusCode, tc.status, tc.want)
		}
	}
}
