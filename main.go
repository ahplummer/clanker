// Command clanker serves a person's resume and public repos to AI agents,
// and takes messages from them. It follows the askmyclanker/0.1 spec.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
)

const usage = `usage:
  clanker                    run the server
  clanker keygen             print a new private signing key
  clanker inbox              list messages
  clanker reply <id> <text>  answer a message
  clanker nostr              receive and answer Nostr direct messages`

func main() {
	log.SetFlags(0)
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 0:
		return serve()
	case args[0] == "keygen" && len(args) == 1:
		fmt.Println(generateSeed())
		return nil
	case args[0] == "inbox" && len(args) == 1:
		return printInbox()
	case args[0] == "nostr" && len(args) == 1:
		return runNostr()
	case args[0] == "reply" && len(args) == 3:
		inbox, err := requireInbox()
		if err != nil {
			return err
		}
		return inbox.reply(args[1], args[2])
	}
	return errors.New(usage)
}

// inboxFromEnv returns nil if DATA_DIR is not set.
func inboxFromEnv() (*Inbox, error) {
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		return nil, nil
	}
	return openInbox(dir)
}

func requireInbox() (*Inbox, error) {
	inbox, err := inboxFromEnv()
	if err == nil && inbox == nil {
		err = errors.New("DATA_DIR is not set")
	}
	return inbox, err
}

// signerFromEnv returns nil if SIGNING_KEY is not set.
func signerFromEnv() (*Signer, error) {
	seed := strings.TrimSpace(os.Getenv("SIGNING_KEY"))
	if seed == "" {
		return nil, nil
	}
	return newSigner(seed)
}

// printable drops control characters, so a message cannot drive the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || unicode.IsPrint(r) {
			return r
		}
		return -1
	}, s)
}

func printInbox() error {
	inbox, err := requireInbox()
	if err != nil {
		return err
	}
	msgs, err := inbox.all()
	if err != nil {
		return err
	}
	for _, m := range msgs {
		fmt.Printf("%s  %s  %s from %s\n", m.ID, m.ReceivedAt.Format(time.RFC3339), m.Kind, cmp.Or(printable(m.FromName), "unnamed"))
		if m.About != "" {
			fmt.Printf("  about: %s\n", printable(m.About))
		}
		if m.ReplyTo != "" {
			fmt.Printf("  reply to: %s\n", printable(m.ReplyTo))
		}
		fmt.Printf("  %s\n", strings.ReplaceAll(printable(m.Body), "\n", "\n  "))
		if m.Answer != nil {
			fmt.Printf("  answered: %s\n", strings.ReplaceAll(m.Answer.Text, "\n", "\n  "))
			if m.Nostr != nil {
				fmt.Printf("  delivery: %s\n", printable(inbox.deliveryStatus(m)))
			}
		}
		fmt.Println()
	}
	return nil
}

func serve() error {
	if err := checkContent(); err != nil {
		return err
	}
	baseURL := strings.TrimRight(cmp.Or(os.Getenv("BASE_URL"), owner.BaseURL), "/")
	signer, err := signerFromEnv()
	if err != nil {
		return err
	}
	if signer == nil {
		log.Print("SIGNING_KEY is not set: answers will not be signed")
	}
	inbox, err := inboxFromEnv()
	if err != nil {
		return err
	}
	if inbox == nil {
		log.Print("DATA_DIR is not set: messages are off")
	}
	alerts, err := telegramFromEnv()
	if err != nil {
		return err
	}
	if alerts != nil && inbox != nil {
		inbox.onMessage = alerts.alert
		log.Print("telegram alerts are on")
		// Telegram allows one reader per bot, so "clanker nostr" does not do this.
		go alerts.takeReplies(context.Background(), inbox)
	}
	handler, err := newHandler(baseURL, signer, inbox)
	if err != nil {
		return err
	}
	if inbox != nil {
		go logInboxHourly(inbox)
	}
	port := cmp.Or(os.Getenv("PORT"), "8080")
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Printf("listening on :%s, advertising %s%s", port, baseURL, owner.Endpoint())
	return srv.ListenAndServe()
}
