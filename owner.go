package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"fiatjaf.com/nostr/nip19"
)

// Owner is the person this server is about, from content/owner.json.
type Owner struct {
	ID           string        `json:"id"` // also the path of the MCP server
	Name         string        `json:"name"`
	ShortName    string        `json:"short_name"`
	Tagline      string        `json:"tagline"`
	About        string        `json:"about"`
	BaseURL      string        `json:"base_url"` // the BASE_URL setting overrides it
	Website      string        `json:"website"`
	GitHubUser   string        `json:"github_user"` // for scripts/sync-repos.sh
	ResumeURL    string        `json:"resume_url"`
	ResumeDate   string        `json:"resume_date"` // when content/resume.md last changed in substance
	Channels     []Channel     `json:"channels"`
	ExampleTopic string        `json:"example_topic"`
	Starters     []string      `json:"starters"`
	Nostr        NostrIdentity `json:"nostr"`

	resumeDate time.Time
}

// NostrIdentity is the server's own identity, not the owner's personal one. The
// domain of the address verifies it in /.well-known/nostr.json.
type NostrIdentity struct {
	Address string `json:"address"`
	Npub    string `json:"npub"`
}

// Channel is a place to find the owner.
type Channel struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

//go:embed content/owner.json
var ownerJSON []byte

var owner, ownerErr = parseOwnerFile(ownerJSON)

// placeholders mark text that a new owner has not replaced yet.
var placeholders = regexp.MustCompile(`(?i)replace[-_ ]me|your-name-here|yourname\.example`)

var ownerID = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func parseOwnerFile(data []byte) (Owner, error) {
	var o Owner
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // catches misspelled names
	if err := dec.Decode(&o); err != nil {
		return o, fmt.Errorf("content/owner.json: %w", err)
	}
	problems := o.problems()
	for i, line := range strings.Split(string(data), "\n") {
		if placeholders.MatchString(line) {
			problems = append(problems, fmt.Sprintf("line %d is still a placeholder: %s", i+1, strings.TrimSpace(line)))
		}
	}
	if len(problems) > 0 {
		return o, errors.New("content/owner.json needs changes:\n  " + strings.Join(problems, "\n  "))
	}
	o.resumeDate, _ = time.Parse(time.DateOnly, o.ResumeDate) // checked above
	return o, nil
}

// checkContent reports what the owner still has to fill in.
func checkContent() error {
	if ownerErr != nil {
		return ownerErr
	}
	if strings.TrimSpace(resumeMD) == "" {
		return errors.New("content/resume.md is empty")
	}
	if p := placeholders.FindString(resumeMD); p != "" {
		return fmt.Errorf("content/resume.md: %q is still a placeholder", p)
	}
	_, err := loadRepos(reposJSON)
	return err
}

// filled reports whether s is worth checking: not empty, and not a placeholder.
func filled(s string) bool { return s != "" && !placeholders.MatchString(s) }

func (o Owner) problems() []string {
	var out []string
	for _, f := range []struct{ name, value string }{
		{"id", o.ID}, {"name", o.Name}, {"short_name", o.ShortName}, {"tagline", o.Tagline}, {"about", o.About},
		{"base_url", o.BaseURL}, {"website", o.Website}, {"resume_url", o.ResumeURL}, {"resume_date", o.ResumeDate},
		{"example_topic", o.ExampleTopic},
	} {
		if strings.TrimSpace(f.value) == "" {
			out = append(out, f.name+" is missing")
		}
	}
	if filled(o.ID) && !ownerID.MatchString(o.ID) {
		out = append(out, fmt.Sprintf("id can only have lowercase letters, digits and single hyphens, not %q", o.ID))
	}
	if _, err := time.Parse(time.DateOnly, o.ResumeDate); err != nil && filled(o.ResumeDate) {
		out = append(out, fmt.Sprintf("resume_date must look like 2026-12-31, not %q", o.ResumeDate))
	}
	links := []Channel{{"base_url", o.BaseURL}, {"website", o.Website}, {"resume_url", o.ResumeURL}}
	for i, c := range o.Channels {
		if c.Name == "" || c.URL == "" {
			out = append(out, fmt.Sprintf("channel %d needs a name and a url", i+1))
		}
		links = append(links, Channel{"the url of channel " + strconv.Itoa(i+1), c.URL})
	}
	for _, l := range links {
		if u, err := url.Parse(l.URL); filled(l.URL) && (err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http") {
			out = append(out, fmt.Sprintf("%s must be a full address such as https://example.com, not %q", l.Name, l.URL))
		}
	}
	if len(o.Starters) == 0 || slices.Contains(o.Starters, "") {
		out = append(out, "starters needs at least one example question, and none can be empty")
	}
	if o.HasNostr() {
		if name, domain, ok := strings.Cut(o.Nostr.Address, "@"); !ok || name == "" || domain == "" {
			out = append(out, fmt.Sprintf("nostr.address must look like name@example.com, not %q", o.Nostr.Address))
		}
		if prefix, _, err := nip19.Decode(o.Nostr.Npub); err != nil || prefix != "npub" {
			out = append(out, "nostr.npub is not a valid npub")
		}
	}
	return out
}

// HasNostr reports whether the server shows a Nostr identity. It is optional.
func (o Owner) HasNostr() bool { return o.Nostr != NostrIdentity{} }

// Endpoint is the path of the MCP server.
func (o Owner) Endpoint() string { return "/" + o.ID }

// WebsiteName is the website without its scheme.
func (o Owner) WebsiteName() string { return strings.TrimPrefix(o.Website, "https://") }
