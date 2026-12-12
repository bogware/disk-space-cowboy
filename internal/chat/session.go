package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
)

// Session is a saved conversation. It stays on this machine.
type Session struct {
	ID       string    `json:"id"`
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
	Title    string    `json:"title"`
	Provider string    `json:"provider"`
	Model    string    `json:"model"`
	// Privacy is the least strict level the messages were sent under.
	Privacy  string        `json:"privacy,omitempty"`
	Messages []llm.Message `json:"messages"`
	// Handles persists strict-privacy path handles so they stay valid on resume.
	Handles []string  `json:"handles,omitempty"`
	Usage   llm.Usage `json:"usage"`
}

// Store saves sessions as JSON files.
type Store struct{ Dir string }

// NewStore returns the session store under stateDir.
func NewStore(stateDir string) *Store { return &Store{Dir: filepath.Join(stateDir, "sessions")} }

// NewSession starts a session.
func NewSession() *Session {
	now := time.Now()
	return &Session{ID: now.Format("20060102-150405"), Created: now, Updated: now}
}

// Save writes s.
func (st *Store) Save(s *Session) error {
	s.Updated = time.Now()
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(st.Dir, s.ID+".json"), data, 0o600)
}

// Load reads a session by id or "last".
func (st *Store) Load(id string) (*Session, error) {
	if id == "" || id == "last" {
		all, err := st.List()
		if err != nil {
			return nil, err
		}
		if len(all) == 0 {
			return nil, errors.New("no saved sessions")
		}
		id = all[0].ID
	}
	if strings.ContainsAny(id, `/\.`) {
		return nil, fmt.Errorf("invalid session id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(st.Dir, id+".json"))
	if err != nil {
		return nil, fmt.Errorf("session %s: %w", id, err)
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// List returns sessions (without messages), most recently updated first.
func (st *Store) List() ([]*Session, error) {
	entries, err := os.ReadDir(st.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Session
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(st.Dir, e.Name()))
		if err != nil {
			continue
		}
		var s Session
		if json.Unmarshal(data, &s) == nil {
			s.Messages = nil
			s.Handles = nil
			out = append(out, &s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
	return out, nil
}

// Delete removes a session.
func (st *Store) Delete(id string) error {
	if strings.ContainsAny(id, `/\.`) {
		return fmt.Errorf("invalid session id %q", id)
	}
	return os.Remove(filepath.Join(st.Dir, id+".json"))
}
