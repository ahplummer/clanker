package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	htmltemplate "html/template"
	"net/http"
	"strings"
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

func static(contentType string, body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=600")
		w.Write(body)
	}
}

func staticJSON(v any) (http.HandlerFunc, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	return static("application/json", data), err
}

// newHandler builds the site. signer and inbox may be nil.
func newHandler(baseURL string, signer *Signer, inbox *Inbox) (http.Handler, error) {
	repos, err := loadRepos(reposJSON)
	if err != nil {
		return nil, err
	}
	summaries := make([]RepoSummary, len(repos))
	for i, r := range repos {
		summaries[i] = r.RepoSummary
	}
	endpoint := owner.Endpoint()
	server := baseURL + endpoint
	page := struct {
		Owner                 Owner
		BaseURL, Server, Spec string
		Signed, Messages      bool
		Repos                 []RepoSummary
	}{owner, baseURL, server, spec, signer != nil, inbox != nil, summaries}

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

	mux := http.NewServeMux()
	mcpServer := newMCPServer(&service{server: server, items: buildItems(resumeMD, repos), signer: signer, inbox: inbox})
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mcpServer },
		&mcp.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			// The server is public and has no logins. The check would reject
			// requests from a reverse proxy running on the same host.
			DisableLocalhostProtection: true,
			MaxRequestBodyBytes:        64 << 10,
		})
	home := static("text/html; charset=utf-8", index.Bytes())
	mux.Handle(endpoint, mcpHandler)
	mux.HandleFunc("GET "+endpoint, func(w http.ResponseWriter, r *http.Request) {
		// MCP clients may probe for an event stream and expect a 405.
		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			mcpHandler.ServeHTTP(w, r)
			return
		}
		home(w, r)
	})
	mux.Handle("GET /{$}", home)

	entry := map[string]string{
		"name": owner.ID, "title": owner.Name, "url": server, "transport": "http", "authentication": "none",
	}
	if signer != nil {
		entry["publicKey"] = server + "/.well-known/key"
		key, err := staticJSON(signer.keyDocument(server))
		if err != nil {
			return nil, err
		}
		mux.Handle("GET /.well-known/key", key)
		mux.Handle("GET "+endpoint+"/.well-known/key", key)
	}
	discovery := map[string]any{
		"version":     "1.0.0",
		"name":        owner.ShortName + "'s Clanker",
		"description": owner.Name + "'s personal MCP server: resume, open source repos, and a way to leave a message.",
		"servers":     []any{entry},
	}
	if owner.HasNostr() {
		discovery["nostr"] = owner.Nostr
	}
	registry, err := staticJSON(discovery)
	if err != nil {
		return nil, err
	}
	mux.Handle("GET /.well-known/mcp.json", registry)

	list, err := staticJSON(summaries)
	if err != nil {
		return nil, err
	}
	const markdown = "text/markdown; charset=utf-8"
	mux.Handle("GET /llms.txt", static("text/plain; charset=utf-8", llms.Bytes()))
	mux.Handle("GET /resume.md", static(markdown, []byte(resumeMD)))
	mux.Handle("GET /repos.json", list)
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
