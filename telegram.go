package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"
)

// telegram sends alerts to one chat through a bot.
type telegram struct {
	api    string
	token  string
	chatID string
	client *http.Client
}

// telegramFromEnv returns nil if alerts are not configured.
func telegramFromEnv() (*telegram, error) {
	t := &telegram{
		api:    "https://api.telegram.org",
		token:  os.Getenv("TELEGRAM_BOT_TOKEN"),
		chatID: os.Getenv("TELEGRAM_CHAT_ID"),
		client: &http.Client{Timeout: 10 * time.Second},
	}
	if t.token == "" && t.chatID == "" {
		return nil, nil
	}
	if t.token == "" || t.chatID == "" {
		return nil, errors.New("set both TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID, or neither")
	}
	return t, nil
}

// alert says that a message arrived. It leaves out the sender's name and the
// text, which come from strangers and should stay on the server.
func (t *telegram) alert(m Message) {
	text := fmt.Sprintf("New %s on clanker. Read it with: clanker inbox\n%s", m.Kind, m.ID)
	if err := t.send(text); err != nil {
		log.Printf("telegram alert for %s: %v", m.ID, err)
	}
}

func (t *telegram) send(text string) error {
	body, err := json.Marshal(map[string]string{"chat_id": t.chatID, "text": text})
	if err != nil {
		return err
	}
	resp, err := t.client.Post(t.api+"/bot"+t.token+"/sendMessage", "application/json", bytes.NewReader(body))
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
	return nil
}
