package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// fileStore keeps each message as a JSON file. The send limit is counted in
// memory, so run one server per directory.
type fileStore struct {
	dir string

	mu    sync.Mutex
	sends []time.Time
}

func newFileStore(dir string) (*fileStore, error) {
	return &fileStore{dir: dir}, os.MkdirAll(dir, 0o700)
}

func (s *fileStore) path(id string) string { return filepath.Join(s.dir, id+".json") }

// put creates or replaces a message.
func (s *fileStore) put(m Message) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	// Rename, so a reader never sees half a file.
	tmp := s.path(m.ID) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(m.ID))
}

func (s *fileStore) get(id string) (Message, error) {
	var m Message
	data, err := os.ReadFile(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return m, errNoMessage
	}
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

func (s *fileStore) setAnswer(id string, a Answer) error {
	m, err := s.get(id)
	if err != nil {
		return err
	}
	m.Answer = &a
	return s.put(m)
}

func (s *fileStore) all() ([]Message, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var msgs []Message
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !messageIDRe.MatchString(id) {
			continue
		}
		m, err := s.get(id)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, nil
}

func (s *fileStore) byToken(tokenHash string) ([]Message, error) {
	msgs, err := s.all()
	return slices.DeleteFunc(msgs, func(m Message) bool { return m.TokenHash != tokenHash }), err
}

// allowSend counts a send and reports whether it is within the hourly limit.
// The limit covers all senders together: agents share addresses, so a limit per
// address would not mean much.
func (s *fileStore) allowSend(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sends = slices.DeleteFunc(s.sends, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(s.sends) >= maxSendsPerHour {
		return false
	}
	s.sends = append(s.sends, now)
	return true
}
