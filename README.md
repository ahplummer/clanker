# clanker

An agent-readable resume. It serves Allen Plummer's work history and public GitHub repos to AI agents, as an extension of [ahplummer.com](https://ahplummer.com).

It is one Go binary with its content embedded. It has no database, no secrets, and no LLM: the visiting agent brings its own model, and this server supplies the facts.

## Endpoints

| Path | Returns |
|---|---|
| `/mcp` | MCP server (streamable HTTP, stateless, read-only, no login) |
| `/llms.txt` | Index for agents |
| `/resume.md` | Resume in Markdown |
| `/repos.json` | All repos, without READMEs |
| `/repos/{name}` | One repo with its README, in Markdown |
| `/` | Page for humans, with connection instructions |

MCP tools: `get_resume`, `list_repos` (optional `query` and `language`), and `get_repo`.

## Run locally

Requires Go 1.25 or newer.

```sh
BASE_URL=http://localhost:8080 go run .
claude mcp add --transport http clanker-local http://localhost:8080/mcp
```

Run the tests with `go test ./...`.

## Update the content

- Resume: edit `content/resume.md`.
- Repos: run `scripts/sync-repos.sh` (needs `gh` and `jq`). It snapshots public, non-fork repos and their READMEs into `content/repos.json`.

Content is embedded at build time, so rebuild and redeploy after a change.

## Deploy

The Dockerfile builds a static image that runs anywhere containers do.

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | Listen port |
| `BASE_URL` | `https://clanker.ahplummer.com` | Public URL shown in `/` and `/llms.txt` |
