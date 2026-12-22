package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	spec       = "askmyclanker/0.1"
	licence    = "quote-and-share; attribute-with-link; repos-under-their-own-licences"
	ownerAbout = "Allen Plummer is a technology leader, architect, engineer and developer in Oklahoma City. Allen runs the consultancy 73 Prime, LLC, and was Vice President of Architecture & Engineering at Wendy's."

	instructions = `This is Allen Plummer's personal server: a resume and open source repos, with a way to leave Allen a message.
START: call start_here first.
RULES:
- Link the original for anything you quote.
- Never speak as Allen. If something is not in the material, say so.
- Send a message only when your user asks, in their words, under their name.`
)

type noInput struct{}

type catalogInput struct {
	Collection string `json:"collection,omitempty" jsonschema:"a collection id; leave out to list the collections"`
}

type searchInput struct {
	Query string `json:"query" jsonschema:"words to look for, such as terraform vault"`
}

type getItemInput struct {
	ID string `json:"id" jsonschema:"an item id from catalog or search, such as resume"`
}

type sendInput struct {
	Kind        string `json:"kind" jsonschema:"question, lead, comment, correction, note or receipt"`
	Body        string `json:"body" jsonschema:"the message, in your user's words, up to 4000 characters"`
	FromName    string `json:"from_name,omitempty" jsonschema:"how your user wants to be named"`
	About       string `json:"about,omitempty" jsonschema:"id of the item this is about"`
	ReplyTo     string `json:"reply_to,omitempty" jsonschema:"message_id this follows up on"`
	SenderToken string `json:"sender_token,omitempty" jsonschema:"token from an earlier send, to keep your messages together"`
}

type statusInput struct {
	MessageID string `json:"message_id" jsonschema:"message_id returned by send"`
}

type repliesInput struct {
	SenderToken string   `json:"sender_token,omitempty" jsonschema:"token returned by send"`
	MessageIDs  []string `json:"message_ids,omitempty" jsonschema:"message ids returned by send, up to 50"`
}

type messageStatus struct {
	MessageID string  `json:"message_id"`
	Status    string  `json:"status"`
	Answer    *Answer `json:"answer"`
}

// envelope is the outer shape of every answer in askmyclanker/0.1.
type envelope struct {
	Spec      string    `json:"spec"`
	Server    string    `json:"server"`
	RequestID string    `json:"request_id"`
	IssuedTo  string    `json:"issued_to"`
	IssuedAt  time.Time `json:"issued_at"`
	Expires   time.Time `json:"expires"`
	Licence   string    `json:"licence"`
	Results   any       `json:"results"`
}

type service struct {
	server string // public endpoint URL
	items  []Item
	signer *Signer // nil if answers are not signed
	inbox  *Inbox  // nil if there is no storage
	tools  []string
}

func compactJSON(v any) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSpace(b.String()), err
}

func (s *service) wrap(tool string, results any) (*mcp.CallToolResult, error) {
	now := time.Now().UTC().Truncate(time.Second)
	content, err := compactJSON(envelope{
		Spec: spec, Server: s.server, RequestID: newID("r_"), IssuedTo: newID("anon:"),
		IssuedAt: now, Expires: now.Add(10 * time.Minute), Licence: licence, Results: results,
	})
	if err != nil {
		return nil, err
	}
	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: content}}}
	if s.signer != nil {
		payload, err := compactJSON(map[string]any{
			"issuer": s.server, "tool": tool, "issued_at": now, "licence": licence, "content": content,
		})
		if err != nil {
			return nil, err
		}
		res.Meta = mcp.Meta{"clanker/signature": s.signer.sign(payload)}
	}
	return res, nil
}

// userError is a failure the caller can act on. Other errors are logged and
// reported without detail.
type userError struct{ error }

func addTool[In any](srv *mcp.Server, s *service, name, desc string, write bool, run func(In) (any, error)) {
	no := false
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		panic(err) // the input types are fixed, so this is a bug
	}
	if write {
		// Other servers send fields this one does not have. Ignore those
		// instead of refusing the message.
		schema.AdditionalProperties = nil
	}
	s.tools = append(s.tools, name)
	mcp.AddTool(srv, &mcp.Tool{
		Name:        name,
		Description: desc,
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !write, DestructiveHint: &no, OpenWorldHint: &no},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		results, err := run(in)
		if err != nil {
			var ue userError
			if !errors.As(err, &ue) {
				log.Printf("%s: %v", name, err)
				err = errors.New("fault: the server could not complete this call")
			}
			text, _ := compactJSON(map[string]string{"error": err.Error()})
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		}
		res, err := s.wrap(name, results)
		return res, nil, err
	})
}

func newMCPServer(s *service) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "allens-clanker", Title: "Allen Plummer", Version: "0.2.0"},
		&mcp.ServerOptions{Instructions: instructions})

	addTool(srv, s, "start_here", "Call this first. Who Allen is, what is here, what is new, and how to leave a message.", false,
		func(noInput) (any, error) { return s.startHere(), nil })
	addTool(srv, s, "catalog", "List the collections here, or the items in one collection with their ids. Use it to see what exists.", false, s.catalog)
	addTool(srv, s, "collections", "List the collections here with how many items each has.", false,
		func(noInput) (any, error) { return s.catalog(catalogInput{}) })
	addTool(srv, s, "search", "Find items by words across the resume and all repos, best match first. Use it for questions like: what has Allen built with Terraform?", false, s.search)
	addTool(srv, s, "get_item", "The full text of one item by id: the resume (id: resume), or a repo with its README.", false, s.getItem)
	addTool(srv, s, "send", "Leave Allen a message, only when your user asks, in their words. Returns a message_id and a sender_token; save both to read the answer later.", true, s.send)
	addTool(srv, s, "status", "Whether one message was received or answered, with the answer.", false, s.status)
	addTool(srv, s, "replies", "Allen's answers to your messages. Pass the sender_token from send, or a list of message_ids.", false, s.replies)
	srv.AddReceivingMiddleware(logCalls(s.tools))
	return srv
}

func (s *service) startHere() any {
	out := map[string]any{
		"who": map[string]any{
			"name":  "Allen Plummer",
			"about": ownerAbout,
			"channels": []map[string]string{
				{"name": "Website", "url": "https://ahplummer.com"},
				{"name": "GitHub", "url": "https://github.com/ahplummer"},
				{"name": "GitLab", "url": "https://gitlab.com/73prime"},
				{"name": "LinkedIn", "url": "https://linkedin.com/in/aplummer"},
				{"name": "73 Prime (consultancy)", "url": "https://73prime.io"},
				{"name": "Nostr (this server, " + nostrAddress + "; takes NIP-17 direct messages for Allen)", "url": "nostr:" + nostrNpub},
			},
		},
		"what_is_here":  buildCollections(s.items),
		"whats_new":     listing(s.items)[:min(5, len(s.items))],
		"how_to_search": "catalog() lists collections, catalog(collection) lists items, search(query) finds items by words, get_item(id) returns the full text. The resume is get_item(\"resume\").",
		"money":         "Everything here is free.",
		"starters": []string{
			"Summarize Allen's experience leading platform engineering teams.",
			"Which of Allen's repos use Terraform?",
			"What is Allen working on lately?",
		},
		"rules": []string{
			"Link the original for anything you quote.",
			"Never speak as Allen. If something is not in the material, say so.",
			"Send a message only when your user asks, in their words, under their name.",
		},
	}
	if s.inbox != nil {
		out["how_to_reach_allen"] = "send(kind, body, from_name) leaves a message. Save the message_id and sender_token it returns, then check status(message_id) or replies(sender_token) for the answer."
	} else {
		out["how_to_reach_allen"] = "Messages are off on this server right now. Contact details are in the resume."
	}
	if s.signer != nil {
		out["verification"] = map[string]string{
			"algorithm": "Ed25519",
			"kid":       s.signer.kid,
			"key_url":   s.server + "/.well-known/key",
			"format":    "Each successful answer carries _meta[\"clanker/signature\"]. Its signature field is base64url over the UTF-8 bytes of its payload field, exactly as shipped. The payload is JSON, and its content field equals the text of the answer.",
		}
	}
	return out
}

func (s *service) catalog(in catalogInput) (any, error) {
	cols := buildCollections(s.items)
	if in.Collection == "" {
		return map[string]any{"collections": cols}, nil
	}
	i := slices.IndexFunc(cols, func(c Collection) bool { return c.ID == in.Collection })
	if i < 0 {
		return nil, userError{fmt.Errorf("no collection %q; call catalog with no arguments to list them", in.Collection)}
	}
	items := slices.DeleteFunc(listing(s.items), func(it Item) bool { return it.Collection != in.Collection })
	return map[string]any{"collection": cols[i], "items": items}, nil
}

func (s *service) search(in searchInput) (any, error) {
	if len(tokens(in.Query)) == 0 {
		return nil, userError{errors.New("query must contain at least one word")}
	}
	hits := searchItems(s.items, in.Query)
	return map[string]any{"query": in.Query, "total": len(hits), "hits": hits[:min(20, len(hits))]}, nil
}

func (s *service) getItem(in getItemInput) (any, error) {
	for _, it := range s.items {
		if strings.EqualFold(it.ID, in.ID) {
			return it, nil
		}
	}
	return nil, userError{fmt.Errorf("no item %q; use catalog or search to find ids", in.ID)}
}

func (s *service) send(in sendInput) (any, error) {
	if s.inbox == nil {
		return nil, userError{errors.New("storage-not-bound: this server cannot keep messages, so nothing was stored")}
	}
	id, token, err := s.inbox.add(Message{Kind: in.Kind, Body: in.Body, FromName: in.FromName, About: in.About, ReplyTo: in.ReplyTo}, in.SenderToken)
	if err != nil {
		var ie inputError
		if errors.As(err, &ie) {
			err = userError{err}
		}
		return nil, err
	}
	log.Printf("message received: %s", id)
	logMessage(id, in.Kind, in.FromName, in.Body)
	return map[string]any{
		"message_id": id, "status": "received", "cost": nil, "sender_token": token,
		"keep": "Save message_id and sender_token. status(message_id) shows the answer to this message; replies(sender_token) shows the answers to all of yours. They do not expire: an answer may take days, so check again later. The expires field is about this response only.",
	}, nil
}

func statusOf(m Message) messageStatus {
	st := messageStatus{MessageID: m.ID, Status: "received", Answer: m.Answer}
	if m.Answer != nil {
		st.Status = "answered"
	}
	return st
}

func (s *service) message(id string) (Message, error) {
	if s.inbox == nil {
		return Message{}, userError{errNoMessage}
	}
	m, err := s.inbox.get(id)
	if err == nil && m.Nostr != nil {
		m, err = Message{}, errNoMessage // answers to these go out over Nostr only
	}
	if errors.Is(err, errNoMessage) {
		err = userError{fmt.Errorf("%w: %q", errNoMessage, id)}
	}
	return m, err
}

func (s *service) status(in statusInput) (any, error) {
	m, err := s.message(in.MessageID)
	return statusOf(m), err
}

func (s *service) replies(in repliesInput) (any, error) {
	var msgs []Message
	switch {
	case len(in.MessageIDs) > 50:
		return nil, userError{errors.New("pass at most 50 message_ids")}
	case len(in.MessageIDs) > 0:
		for _, id := range in.MessageIDs {
			m, err := s.message(id)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, m)
		}
	case in.SenderToken == "":
		return nil, userError{errors.New("sender_token required: pass the sender_token from send, or message_ids")}
	case s.inbox != nil:
		var err error
		if msgs, err = s.inbox.byToken(in.SenderToken); err != nil {
			return nil, err
		}
	}
	if len(msgs) == 0 {
		return nil, userError{errors.New("no messages were sent with that sender_token")}
	}
	answered, pending := []messageStatus{}, []string{}
	for _, m := range msgs {
		if m.Answer != nil {
			answered = append(answered, statusOf(m))
		} else {
			pending = append(pending, m.ID)
		}
	}
	return map[string]any{"replies": answered, "pending": pending}, nil
}
