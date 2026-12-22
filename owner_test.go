package main

import (
	"io"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The tests use a made-up owner, so that they pass whatever is in content.
// contentErr is what checkContent said about the real one.
var contentErr error

func TestMain(m *testing.M) {
	contentErr = checkContent()
	var data [3][]byte
	for i, name := range []string{"owner.json", "resume.md", "repos.json"} {
		var err error
		if data[i], err = os.ReadFile("testdata/" + name); err != nil {
			log.Fatal(err)
		}
	}
	if owner, ownerErr = parseOwnerFile(data[0]); ownerErr != nil {
		log.Fatal("testdata: ", ownerErr)
	}
	resumeMD, reposJSON = string(data[1]), data[2]
	os.Exit(m.Run())
}

func TestContentIsComplete(t *testing.T) {
	if contentErr != nil {
		t.Fatal(contentErr)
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

// Without a Nostr identity nothing may mention Nostr, and nothing of the
// author's own details may be left in the code.
func TestNothingPersonalOutsideTheContent(t *testing.T) {
	old := owner
	t.Cleanup(func() { owner = old })
	owner.Nostr, owner.Channels = NostrIdentity{}, nil

	signer, err := newSigner(generateSeed())
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := openInbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := newTestServer(t, signer, inbox)
	personal := regexp.MustCompile(`(?i)allen|plummer|73.?prime|wendy|oklahoma|terraform|nostr|npub|null`)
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

func TestOwnerFileMistakes(t *testing.T) {
	data, err := os.ReadFile("testdata/owner.json")
	if err != nil {
		t.Fatal(err)
	}
	good := string(data)
	for _, tc := range []struct{ old, new, want string }{
		{`"tagline"`, `"tagilne"`, "tagilne"},
		{`"2026-01-02"`, `"December"`, "resume_date must look like"},
		{`"id": "sam"`, `"id": "Sam Doe"`, "id can only have"},
		{`"id": "sam"`, `"id": ""`, "id is missing"},
		{`"short_name": "Sam"`, `"short_name": "REPLACE-ME"`, "line 4 is still a placeholder"},
		{`"website": "https://doe.example"`, `"website": "doe.example"`, "website must be a full address"},
		{`"url": "https://doe.example"`, `"url": ""`, "channel 1 needs"},
		{`"bot@doe.example"`, `"bot"`, "nostr.address must look like"},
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
	_, err = parseOwnerFile([]byte(`{}`))
	if err == nil || strings.Count(err.Error(), "is missing") != 10 {
		t.Errorf("an empty file should list every missing field: %v", err)
	}
}

// Someone who copies the example must be told about everything left to fill in.
func TestExampleHasToBeFilledIn(t *testing.T) {
	data, err := os.ReadFile("example/owner.json")
	if err != nil {
		t.Fatal(err)
	}
	_, err = parseOwnerFile(data)
	if err == nil {
		t.Fatal("the example was accepted as it is")
	}
	if got, want := strings.Count(err.Error(), "still a placeholder"), strings.Count(string(data), "REPLACE-ME"); got != want {
		t.Errorf("%d placeholders reported, want %d: %v", got, want, err)
	}
	if strings.Contains(err.Error(), "must") || strings.Contains(err.Error(), "missing") {
		t.Errorf("the example has other problems: %v", err)
	}
	resume, err := os.ReadFile("example/resume.md")
	if err != nil || !placeholders.Match(resume) {
		t.Errorf("example/resume.md needs a placeholder: %v", err)
	}
	repos, err := os.ReadFile("example/repos.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadRepos(repos); err != nil {
		t.Error(err)
	}
}
