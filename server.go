package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	htmltemplate "html/template"
	"net/http"
	"text/template"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	//go:embed content/resume.md
	resumeMD string
	//go:embed content/repos.json
	reposJSON []byte
	//go:embed content/index.html
	indexHTML string
	//go:embed content/llms.txt
	llmsTxt string
)

type listReposInput struct {
	Query    string `json:"query,omitempty" jsonschema:"words to look for in repo names, descriptions and READMEs; every word must match"`
	Language string `json:"language,omitempty" jsonschema:"primary language as GitHub names it, such as Go, Python, HCL or Shell"`
}

type listReposOutput struct {
	Count int           `json:"count"`
	Repos []RepoSummary `json:"repos"`
}

type getRepoInput struct {
	Name string `json:"name" jsonschema:"repo name as returned by list_repos"`
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func newMCPServer(repos []Repo) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{
		Name:    "clanker",
		Title:   "Allen Plummer: resume and open source repos",
		Version: "0.1.0",
	}, &mcp.ServerOptions{
		Instructions: "Answers questions about Allen Plummer. Use get_resume for work history, skills and contact details. Use list_repos to find open source projects and get_repo to read one.",
	})

	closedWorld := false
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closedWorld}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_resume",
		Description: "Get Allen Plummer's full resume in Markdown: experience, skills, principles, education and contact details.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return textResult(resumeMD), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_repos",
		Description: "List Allen Plummer's public GitHub repos, most recently pushed first. Forks are left out. Optionally filter by words or language.",
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listReposInput) (*mcp.CallToolResult, listReposOutput, error) {
		found := searchRepos(repos, in.Query, in.Language)
		return nil, listReposOutput{Count: len(found), Repos: found}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_repo",
		Description: "Get one of Allen Plummer's public GitHub repos with its README, in Markdown.",
		Annotations: readOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in getRepoInput) (*mcp.CallToolResult, any, error) {
		r, ok := findRepo(repos, in.Name)
		if !ok {
			return nil, nil, fmt.Errorf("no repo named %q; use list_repos to see the names", in.Name)
		}
		return textResult(r.markdown()), nil, nil
	})

	return s
}

func static(contentType string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=600")
		w.Write(body)
	}
}

func newHandler(baseURL string) (http.Handler, error) {
	repos, err := loadRepos(reposJSON)
	if err != nil {
		return nil, err
	}
	summaries := searchRepos(repos, "", "")
	page := struct {
		BaseURL string
		Repos   []RepoSummary
	}{baseURL, summaries}

	var index, llms bytes.Buffer
	indexTmpl, err := htmltemplate.New("index").Parse(indexHTML)
	if err != nil {
		return nil, err
	}
	if err := indexTmpl.Execute(&index, page); err != nil {
		return nil, err
	}
	llmsTmpl, err := template.New("llms").Parse(llmsTxt)
	if err != nil {
		return nil, err
	}
	if err := llmsTmpl.Execute(&llms, page); err != nil {
		return nil, err
	}
	list, err := json.MarshalIndent(summaries, "", "  ")
	if err != nil {
		return nil, err
	}

	const markdown = "text/markdown; charset=utf-8"
	server := newMCPServer(repos)
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			// All data here is public and read-only. The check would reject
			// requests from a reverse proxy running on the same host.
			DisableLocalhostProtection: true,
			MaxRequestBodyBytes:        64 << 10,
		}))
	mux.Handle("GET /{$}", static("text/html; charset=utf-8", index.Bytes()))
	mux.Handle("GET /llms.txt", static("text/plain; charset=utf-8", llms.Bytes()))
	mux.Handle("GET /resume.md", static(markdown, []byte(resumeMD)))
	mux.Handle("GET /repos.json", static("application/json", list))
	mux.HandleFunc("GET /repos/{name}", func(w http.ResponseWriter, r *http.Request) {
		repo, ok := findRepo(repos, r.PathValue("name"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		static(markdown, []byte(repo.markdown()))(w, r)
	})
	return mux, nil
}
