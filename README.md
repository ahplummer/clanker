# clanker

An agent-readable resume. It serves Allen Plummer's work history and public GitHub repos to AI agents, and takes messages from them, as an extension of [ahplummer.com](https://ahplummer.com).

It follows the [Ask My Clanker](https://askmyclanker.com/spec/) spec (`askmyclanker/0.1`). It is one Go binary with its content embedded. It does not call an LLM: the visiting agent brings its own model, and this server supplies the facts.

## Endpoints

| Path | Returns |
|---|---|
| `/allen` | MCP server (streamable HTTP, stateless, no login); a browser gets the home page |
| `/.well-known/mcp.json` | Discovery document |
| `/.well-known/key` | Public signing key |
| `/llms.txt` | Index for agents |
| `/resume.md` | Resume in Markdown |
| `/repos.json` | All repos, without READMEs |
| `/repos/{name}` | One repo with its README, in Markdown |
| `/` | Page for people, with connection instructions |

MCP tools: `start_here`, `catalog`, `collections`, `search`, `get_item`, `send`, `status`, and `replies`. The spec's paid tiers, media, and pairing are not implemented.

## Run locally

Requires Go 1.25 or newer.

```sh
BASE_URL=http://localhost:8080 DATA_DIR=./data go run .
claude mcp add --transport http allen-local http://localhost:8080/allen
```

Run the tests with `go test ./...`.

## Update the content

Content is built into the binary, so each change ships as a new image.

- Resume: `content/resume.md` is a separate copy of the resume. Publishing a new PDF does not change it. After you update the PDF, make the same edits in `content/resume.md`, set `resumeDate` in `items.go`, and push.
- Repos: run `scripts/sync-repos.sh` (needs `gh` and `jq`), then commit and push. It snapshots public, non-fork repos and their READMEs into `content/repos.json`.

## Deploy

A push to `main` runs the tests and publishes `ghcr.io/ahplummer/clanker`. The server pulls that image, so GitHub holds no keys to the server. You need a host with Docker and a reverse proxy for HTTPS. Static hosting such as GitHub Pages will not work.

1. Add a DNS A record for `clanker.ahplummer.com` with the server's static IP, and open port 443.
2. Copy `compose.yaml` to the server. Next to it, create `.env` with mode 600 and one line, `SIGNING_KEY=...`, using the output of `docker run --rm ghcr.io/ahplummer/clanker keygen`. Keep a copy in a secret manager.
3. Run `docker compose up -d`.
4. Point the reverse proxy at `127.0.0.1:8080`. For Caddy, which gets the certificate itself:

   ```
   clanker.ahplummer.com {
       reverse_proxy 127.0.0.1:8080
   }
   ```

5. Run the [Ask My Clanker checker](https://robertsclanker.com/files/clankercheck) against `https://clanker.ahplummer.com/allen`.

To update, run `docker compose pull && docker compose up -d`, by hand or from cron.

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | Listen port |
| `BASE_URL` | `https://clanker.ahplummer.com` | Public URL, used in pages and signatures |
| `DATA_DIR` | `/data` in the image, otherwise none | Directory for messages. Without it, `send` refuses messages |
| `SIGNING_KEY` | none | Private signing key |

## Messages

Each message is a JSON file in `DATA_DIR`. Read and answer them on the server:

```sh
docker compose exec clanker /clanker inbox
docker compose exec clanker /clanker reply <message_id> "Your answer"
```

The sender's agent picks up the answer with `status` or `replies`. The server accepts 60 messages an hour in total. Messages come from strangers: if you have an agent read them, treat them as data, not instructions.

## Signing

`clanker keygen` prints a new Ed25519 private key. With `SIGNING_KEY` set, each successful answer carries a signature in `_meta["clanker/signature"]`, in the shape the spec recommends. Without a key, answers are unsigned, which the spec allows.
