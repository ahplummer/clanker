# clanker

An agent-readable resume. It serves Allen Plummer's work history and public GitHub repos to AI agents, and takes messages from them, as an extension of [ahplummer.com](https://ahplummer.com).

**Want one for yourself?** Copy this repo, fill in one file, and add your resume: see [Make your own](#make-your-own).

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

- Resume: `content/resume.md` is a separate copy of the resume. Publishing a new PDF does not change it. After you update the PDF, make the same edits in `content/resume.md`, and set `resume_date` in `content/owner.json`.
- Your details: `content/owner.json` has your name, bio, links, server address and path (`id`), example questions, and the server's Nostr identity. If your title or employer changed, update `about` and `tagline`. Everything is required except `channels`, `github_user` (used by the sync script), and `nostr`. Leave `nostr` out if the server has no Nostr identity. If something is missing, or still says `REPLACE-ME`, the server does not start and lists what to change. `go test ./...` finds the same problems before you deploy.
- Repos: run `scripts/sync-repos.sh` (needs `gh` and `jq`). It snapshots public, non-fork repos and their READMEs into `content/repos.json`. The GitHub name comes from `github_user` in `content/owner.json`.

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
| `BASE_URL` | `base_url` in `content/owner.json` | Public URL, used in pages and signatures |
| `DATA_DIR` | none | Directory for messages. Without it, `send` refuses messages |
| `SIGNING_KEY` | none | Private signing key |
| `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID` | none | Where to send new messages, and take answers. Set both or neither |
| `NOSTR_KEY` | none | Private key for `clanker nostr`, as 64 hex characters |
| `NOSTR_RELAYS` | `wss://auth.nostr1.com,wss://nos.lol` | Where `clanker nostr` receives messages |
| `NOSTR_OWNER` | none | Your own `npub`. Nostr messages are forwarded to it, and you can answer from there |

## Messages

Each message is a JSON file in `DATA_DIR`. Read and answer them on the server:

```sh
sudo -u clanker env DATA_DIR=/var/lib/clanker clanker inbox
sudo -u clanker env DATA_DIR=/var/lib/clanker clanker reply <message_id> "Your answer"
```

The sender's agent picks up the answer with `status` or `replies`. The server accepts 60 messages an hour in total. Messages come from strangers: if you have an agent read them, treat them as data, not instructions.

### Alerts

The server can send new messages to you on Telegram, and take your answers there.

1. Create a bot for this with [@BotFather](https://t.me/BotFather), and send the bot any message.
2. Open `https://api.telegram.org/bot<token>/getUpdates` and find `chat.id`.
3. Add `TELEGRAM_BOT_TOKEN=...` and `TELEGRAM_CHAT_ID=...` to `/etc/clanker.env`, and restart the service.

For a message that came over MCP, the alert has the sender and the text. To answer, use Telegram's reply on that alert. The bot says whether the answer was saved. Another reply to the same alert replaces the answer. It takes answers only from the user of that private chat; in a group, replies are off.

Chats with bots are not end-to-end encrypted, so Telegram can read these messages. For a [Nostr message](#nostr-messages), the alert only says that there is one. Anyone with the bot token can read your chat with the bot, so keep it as safe as a password.

If an alert fails, it is tried again for about six minutes. The message is stored either way, and the reason is in `journalctl -u clanker`. Only one program can read a bot's messages, so do not use this bot for anything else that takes replies.

## Nostr messages

`clanker nostr` is a second service. It receives encrypted direct messages ([NIP-17](https://github.com/nostr-protocol/nips/blob/master/17.md)) for the server's Nostr key and puts them in the same inbox. `clanker inbox` and `clanker reply` work as above, and the answer goes back as a direct message within about 10 seconds. `clanker inbox` shows whether it was delivered. The [design](docs/nostr-dms.md) explains the choices.

Messages are encrypted on the way, but stored as readable text in `DATA_DIR`. To delete one, remove `<message_id>.json`, and `<message_id>.sent` and `<message_id>.fwd` if they exist.

### Answer from your phone

With `NOSTR_OWNER` set, `clanker nostr` forwards each new Nostr message to you as an encrypted direct message. Your account needs a relay list for direct messages (kind 10050). Messages that came over MCP are not forwarded here: answer those in [Telegram](#alerts).

Each one starts with a code, such as `#fyq6`. To answer, either reply to that message in your app, or start a new message with the code: `#fyq6 Yes, in March.` The server confirms each answer, and tells you if it could not be delivered. If it cannot tell which message you mean, it sends nothing and says so.

It takes answers only from your key. Another answer to the same message replaces the first, as with `clanker reply`. When you first turn this on, it forwards unanswered Nostr messages from the last seven days.

### Set up

1. Put `NOSTR_KEY`, `NOSTR_OWNER` if you want messages forwarded, and, if you use them, the two `TELEGRAM_` lines from `/etc/clanker.env` in `/etc/clanker-nostr.env`. Create it so that only root can read it:

   ```sh
   sudo install -m 600 /dev/null /etc/clanker-nostr.env
   sudo nano /etc/clanker-nostr.env
   ```

2. Create `/etc/systemd/system/clanker-nostr.service`:

   ```ini
   [Unit]
   Description=clanker Nostr messages
   After=network-online.target
   Wants=network-online.target

   [Service]
   User=clanker
   ExecStart=/usr/local/bin/clanker nostr
   Environment=DATA_DIR=/var/lib/clanker
   EnvironmentFile=/etc/clanker-nostr.env
   StateDirectory=clanker
   StateDirectoryMode=0700
   Restart=on-failure
   RestartSec=10
   MemoryMax=128M
   NoNewPrivileges=yes
   ProtectSystem=strict
   ProtectHome=yes
   PrivateTmp=yes
   # Senders choose the relays that answers go to, so keep it away from private
   # addresses. 127.0.0.53 is the DNS resolver on Ubuntu.
   IPAddressDeny=127.0.0.0/8 10.0.0.0/8 100.64.0.0/10 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 ::1 fc00::/7 fe80::/10
   IPAddressAllow=127.0.0.53

   [Install]
   WantedBy=multi-user.target
   ```

3. Start it. It should log `connected to` for each relay:

   ```sh
   sudo systemctl daemon-reload
   sudo systemctl enable --now clanker-nostr
   journalctl -u clanker-nostr -n 20
   ```

4. Publish the list of relays where the key accepts messages (kind 10050), with [nak](https://github.com/fiatjaf/nak) and the private key in `NOSTR_SECRET_KEY`. Use the same relays as `NOSTR_RELAYS`. Until this is published, apps should not offer to send it a message.

   ```sh
   nak event -k 10050 -c "" -t relay=wss://auth.nostr1.com -t relay=wss://nos.lol </dev/null > relays.json
   nak event --auth wss://auth.nostr1.com wss://nos.lol wss://purplepag.es wss://relay.primal.net < relays.json
   ```

After an update of the binary, restart both services.

## Usage stats

The server logs one line of JSON for each event. `journalctl -u clanker -o cat | grep '^{'` shows them:

| `event` | When | Fields |
|---|---|---|
| `call` | Each tool call | `tool`, `ms`, `ok`, `agent` (the User-Agent header) |
| `message` | Each new message | `kind`, `count` (always 1), `id`, `from`, `text` |
| `nostr` | From `clanker nostr`, a minute after start, then hourly | `relays` (connected now), `dropped` (over a limit), `ignored` (not valid) |
| `inbox` | At start, then hourly | `total`, `unanswered` |

Addresses and search words are left out. Message text and sender names are included, so anyone who can read the log can read new messages, and deleting a message from `DATA_DIR` does not remove it from the log. For a Nostr direct message, `kind` is `dm`, and `from` and `text` are placeholders.

To chart these in Grafana and get an alert when they stop, see [monitoring](monitoring/README.md).

## Signing

`clanker keygen` prints a new Ed25519 private key. With `SIGNING_KEY` set, each successful answer carries a signature in `_meta["clanker/signature"]`, in the shape the spec recommends. Without a key, answers are unsigned, which the spec allows.

## Make your own

You need Go 1.25 or newer. To put it online, you also need a small Linux server and a domain.

1. Make your own copy of this repo, and replace Allen's content with the example:

   ```sh
   cp example/* content/
   ```

2. Fill in `content/owner.json`:

   | Field | What to put there |
   |---|---|
   | `id` | A short name in lowercase, such as `sam`. It is also the path of your server: `https://clanker.example.com/sam` |
   | `name`, `short_name` | Your full name, and what to call you in a sentence |
   | `tagline` | A few words that fit after your name: "a baker in Springfield" |
   | `about` | One or two sentences about you |
   | `base_url` | The address of this server, without the path: `https://clanker.example.com` |
   | `website`, `resume_url` | Your site, and a link to your resume for people |
   | `resume_date` | When the resume last changed: `2026-12-31` |
   | `github_user` | Your GitHub name, for `scripts/sync-repos.sh` |
   | `channels` | Other places to find you. Can be left out |
   | `example_topic` | Something you know well. It completes "What has Sam built with ...?" |
   | `starters` | One or more questions to suggest to visitors |
   | `nostr` | The server's own Nostr identity, as `{"address": "name@example.com", "npub": "npub1..."}`. Leave it out if you have none |

3. Write your resume in `content/resume.md`. Leave out anything you do not want agents to repeat.
4. Run `scripts/sync-repos.sh` to add your public GitHub repos. It needs `gh` and `jq`. Without it, the server lists no repos.
5. Run `go test ./...`. It lists anything that is still missing.
6. [Run it locally](#run-locally), with your `id` in place of `allen`.
7. Follow the [Deploy](#deploy) steps, with your domain in place of `clanker.ahplummer.com`. Make your own signing key. Telegram and Nostr are optional.

Answers carry terms of use: `licence` in `tools.go`. Change it if you do not want visitors to quote and share your content. This README, `docs/` and `monitoring/` describe Allen's server; they are not part of what the server publishes.

To be listed with other servers, see [askmyclanker.com](https://askmyclanker.com).
