package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fiatjaf.com/nostr"
)

// seenFile remembers which gift wraps were handled, one per line, so that they
// are not handled again after a restart, even if the message was deleted.
type seenFile struct {
	path string

	mu  sync.Mutex
	ids map[nostr.ID]int64 // when each was created, in Unix seconds
}

// openSeen reads the file in dir and forgets wraps created before oldest.
func openSeen(dir string, oldest time.Time) (*seenFile, error) {
	s := &seenFile{path: filepath.Join(dir, "nostr-seen"), ids: map[nostr.ID]int64{}}
	f, err := os.Open(s.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		defer f.Close()
		for lines := bufio.NewScanner(f); lines.Scan(); {
			var hexID string
			var at int64
			// The last line may be cut short if the process was killed.
			if n, _ := fmt.Sscanf(lines.Text(), "%64s %d", &hexID, &at); n == 2 {
				if id, err := nostr.IDFromHex(hexID); err == nil {
					s.ids[id] = at
				}
			}
		}
	}
	return s, s.prune(oldest)
}

func (s *seenFile) has(id nostr.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.ids[id]
	return ok
}

func (s *seenFile) add(id nostr.ID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids[id] = at.Unix()
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s %d\n", id.Hex(), at.Unix())
	return errors.Join(err, f.Close())
}

// prune forgets wraps created before oldest, and rewrites the file.
func (s *seenFile) prune(oldest time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var data []byte
	for id, at := range s.ids {
		if at < oldest.Unix() {
			delete(s.ids, id)
			continue
		}
		data = fmt.Appendf(data, "%s %d\n", id.Hex(), at)
	}
	return writeFile(s.path, data)
}
