package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Owner is the person this server is about, from content/owner.json.
type Owner struct {
	ID           string    `json:"id"` // also the path of the MCP server
	Name         string    `json:"name"`
	ShortName    string    `json:"short_name"`
	Tagline      string    `json:"tagline"`
	About        string    `json:"about"`
	BaseURL      string    `json:"base_url"` // the BASE_URL setting overrides it
	Website      string    `json:"website"`
	GitHubUser   string    `json:"github_user"` // for scripts/sync-repos.sh
	ResumeURL    string    `json:"resume_url"`
	ResumeDate   string    `json:"resume_date"` // when content/resume.md last changed in substance
	Channels     []Channel `json:"channels"`
	ExampleTopic string    `json:"example_topic"`
	Starters     []string  `json:"starters"`
	// Nostr is the server's own identity, not the owner's personal one. The
	// domain of the address verifies it in /.well-known/nostr.json.
	Nostr struct {
		Address string `json:"address"`
		Npub    string `json:"npub"`
	} `json:"nostr"`

	resumeDate time.Time
}

// Channel is a place to find the owner.
type Channel struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

//go:embed content/owner.json
var ownerJSON []byte

var owner = mustParseOwnerFile(ownerJSON)

func parseOwnerFile(data []byte) (Owner, error) {
	var o Owner
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields() // catches misspelled names
	if err := dec.Decode(&o); err != nil {
		return o, fmt.Errorf("content/owner.json: %w", err)
	}
	var err error
	if o.resumeDate, err = time.Parse(time.DateOnly, o.ResumeDate); err != nil {
		return o, fmt.Errorf("content/owner.json: resume_date must look like 2026-12-31, not %q", o.ResumeDate)
	}
	return o, nil
}

func mustParseOwnerFile(data []byte) Owner {
	o, err := parseOwnerFile(data)
	if err != nil {
		panic(err)
	}
	return o
}

// Endpoint is the path of the MCP server.
func (o Owner) Endpoint() string { return "/" + o.ID }

// WebsiteName is the website without its scheme.
func (o Owner) WebsiteName() string { return strings.TrimPrefix(o.Website, "https://") }
