package main

import (
	"io"
	"regexp"
	"strings"
	"testing"
)

// With another owner and other content, nothing of the first owner may be left.
func TestNothingPersonalOutsideTheContent(t *testing.T) {
	oldOwner, oldResume, oldRepos := owner, resumeMD, reposJSON
	t.Cleanup(func() { owner, resumeMD, reposJSON = oldOwner, oldResume, oldRepos })
	var err error
	owner, err = parseOwnerFile([]byte(`{"id": "sam", "name": "Sam Doe", "short_name": "Sam", "tagline": "a baker",
		"about": "Sam bakes.", "base_url": "https://sam.example", "website": "https://doe.example", "resume_url": "https://doe.example/cv",
		"resume_date": "2026-01-02", "example_topic": "rye", "nostr": {"address": "bot@doe.example", "npub": "npub1sam"}}`))
	if err != nil {
		t.Fatal(err)
	}
	resumeMD, reposJSON = "# Sam Doe", []byte(`[]`)

	signer, err := newSigner(generateSeed())
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := newTestServer(t, signer, inbox)
	personal := regexp.MustCompile(`(?i)allen|plummer|73.?prime|wendy|oklahoma|terraform|` + oldOwner.Nostr.Npub)
	check := func(name, text string) {
		if found := personal.FindString(text); found != "" {
			t.Errorf("%s still has %q", name, found)
		}
	}
	for _, path := range []string{"/", "/sam", "/llms.txt", "/resume.md", "/repos.json", "/.well-known/mcp.json", "/.well-known/key"} {
		res, err := ts.Client().Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Errorf("%s: status %d", path, res.StatusCode)
		}
		check(path, string(body))
	}
	session := connect(t, ts)
	init := session.InitializeResult()
	check("instructions", init.Instructions+init.ServerInfo.Name+init.ServerInfo.Title)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		check(tool.Name, tool.Description)
	}
	_, text := call(t, session, "start_here", nil)
	check("start_here", text)
	if !strings.Contains(text, "how_to_reach_sam") || !strings.Contains(text, "bot@doe.example") {
		t.Errorf("start_here = %s", text)
	}
}

func TestOwnerFileMistakes(t *testing.T) {
	for file, want := range map[string]string{
		`{"nmae": "Sam", "resume_date": "2026-01-02"}`: "nmae",
		`{"name": "Sam", "resume_date": "January"}`:    "resume_date",
		`{"name": "Sam",}`:                             "owner.json",
	} {
		if _, err := parseOwnerFile([]byte(file)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want one about %q", file, err, want)
		}
	}
}
