package main

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Item is one published thing, in the shape of the askmyclanker/0.1 data model.
type Item struct {
	ID          string    `json:"id"`
	Collection  string    `json:"collection"`
	Kind        string    `json:"kind"`
	Type        string    `json:"type"`
	Title       string    `json:"title"`
	Date        time.Time `json:"date"`
	Summary     string    `json:"summary"`
	OriginalURL string    `json:"original_url"`
	Text        string    `json:"text,omitempty"`
}

// Collection is a group of items.
type Collection struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Items       int    `json:"items"`
}

// resumeDate is when content/resume.md last changed in substance.
var resumeDate = time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)

func buildItems(resume string, repos []Repo) []Item {
	items := []Item{{
		ID:          "resume",
		Collection:  "resume",
		Kind:        "text",
		Type:        "resume",
		Title:       "Allen Plummer's resume",
		Date:        resumeDate,
		Summary:     "Work history, skills, principles, education and contact details.",
		OriginalURL: "https://ahplummer.com/resume.pdf",
		Text:        resume,
	}}
	for _, r := range repos {
		items = append(items, Item{
			ID:          "repo-" + strings.ToLower(r.Name),
			Collection:  "repos",
			Kind:        "text",
			Type:        "project",
			Title:       r.Name,
			Date:        r.PushedAt,
			Summary:     r.Description,
			OriginalURL: r.URL,
			Text:        r.markdown(),
		})
	}
	return items
}

func buildCollections(items []Item) []Collection {
	cols := []Collection{
		{ID: "resume", Title: "Resume", Description: "Allen Plummer's work history, skills and contact details."},
		{ID: "repos", Title: "Open source repos", Description: "Allen Plummer's public GitHub repos with their READMEs. Forks are left out. Dates are the last push."},
	}
	for i := range cols {
		for _, it := range items {
			if it.Collection == cols[i].ID {
				cols[i].Items++
			}
		}
	}
	return cols
}

// listing returns items without their full text, newest first.
func listing(items []Item) []Item {
	out := make([]Item, len(items))
	for i, it := range items {
		it.Text = ""
		out[i] = it
	}
	slices.SortStableFunc(out, func(a, b Item) int { return b.Date.Compare(a.Date) })
	return out
}

func tokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '#' && r != '+'
	})
}

// hasWord matches whole words, plus prefixes for words of four letters or more.
func hasWord(toks []string, word string) bool {
	return slices.ContainsFunc(toks, func(t string) bool {
		return t == word || len(word) >= 4 && strings.HasPrefix(t, word)
	})
}

// searchItems ranks items by how many query words they contain. A hit in the
// title or summary counts more than one in the text.
func searchItems(items []Item, query string) []Item {
	words := tokens(query)
	scores := map[string]int{}
	var hits []Item
	for _, it := range items {
		head, body := tokens(it.Title+" "+it.Summary), tokens(it.Text)
		score := 0
		for _, w := range words {
			if hasWord(head, w) {
				score += 3
			} else if hasWord(body, w) {
				score++
			}
		}
		if score > 0 {
			scores[it.ID] = score
			hits = append(hits, it)
		}
	}
	hits = listing(hits)
	slices.SortStableFunc(hits, func(a, b Item) int { return cmp.Compare(scores[b.ID], scores[a.ID]) })
	return hits
}
