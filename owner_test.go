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
		"resume_date": "2026-01-02", "example_topic": "rye", "starters": ["What does Sam bake?"]}`))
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
	personal := regexp.MustCompile(`(?i)allen|plummer|73.?prime|wendy|oklahoma|terraform|nostr|npub|null`) // Sam has no Nostr identity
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
	if !strings.Contains(text, "how_to_reach_sam") || !strings.Contains(text, "What does Sam bake?") {
		t.Errorf("start_here = %s", text)
	}
}

func TestContentIsComplete(t *testing.T) {
	if err := checkContent(); err != nil {
		t.Fatal(err)
	}
	old := resumeMD
	t.Cleanup(func() { resumeMD = old })
	for _, resume := range []string{" \n", "# REPLACE-ME"} {
		resumeMD = resume
		if err := checkContent(); err == nil || !strings.Contains(err.Error(), "resume.md") {
			t.Errorf("resume %q: error %v", resume, err)
		}
	}
}

func TestOwnerFileMistakes(t *testing.T) {
	good := string(ownerJSON)
	for _, tc := range []struct{ old, new, want string }{
		{`"tagline"`, `"tagilne"`, "tagilne"},
		{`"2026-12-21"`, `"December"`, "resume_date must look like"},
		{`"id": "allen"`, `"id": "Allen P"`, "id can only have"},
		{`"id": "allen"`, `"id": ""`, "id is missing"},
		{`"short_name": "Allen"`, `"short_name": "REPLACE-ME"`, "placeholder"},
		{`"website": "https://ahplummer.com"`, `"website": "ahplummer.com"`, "website must be a full address"},
		{`"url": "https://gitlab.com/73prime"`, `"url": ""`, "channel 3 needs"},
		{`"clanker@ahplummer.com"`, `"clanker"`, "nostr.address must look like"},
		{owner.Nostr.Npub, "npub1wrong", "nostr.npub is not"},
		{owner.Nostr.Npub, "", "nostr.npub is not"},
	} {
		bad := strings.Replace(good, tc.old, tc.new, 1)
		if bad == good {
			t.Fatalf("%s is not in owner.json", tc.old)
		}
		if _, err := parseOwnerFile([]byte(bad)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want %q", tc.new, err, tc.want)
		}
	}
	_, err := parseOwnerFile([]byte(`{}`))
	if err == nil || strings.Count(err.Error(), "is missing") != 10 {
		t.Errorf("an empty file should list every missing field: %v", err)
	}
}
