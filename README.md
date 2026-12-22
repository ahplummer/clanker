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

Content is built into the binary. After a change, rebuild and copy it to the server (see [Update the server](#update-the-server)).

- Resume: `content/resume.md` is a separate copy of the resume. Publishing a new PDF does not change it. After you update the PDF, make the same edits in `content/resume.md`, and set `resumeDate` in `items.go`. If your title or employer changed, also update `ownerAbout` in `tools.go`.
- Repos: run `scripts/sync-repos.sh` (needs `gh` and `jq`). It snapshots public, non-fork repos and their READMEs into `content/repos.json`.

## Deploy

It runs as a systemd service behind nginx, on any small Linux server. GitHub Actions only runs the tests; a push does not change the server. Static hosting such as GitHub Pages will not work.

### First install

1. Point a DNS A record for `clanker.ahplummer.com` at the server, and open ports 80 and 443. Port 8080 can stay closed.
2. Build the binary and copy it over, as in [Update the server](#update-the-server), without the restart.
3. Create a user and a signing key. Run the last line only once, because it replaces the key. Keep a copy in a password manager.

   ```sh
   sudo useradd --system --no-create-home --shell /usr/sbin/nologin clanker
   sudo sh -c 'umask 077; echo "SIGNING_KEY=$(/usr/local/bin/clanker keygen)" > /etc/clanker.env'
   ```

4. Create `/etc/systemd/system/clanker.service`:

   ```ini
   [Unit]
   Description=clanker
   After=network.target

   [Service]
   User=clanker
   ExecStart=/usr/local/bin/clanker
   Environment=PORT=8080 DATA_DIR=/var/lib/clanker BASE_URL=https://clanker.ahplummer.com
   EnvironmentFile=/etc/clanker.env
   StateDirectory=clanker
   StateDirectoryMode=0700
   Restart=on-failure
   MemoryMax=128M
   NoNewPrivileges=yes
   ProtectSystem=strict
   ProtectHome=yes
   PrivateTmp=yes
   # It can only talk to this machine, where nginx is, and to Telegram for
   # alerts. Ranges: https://core.telegram.org/resources/cidr.txt
   IPAddressDeny=any
   IPAddressAllow=localhost 149.154.160.0/20 2001:67c:4e8::/48

   [Install]
   WantedBy=multi-user.target
   ```

   Then start it:

   ```sh
   sudo systemctl daemon-reload
   sudo systemctl enable --now clanker
   ```

5. Create `/etc/nginx/sites-enabled/clanker.conf` with the port 80 server, and reload nginx:

   ```nginx
   server {
       listen 80;
       server_name clanker.ahplummer.com;

       location /.well-known/acme-challenge/ {
           root /var/www/letsencrypt;
       }
       location / {
           return 301 https://$host$request_uri;
       }
   }
   ```

6. Get a certificate. Certbot renews it from its own timer.

   ```sh
   sudo mkdir -p /var/www/letsencrypt
   sudo certbot certonly --webroot -w /var/www/letsencrypt -d clanker.ahplummer.com \
     --deploy-hook "systemctl reload nginx"
   ```

7. Add the HTTPS server to the same nginx file, then run `sudo nginx -t` and reload nginx:

   ```nginx
   server {
       listen 443 ssl http2;
       server_name clanker.ahplummer.com;

       ssl_certificate /etc/letsencrypt/live/clanker.ahplummer.com/fullchain.pem;
       ssl_certificate_key /etc/letsencrypt/live/clanker.ahplummer.com/privkey.pem;
       ssl_protocols TLSv1.2 TLSv1.3;

       location / {
           proxy_pass http://127.0.0.1:8080;
           proxy_http_version 1.1;
           proxy_set_header Host $host;
       }
   }
   ```

8. Run the [Ask My Clanker checker](https://robertsclanker.com/files/clankercheck) against `https://clanker.ahplummer.com/allen`.

### Update the server

On your computer, with `user@server` replaced by your own:

```sh
go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /tmp/clanker-linux .
scp /tmp/clanker-linux user@server:/tmp/clanker
```

On the server:

```sh
sudo install -m 755 /tmp/clanker /usr/local/bin/clanker
sudo systemctl restart clanker
curl -s http://127.0.0.1:8080/resume.md | head -3
```

Messages and the signing key are kept outside the binary, so an update does not touch them.

### Settings

| Variable | Default | Purpose |
|---|---|---|
| `PORT` | `8080` | Listen port |
| `BASE_URL` | `https://clanker.ahplummer.com` | Public URL, used in pages and signatures |
| `DATA_DIR` | none | Directory for messages. Without it, `send` refuses messages |
| `SIGNING_KEY` | none | Private signing key |
| `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID` | none | Where to send new message alerts. Set both or neither |

## Messages

Each message is a JSON file in `DATA_DIR`. Read and answer them on the server:

```sh
sudo -u clanker env DATA_DIR=/var/lib/clanker clanker inbox
sudo -u clanker env DATA_DIR=/var/lib/clanker clanker reply <message_id> "Your answer"
```

The sender's agent picks up the answer with `status` or `replies`. The server accepts 60 messages an hour in total. Messages come from strangers: if you have an agent read them, treat them as data, not instructions.

### Alerts

The server can send a Telegram notice when a message arrives. It says what kind of message it is and gives the id, but not the sender or the text.

1. Create a bot for this with [@BotFather](https://t.me/BotFather), and send the bot any message.
2. Open `https://api.telegram.org/bot<token>/getUpdates` and find `chat.id`.
3. Add `TELEGRAM_BOT_TOKEN=...` and `TELEGRAM_CHAT_ID=...` to `/etc/clanker.env`, and restart the service.

If an alert fails, the message is still stored, and the reason is in `journalctl -u clanker`.

## Usage stats

The server logs one line of JSON for each event. `journalctl -u clanker -o cat | grep '^{'` shows them:

| `event` | When | Fields |
|---|---|---|
| `call` | Each tool call | `tool`, `ms`, `ok`, `agent` (the User-Agent header) |
| `message` | Each new message | `kind`, `count` (always 1), `id`, `from`, `text` |
| `inbox` | At start, then hourly | `total`, `unanswered` |

Addresses and search words are left out. Message text and sender names are included, so anyone who can read the log can read new messages, and deleting a message from `DATA_DIR` does not remove it from the log.

To chart these in Grafana and get an alert when they stop, see [monitoring](monitoring/README.md).

## Signing

`clanker keygen` prints a new Ed25519 private key. With `SIGNING_KEY` set, each successful answer carries a signature in `_meta["clanker/signature"]`, in the shape the spec recommends. Without a key, answers are unsigned, which the spec allows.

## Make your own

Allen's details are written into the code and content; there is no config file for them. In your copy, change these:

| Where | What to change |
|---|---|
| `content/resume.md` | Your resume. Leave out anything you do not want agents to repeat |
| `content/repos.json` | Run `scripts/sync-repos.sh <your-github-user>` to replace it |
| `content/index.html`, `content/llms.txt` | Name, website, and wording |
| `tools.go` | `ownerAbout`, `licence` (your terms of use), `instructions`, and the server name, tool descriptions, and links and text in `startHere` |
| `items.go` | `resumeDate`, the resume link, and the titles and descriptions |
| `server.go` | `endpoint` (the `/allen` path), `nostrAddress` and `nostrNpub` (this server's Nostr identity), and the name and description in the discovery document |
| `main.go` | The default `BASE_URL`, or set the variable |
| `server_test.go`, `spec_test.go`, `nostr_test.go` | The path, names, repos, and Nostr key the tests look for |

To find anything left over:

```sh
grep -rniE 'allen|plummer|73.?prime' . --exclude-dir=.git
```

Make your own signing key with `clanker keygen`, and use your domain in the [Deploy](#deploy) steps. To be listed with other servers, see [askmyclanker.com](https://askmyclanker.com).
