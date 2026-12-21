package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// RepoSummary is the listing view of a repo.
type RepoSummary struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	URL         string    `json:"url"`
	Language    string    `json:"language"`
	Archived    bool      `json:"archived"`
	Stars       int       `json:"stars"`
	PushedAt    time.Time `json:"pushed_at"`
}

// Repo is a repo with its README.
type Repo struct {
	RepoSummary
	Readme string `json:"readme"`
}

func loadRepos(data []byte) ([]Repo, error) {
	var repos []Repo
	if err := json.Unmarshal(data, &repos); err != nil {
		return nil, fmt.Errorf("parse repos.json: %w", err)
	}
	for i := range repos {
		if repos[i].Description == "" {
			repos[i].Description = firstProseLine(repos[i].Readme)
		}
	}
	return repos, nil
}

// firstProseLine returns the first README line that reads as a sentence. It
// stands in for a missing GitHub description.
func firstProseLine(readme string) string {
	inFence := false
	for _, line := range strings.Split(readme, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if inFence || line == "" || strings.ContainsAny(line[:1], "#*-<>![|=`0123456789") {
			continue
		}
		if r := []rune(line); len(r) > 200 {
			return string(r[:200]) + "..."
		}
		return line
	}
	return ""
}

// searchRepos returns repos that contain every word of query and match
// language. Empty filters match everything. Input order is kept.
func searchRepos(repos []Repo, query, language string) []RepoSummary {
	words := strings.Fields(strings.ToLower(query))
	out := []RepoSummary{}
	for _, r := range repos {
		if language != "" && !strings.EqualFold(language, r.Language) {
			continue
		}
		text := strings.ToLower(strings.Join([]string{r.Name, r.Description, r.Language, r.Readme}, "\n"))
		match := true
		for _, w := range words {
			if !strings.Contains(text, w) {
				match = false
				break
			}
		}
		if match {
			out = append(out, r.RepoSummary)
		}
	}
	return out
}

func findRepo(repos []Repo, name string) (Repo, bool) {
	for _, r := range repos {
		if strings.EqualFold(r.Name, name) {
			return r, true
		}
	}
	return Repo{}, false
}

func (r Repo) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", r.Name)
	if r.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", r.Description)
	}
	fmt.Fprintf(&b, "- URL: %s\n", r.URL)
	if r.Language != "" {
		fmt.Fprintf(&b, "- Primary language: %s\n", r.Language)
	}
	fmt.Fprintf(&b, "- Stars: %d\n- Last push: %s\n- Archived: %t\n", r.Stars, r.PushedAt.Format(time.DateOnly), r.Archived)
	if r.Readme == "" {
		b.WriteString("\nThis repo has no README.\n")
	} else {
		fmt.Fprintf(&b, "\n## README\n\n%s\n", strings.TrimSpace(r.Readme))
	}
	return b.String()
}
