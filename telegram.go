package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	// Telegram counts text in UTF-16 units and allows 4096.
	maxTelegramText = 4000
	telegramPoll    = 50 * time.Second
)

// telegram talks to the owner in one chat through a bot. It sends alerts, and
// takes answers to messages that came over MCP.
type telegram struct {
	api    string
	token  string
	chatID string
	client *http.Client
	// waits are the pauses before an alert that failed is sent again.
	waits []time.Duration
}

// telegramFromEnv returns nil if alerts are not configured.
func telegramFromEnv() (*telegram, error) {
	t := &telegram{
		api:    "https://api.telegram.org",
		token:  os.Getenv("TELEGRAM_BOT_TOKEN"),
		chatID: os.Getenv("TELEGRAM_CHAT_ID"),
		client: &http.Client{Timeout: telegramPoll + 15*time.Second},
		waits:  []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute},
	}
	if t.token == "" && t.chatID == "" {
		return nil, nil
	}
	if t.token == "" || t.chatID == "" {
		return nil, errors.New("set both TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID, or neither")
	}
	return t, nil
}

// alertText is what the owner sees. Its last line is always the message id:
// that is how a reply is matched to the message.
func alertText(m Message) string {
	if m.Nostr != nil {
		// The sender chose encryption, and Telegram can read what a bot sends.
		return fmt.Sprintf("New Nostr message on clanker. Read it in your Nostr app, or with: clanker inbox\n%s", m.ID)
	}
	head := fmt.Sprintf("%s from %s\n", printable(m.Kind), senderOf(m))
	if m.About != "" {
		head += fmt.Sprintf("About: %s\n", oneLine(m.About))
	}
	if m.ReplyTo != "" {
		head += fmt.Sprintf("Reply to: %s\n", oneLine(m.ReplyTo))
	}
	foot := "\n\nReply to this message to answer.\n" + m.ID
	const cut = "... (cut: read the rest with clanker inbox)"
	body := printable(m.Body)
	if room := maxTelegramText - utf16Len(head+"\n"+foot); utf16Len(body) > room {
		room -= utf16Len(cut)
		for i, r := range body {
			if room -= utf16.RuneLen(r); room < 0 {
				body = body[:i] + cut
				break
			}
		}
	}
	return head + "\n" + body + foot
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// alert tells the owner about a new message.
func (t *telegram) alert(m Message) {
	for try := 0; ; try++ {
		err := t.send(alertText(m))
		if err == nil {
			return
		}
		log.Printf("telegram alert for %s: %q", m.ID, err.Error())
		if try >= len(t.waits) {
			return
		}
		time.Sleep(t.waits[try])
	}
}

func (t *telegram) send(text string) error {
	return t.call(context.Background(), "sendMessage", map[string]any{
		"chat_id": t.chatID, "text": text,
		"link_preview_options": map[string]bool{"is_disabled": true},
	}, nil)
}

// call uses the bot API. Its errors never include the token.
func (t *telegram) call(ctx context.Context, method string, params map[string]any, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.api+"/bot"+t.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad telegram address or token")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		// A url.Error prints the URL, which contains the bot token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("telegram answered %s", resp.Status)
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(&struct {
		Result any `json:"result"`
	}{result})
}

type telegramMessage struct {
	Date int64  `json:"date"`
	Text string `json:"text"`
	From struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	ReplyTo *telegramMessage `json:"reply_to_message"`
}

type telegramUpdate struct {
	ID      int64            `json:"update_id"`
	Message *telegramMessage `json:"message"`
}

// takeReplies saves the owner's replies as answers, until ctx ends.
func (t *telegram) takeReplies(ctx context.Context, inbox *Inbox) {
	if strings.HasPrefix(t.chatID, "-") {
		log.Print("telegram: replies are off, because TELEGRAM_CHAT_ID is a group")
		return
	}
	var offset int64
	wait := 5 * time.Second
	for ctx.Err() == nil {
		var updates []telegramUpdate
		// Asking for an offset tells Telegram that everything before it is done.
		err := t.call(ctx, "getUpdates", map[string]any{
			"offset": offset, "timeout": int(telegramPoll.Seconds()), "allowed_updates": []string{"message"},
		}, &updates)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("telegram replies: %q, trying again in %s", err.Error(), wait)
			}
			sleep(ctx, wait)
			wait = min(wait*2, 5*time.Minute)
			continue
		}
		wait = 5 * time.Second
		for _, u := range updates {
			offset = u.ID + 1
			if u.Message == nil {
				continue
			}
			if text := t.takeReply(inbox, *u.Message, time.Now()); text != "" {
				if err := t.send(text); err != nil {
					log.Printf("telegram: %q", err.Error())
				}
			}
		}
	}
}

// takeReply handles one message to the bot and returns what to say back.
func (t *telegram) takeReply(inbox *Inbox, msg telegramMessage, now time.Time) string {
	// Anyone can write to a bot. In a private chat the chat id is the user's id.
	owner := msg.Chat.Type == "private" && strconv.FormatInt(msg.Chat.ID, 10) == t.chatID && msg.From.ID == msg.Chat.ID
	if !owner {
		return ""
	}
	sent := time.Unix(msg.Date, 0)
	const help = "To answer a message, use Telegram's reply on the alert for it."
	if msg.ReplyTo == nil {
		// Telegram keeps messages for a day, so do not react to old ones.
		if now.Sub(sent) > 10*time.Minute {
			return ""
		}
		return help
	}
	// Only trust the id in a message that this bot wrote.
	bot, _, _ := strings.Cut(t.token, ":")
	lines := strings.Split(strings.TrimSpace(msg.ReplyTo.Text), "\n")
	id := lines[len(lines)-1]
	if strconv.FormatInt(msg.ReplyTo.From.ID, 10) != bot || !messageIDRe.MatchString(id) {
		return "That is not an alert for a message, so nothing was saved. " + help
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return "Only text can be sent as an answer, so nothing was saved."
	}
	m, err := inbox.get(id)
	if err == nil && m.Nostr != nil {
		return "That one came over Nostr, so nothing was saved. Answer it in your Nostr app, or with: clanker reply"
	}
	var saved bool
	if err == nil {
		m, saved, err = inbox.answerAt(id, text, sent)
	}
	switch {
	case errors.Is(err, errNoMessage):
		return "That message is no longer in the inbox, so nothing was saved."
	case err != nil:
		log.Printf("telegram answer to %s: %v", id, err)
		return "The answer could not be saved. Please send it again."
	case !saved && m.Answer.Text == text:
		return "" // seen before, such as just before a restart
	case !saved:
		return "There is a newer answer to that message, so this one was not used."
	}
	log.Printf("telegram: the owner answered %s", id)
	return fmt.Sprintf("%s. The agent of %s gets it when it next checks.", savedText(m), senderOf(m))
}
