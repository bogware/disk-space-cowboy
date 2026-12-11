package plan

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/trash"
)

// Entry is one journal record.
type Entry struct {
	Time     time.Time     `json:"time"`
	PlanID   string        `json:"plan_id"`
	ActionID int           `json:"action_id"`
	Kind     Kind          `json:"kind"`
	Path     string        `json:"path,omitempty"`
	Command  []string      `json:"command,omitempty"`
	Size     int64         `json:"size"`
	OK       bool          `json:"ok"`
	Error    string        `json:"error,omitempty"`
	Trash    *trash.Record `json:"trash,omitempty"`
	// Restored marks an undo entry for (PlanID, ActionID).
	Restored bool `json:"restored,omitempty"`
}

// Journal is an append-only JSON-lines log of executed actions.
type Journal struct {
	Path string
	mu   sync.Mutex
}

// NewJournal returns the journal under stateDir.
func NewJournal(stateDir string) *Journal {
	return &Journal{Path: filepath.Join(stateDir, "journal.jsonl")}
}

// Append writes an entry.
func (j *Journal) Append(e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(j.Path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(j.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return err
}

// Entries reads the whole journal in order.
func (j *Journal) Entries() ([]Entry, error) {
	f, err := os.Open(j.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// Restorable returns trashed entries that have not been restored, newest
// first, optionally limited to one plan.
func (j *Journal) Restorable(planID string) ([]Entry, error) {
	all, err := j.Entries()
	if err != nil {
		return nil, err
	}
	type key struct {
		plan string
		id   int
	}
	restored := map[key]bool{}
	for _, e := range all {
		if e.Restored {
			restored[key{e.PlanID, e.ActionID}] = true
		}
	}
	var out []Entry
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		if e.Restored || !e.OK || e.Kind != KindTrash || e.Trash == nil {
			continue
		}
		if planID != "" && e.PlanID != planID {
			continue
		}
		if restored[key{e.PlanID, e.ActionID}] {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// LastRestorablePlan returns the id of the most recent plan with restorable items.
func (j *Journal) LastRestorablePlan() (string, error) {
	r, err := j.Restorable("")
	if err != nil || len(r) == 0 {
		return "", err
	}
	return r[0].PlanID, nil
}
