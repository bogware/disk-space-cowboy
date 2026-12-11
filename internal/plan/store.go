package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bogware/disk-space-cowboy/internal/config"
)

// Store persists plans as JSON files.
type Store struct{ Dir string }

// NewStore returns a store under stateDir/plans.
func NewStore(stateDir string) *Store { return &Store{Dir: filepath.Join(stateDir, "plans")} }

// Save writes p.
func (s *Store) Save(p *Plan) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(s.Dir, p.ID+".json"), data, 0o600)
}

// Load reads a plan by id or unique id prefix ("last" for the newest).
func (s *Store) Load(id string) (*Plan, error) {
	if id == "last" || id == "latest" {
		all, err := s.List()
		if err != nil {
			return nil, err
		}
		if len(all) == 0 {
			return nil, errors.New("no plans yet")
		}
		return all[0], nil
	}
	if strings.ContainsAny(id, `/\.`) {
		return nil, fmt.Errorf("invalid plan id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		all, lerr := s.List()
		if lerr != nil {
			return nil, lerr
		}
		var match *Plan
		for _, p := range all {
			if strings.HasPrefix(p.ID, id) || strings.HasSuffix(p.ID, id) {
				if match != nil {
					return nil, fmt.Errorf("plan id %q is ambiguous", id)
				}
				match = p
			}
		}
		if match == nil {
			return nil, fmt.Errorf("no plan %q", id)
		}
		return match, nil
	}
	if err != nil {
		return nil, err
	}
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("plan %s: %w", id, err)
	}
	return &p, nil
}

// List returns all plans, newest first.
func (s *Store) List() ([]*Plan, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Plan
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Dir, e.Name()))
		if err != nil {
			continue
		}
		var p Plan
		if json.Unmarshal(data, &p) == nil {
			out = append(out, &p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Delete removes a stored plan.
func (s *Store) Delete(id string) error {
	p, err := s.Load(id)
	if err != nil {
		return err
	}
	return os.Remove(filepath.Join(s.Dir, p.ID+".json"))
}
