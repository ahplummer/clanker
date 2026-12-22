# Design: Nostr messages for clanker

Status: phase 1 is built, 2026-12-22. Phase 2 is not started.

## Goal

Anyone on Nostr can send `clanker@ahplummer.com` an encrypted direct message. It arrives in `clanker inbox` with the messages from MCP, and `clanker reply` sends the answer back as an encrypted direct message.

A later phase lets Allen read and answer all clanker messages from [White Noise](https://www.whitenoise.chat).

Not included: group chats, files, reactions, the older NIP-04 direct messages, and automatic answers. Clanker still does not call an LLM.

## Summary

| Question | Choice |
|---|---|
| Protocol for the public | NIP-17 direct messages (NIP-44 encryption, NIP-59 gift wrap) |
| Where the code lives | This repo, as a new subcommand: `clanker nostr` |
| How it runs | Its own systemd unit, `clanker-nostr` |
| Storage | The same `DATA_DIR` as the web server |
| Library | `fiatjaf.com/nostr`, pinned to one commit |
| Message text in logs and Influx | No, a placeholder |
| White Noise | Phase 2, a private chat for Allen only, with its own key |

## Phase 1: direct messages

```
sender -> relay -> clanker nostr -> DATA_DIR <- clanker inbox / clanker reply
sender <- relay <- clanker nostr <-----+
```

### Being reachable

NIP-17 senders look up a kind 10050 event that lists the relays where someone accepts messages. Clanker needs one, listing one to three relays. Proposed:

| Relay | Reason | Checked 2026-12-22 |
|---|---|---|
| `wss://auth.nostr1.com` | Says it supports NIP-17, requires login (NIP-42), and is free | Whether it accepts clanker's key is not tested |
| `wss://nos.lol` | Reachable by senders whose app cannot log in to a relay | Serves other people's gift wraps to anyone |

On `nos.lol`, anyone can see that clanker received something and roughly how large it was. They cannot see the sender or the text. Dropping it hides that, but some senders could no longer reach clanker.

### Receiving

For each gift wrap (kind 1059) addressed to clanker:

1. Skip it if its id is in the seen file, or its content is over 64 KB.
2. Check the outer signature and decrypt it. The result must be a kind 13 seal with a valid signature and no tags.
3. Decrypt the seal. The result must be a kind 14 message whose `pubkey` equals the seal's. Otherwise a sender could pose as someone else.
4. Require clanker to be the only recipient, and ignore messages written by clanker's own key.
5. Apply the limits below, store the message, then record the wrap id as seen.

White Noise invitations also arrive as gift wraps. Step 3 ignores them.

**Catching up.** Senders backdate gift wraps by up to two days, on purpose. On every connect, clanker asks for the last seven days and relies on the seen file to skip repeats. That covers an outage of up to five days, if the relay still has the events. Seen ids older than the window are removed.

**No duplicates.** The message id is derived from a hash of the inner event id, which clanker computes itself. If the process stops between storing a message and marking it seen, the next attempt finds the same id and does not overwrite it. The seen file also stops a message Allen deleted from coming back.

### Storage

`Message` gets one optional field:

```json
"nostr": { "pubkey": "<sender, hex>", "event_id": "<inner event id>" }
```

- `kind` is `dm`. `from_name` is the sender's `npub`, which the seal signature proves. Profile names are not looked up, because anyone can claim any name.
- The random sender token is discarded. The MCP tools `status` and `replies` treat Nostr messages as not found, so an answer goes only to the person who wrote.
- `DATA_DIR` stays private to the `clanker` user.

### Replying

`clanker reply <id> <text>` does not change: it saves the answer. The Nostr process checks `DATA_DIR` every 10 seconds for Nostr messages with an unsent answer, then:

1. Looks up the sender's kind 10050 list on `purplepag.es`, `relay.primal.net` and clanker's own relays, and uses at most three `wss://` relays from it.
2. Wraps the answer, as a reply to the original message, and publishes it.
3. Records the result in a separate file, `<id>.sent`. The process never writes to the message file after creating it, so it cannot overwrite an answer that `clanker reply` is saving.

If no relay accepts the answer, it retries with growing delays for 24 hours. If the sender has no relay list, NIP-17 says not to send, so it keeps checking for the same 24 hours and then gives up. `clanker inbox` shows `sent`, `waiting`, or `not delivered` with the reason.

The inner event uses the time the answer was saved, so a repeated send has the same id and the sender's app can hide the duplicate. Answering again with different text sends a new message. The optional copy to clanker's own inbox is not sent, because `DATA_DIR` already has the answer.

Answers are signed by clanker's key, not by Allen's personal key.

### Limits and spam

New keys and gift wraps cost nothing to make, so a limit per sender does not stop a determined spammer.

| Limit | Value |
|---|---|
| Length | 4,000 characters, as for MCP |
| Per sender | 5 an hour |
| All Nostr senders | 30 an hour, separate from the 60 an hour for MCP |

Messages over a limit are dropped and counted in the log. The sender is not told. During a flood, real Nostr messages can be dropped too, but MCP messages are not affected.

### Alerts, logs and dashboard

- **Telegram:** the existing alert is reused. It gives the kind and id only.
- **Log:** a `message` event with `kind: "dm"`, `count` and `id`. A fixed placeholder takes the place of the text and sender, so the message still shows up in Grafana. MCP messages are still logged with both.
- **New hourly event:** `nostr`, with the number of connected relays, and messages dropped (over a limit) and ignored (not valid) in the last hour.
- **Changes needed:** `clanker-export` reads only the `clanker` unit today, so it must also read `clanker-nostr`. The dashboard needs a panel for connected relays. The alert for stopped data watches the web server's `inbox` event, so the Nostr process needs a second alert.

### Service and key

The unit is like `clanker.service`, with these differences:

- `ExecStart=/usr/local/bin/clanker nostr`, and it listens on no port.
- `EnvironmentFile=/etc/clanker-nostr.env`, owned by root with mode 600. It holds `NOSTR_KEY`, and the Telegram settings.
- It may connect to the internet, but not to private, link-local or loopback addresses, except the local DNS resolver. This matters because senders choose the relays that answers go to, and could otherwise point clanker at internal addresses.

The web server keeps its current network rule.

**Known limit:** both services run as the `clanker` user so they can share `DATA_DIR`. If someone took over the web server process, they could probably read the Nostr key from the other process too. Separate users would prevent that, at the cost of shared-group file permissions. This matters more than for `SIGNING_KEY`, because a leaked Nostr key exposes every past message still held by relays, and replacing it means a new identity.

### Library

| Option | Finding |
|---|---|
| `github.com/nbd-wtf/go-nostr` | Archived. Its README points to the next one |
| `fiatjaf.com/nostr` | Same author, MIT, updated 2026-12-21. No tagged releases |
| Our own code | Most control, but means maintaining encryption code |

Use `fiatjaf.com/nostr`, pinned to one commit and updated on purpose. In a test build it needs no C compiler, grows the binary from 12.2 MB to 13.9 MB, and raises the modules compiled in from 9 to 31.

Use its event, encryption, gift wrap and relay code, but not its ready-made message functions:

- After a dropped connection, its relay pool asks only for events dated from that moment. Backdated gift wraps would be missed, so clanker needs its own reconnect loop.
- `PublishMessage` does not send the answer unless a copy to yourself succeeds first.
- `GiftUnwrap` does not check event kinds, and replaces a false author with the real one instead of refusing the message.

### Tests

- Two generated keys and a relay running inside the test: send, store, reply, decrypt the reply.
- Refused: a false author, a bad signature, a wrong kind, a group message, and an oversized message.
- A repeated wrap, a restart between storing and marking seen, a backdated wrap after a reconnect, and a deleted message all behave as described.
- Answers never go to `ws://` or private addresses.
- MCP `status` does not reveal a Nostr message, and the log has no text or sender.

### Rollout

1. Build it, and test on the Mac with a throwaway key against real relays.
2. Install the unit and key on the server, and update monitoring.
3. Publish clanker's kind 10050 list. Until then, NIP-17 apps should not offer to message it.
4. Send a message from Allen's personal account and answer it.
5. Change "Direct messages are not read" in the Nostr profile, `llms.txt`, the home page and `start_here`.

To undo it, publish an empty relay list and stop the unit. The web server is not affected.

## Phase 2: White Noise

White Noise uses [Marmot](https://github.com/marmot-protocol/marmot), which runs MLS group encryption over Nostr relays. It is a different protocol from NIP-17, so phase 1 does not make clanker reachable from White Noise. Both use Nostr keys.

### What it would do

A private two-person chat between Allen and a clanker bot:

- Each new message, from MCP or Nostr, is posted to the chat with its sender and text. This is more useful than the Telegram alert, which leaves both out because Telegram bots are not end-to-end encrypted.
- Allen answers by replying to that post in White Noise. The bot saves it as `clanker reply` would, and it goes back by the route it came.
- The bot obeys only Allen's `npub`, in that one chat. It accepts replies to its own posts and nothing else, and it runs no commands.

### How

No maintained Go library for Marmot turned up. The project's Rust tools are current: `wn`, a command-line app with JSON output, and `wnd`, its background service. Clanker would run `wn` to post and to read replies. `wn` can send with a token that makes a repeated send safe.

- **Separate key.** `wn` publishes its own relay lists for the account it uses, which could replace the list from phase 1. A separate bot key avoids that, and keeps clanker's public key out of a second program.
- **State.** The encryption state must be kept on disk and cannot be rebuilt from the key alone. Losing it means starting a new chat. Messages stay safe in `DATA_DIR`.
- **Install.** The latest `wn` release (0.24.0) has no ready-made program to download, so it must be built from source with Rust.

### Check first

Before building this, run `wn` on the Mac with a test key and confirm that a chat with White Noise on Allen's phone works in both directions. Then measure its memory use, to decide between the Lightsail server and the home machine.

### Available now

[Marmot Agents](https://github.com/marmot-protocol/marmot-agents) connects Claude Code on a Mac to White Noise. Allen could ask it to read the inbox and save a reply over SSH, with no change to clanker. The drawbacks: the Mac must be awake, the model provider sees the messages, and text from strangers reaches an agent that has shell access. The current versions are release candidates and are not signed. It is fine for a trial, but not recommended as the regular way to read messages from strangers.

## Decisions

Made by Allen on 2026-12-22:

1. Phase 1 comes before White Noise.
2. Relays: `auth.nostr1.com` and `nos.lol`.
3. Both services share the `clanker` user.
4. Nostr message text stays out of the logs, with a placeholder to show that a message exists.

## Sources

[NIP-17](https://github.com/nostr-protocol/nips/blob/master/17.md), [NIP-42](https://github.com/nostr-protocol/nips/blob/master/42.md), [NIP-44](https://github.com/nostr-protocol/nips/blob/master/44.md), [NIP-59](https://github.com/nostr-protocol/nips/blob/master/59.md), [go-nostr](https://github.com/nbd-wtf/go-nostr), [MDK and `wn`](https://github.com/marmot-protocol/mdk), [Marmot](https://github.com/marmot-protocol/marmot). Library and relay behavior was checked on 2026-12-22.
