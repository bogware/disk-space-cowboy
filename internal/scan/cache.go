package scan

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Cache stores scan results on disk so repeat queries are instant.
type Cache struct {
	Dir string
	TTL time.Duration
	// Snapshots, if set, records every scan that actually runs.
	Snapshots *Snapshots
}

func (c *Cache) key(opts Options) string {
	h := sha256.New()
	root, _ := filepath.Abs(opts.Root)
	fmt.Fprintf(h, "v1|%s|%v|%s|%d|%d|%d|%d", filepath.Clean(root), opts.OneFileSystem,
		strings.Join(opts.Exclude, "\x00"), opts.TopFiles, opts.TopStale, opts.StaleAfter, opts.StaleMinSize)
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func (c *Cache) path(opts Options) string {
	return filepath.Join(c.Dir, "scans", c.key(opts)+".json.gz")
}

// Get returns a cached result if present and fresh.
func (c *Cache) Get(opts Options) (*Result, bool) {
	if c == nil || c.Dir == "" {
		return nil, false
	}
	r, ok := readResult(c.path(opts))
	// From when the scan finished: a long scan is as fresh as its end.
	if !ok || time.Since(r.Finished()) > c.TTL {
		return nil, false
	}
	return r, true
}

// Covering returns the smallest saved scan, at most maxAge old, whose tree
// contains path. Scans are kept until a plan changes the disk, so this can
// return one older than the cache TTL.
func (c *Cache) Covering(path string, maxAge time.Duration) (*Result, bool) {
	if c == nil || c.Dir == "" {
		return nil, false
	}
	ents, err := os.ReadDir(filepath.Join(c.Dir, "scans"))
	if err != nil {
		return nil, false
	}
	type file struct {
		path string
		size int64
	}
	var files []file
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || !strings.HasSuffix(e.Name(), ".json.gz") || time.Since(info.ModTime()) > maxAge {
			continue
		}
		files = append(files, file{filepath.Join(c.Dir, "scans", e.Name()), info.Size()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].size < files[j].size })
	for _, f := range files {
		root, ok := peekRoot(f.path)
		if !ok || !(&Result{Root: root}).Contains(path) {
			continue
		}
		r, ok := readResult(f.path)
		if ok && time.Since(r.ScannedAt) <= maxAge && r.Tree != nil {
			return r, true
		}
	}
	return nil, false
}

// peekRoot reads only the root of a saved scan, which is the first field.
func peekRoot(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return "", false
	}
	defer zr.Close()
	dec := json.NewDecoder(zr)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", false
	}
	if t, err := dec.Token(); err != nil || t != "root" {
		return "", false
	}
	t, err := dec.Token()
	root, ok := t.(string)
	return root, err == nil && ok
}

func readResult(path string) (*Result, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, false
	}
	defer zr.Close()
	var r Result
	if err := json.NewDecoder(zr).Decode(&r); err != nil {
		return nil, false
	}
	return &r, true
}

// Put stores a result.
func (c *Cache) Put(opts Options, r *Result) error {
	if c == nil || c.Dir == "" {
		return nil
	}
	p := c.path(opts)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".scan-*")
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(tmp)
	encErr := json.NewEncoder(zw).Encode(r)
	closeErr := zw.Close()
	if err := tmp.Close(); err != nil || encErr != nil || closeErr != nil {
		os.Remove(tmp.Name())
		if encErr != nil {
			return encErr
		}
		return closeErr
	}
	return os.Rename(tmp.Name(), p)
}

// Clear removes every cached scan and the progress of stopped scans.
// Called after a plan changes the disk. Records of complete scans are
// kept: Changed notes what changed, so refreshes read those paths again.
func (c *Cache) Clear() error {
	if c == nil || c.Dir == "" {
		return nil
	}
	dir := filepath.Join(c.Dir, "scans")
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var first error
	for _, e := range ents {
		if e.Name() == recordsDir {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// How chooses what a scan may reuse.
type How struct {
	// Fresh reads everything: no cached result, no saved progress.
	Fresh bool
	// Refresh takes cold, unchanged folders from the record of the last
	// complete scan instead of reading them (see Options.Previous).
	Refresh bool
}

// RunCached returns a fresh cached result when available, otherwise scans and
// caches. fromCache reports which happened.
func RunCached(ctx context.Context, c *Cache, opts Options, fresh bool) (res *Result, fromCache bool, err error) {
	return RunWith(ctx, c, opts, How{Fresh: fresh})
}

// RunWith scans opts.Root, or returns a fresh cached result. Unless
// how.Fresh, a scan that was stopped continues where it left off. Its
// progress is saved as it runs, and a complete scan leaves a record for
// later refreshes. A partial result (a limit was reached) is not cached.
func RunWith(ctx context.Context, c *Cache, opts Options, how How) (res *Result, fromCache bool, err error) {
	if !how.Fresh && !how.Refresh {
		if r, ok := c.Get(opts); ok {
			return r, true, nil
		}
	}
	if c != nil && c.Dir != "" {
		// A newer scan is under way: if it stops early, running the command
		// again must continue it, not return the older result.
		_ = os.Remove(c.path(opts))
		if how.Fresh {
			_ = os.Remove(c.progressPath(opts))
		} else if st := c.loadProgress(opts); st != nil {
			opts.Resume = st
		}
		if how.Refresh && opts.Resume == nil {
			opts.Previous, opts.Dirty = c.Record(opts)
		}
		opts.Save = func(st *State) error {
			if st.Complete() {
				_ = os.Remove(c.progressPath(opts))
				return c.saveState(c.recordPath(opts), st, true)
			}
			return c.saveState(c.progressPath(opts), st, false)
		}
	}
	r, err := Run(ctx, opts)
	if err != nil || r.Partial {
		return r, false, err
	}
	_ = c.Put(opts, r) // cache failures are non-fatal
	if c != nil {
		_ = c.Snapshots.Save(opts, r)
	}
	return r, false, nil
}

const (
	progressDir = "progress"
	recordsDir  = "records"
	changesFile = "changes.jsonl"
	// A stopped scan older than this starts over; a record older than
	// recordMaxAge is not refreshed from, and is deleted.
	progressMaxAge = 7 * 24 * time.Hour
	recordMaxAge   = 30 * 24 * time.Hour
)

func (c *Cache) progressPath(opts Options) string {
	return filepath.Join(c.Dir, "scans", progressDir, c.key(opts)+".state.gz")
}

func (c *Cache) recordPath(opts Options) string {
	return filepath.Join(c.Dir, "scans", recordsDir, c.key(opts)+".state.gz")
}

// Progress returns the saved progress of a stopped scan with these
// options, if any is recent enough to continue.
func (c *Cache) Progress(opts Options) *State {
	if c == nil || c.Dir == "" {
		return nil
	}
	return c.loadProgress(opts)
}

func (c *Cache) loadProgress(opts Options) *State {
	st := loadState(c.progressPath(opts))
	if st == nil || time.Since(st.SavedAt) > progressMaxAge || !samePath(st.Root, absClean(opts.Root)) {
		return nil
	}
	return st
}

// Record returns the record of the last complete scan with these options
// and the paths dscowboy changed since it began, or nil when there is no
// usable record (none, too old, or changes that can't be pinned to paths).
func (c *Cache) Record(opts Options) (*State, []string) {
	if c == nil || c.Dir == "" {
		return nil, nil
	}
	st := loadState(c.recordPath(opts))
	if st == nil || !st.Complete() || time.Since(st.SavedAt) > recordMaxAge || !samePath(st.Root, absClean(opts.Root)) {
		return nil, nil
	}
	dirty, ok := c.changedSince(st.StartedAt)
	if !ok {
		return nil, nil
	}
	return st, dirty
}

func absClean(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return filepath.Clean(a)
	}
	return filepath.Clean(p)
}

func loadState(path string) *State {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := ReadState(f)
	if err != nil {
		return nil
	}
	return st
}

func (c *Cache) saveState(path string, st *State, prune bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	werr := st.Write(tmp)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return errors.Join(werr, cerr)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if prune {
		c.pruneRecords()
	}
	return nil
}

// Records returns the complete records of recent scans, newest first,
// leaving out any whose root lies inside another's: together they cover
// every folder dscowboy has seen in the last 30 days, without overlap.
func (c *Cache) Records() []*State {
	if c == nil || c.Dir == "" {
		return nil
	}
	dir := filepath.Join(c.Dir, "scans", recordsDir)
	ents, _ := os.ReadDir(dir)
	var all []*State
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".state.gz") {
			continue
		}
		if info, err := e.Info(); err != nil || time.Since(info.ModTime()) > recordMaxAge {
			continue
		}
		if st := loadState(filepath.Join(dir, e.Name())); st != nil && st.Complete() {
			all = append(all, st)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].SavedAt.After(all[j].SavedAt) })
	var out []*State
	for i, st := range all {
		inside := false
		for j, o := range all {
			if i != j && within(o.Root, st.Root) && (!samePath(o.Root, st.Root) || j < i) {
				inside = true
				break
			}
		}
		if !inside {
			out = append(out, st)
		}
	}
	return out
}

// pruneRecords deletes records too old to refresh from.
func (c *Cache) pruneRecords() {
	dir := filepath.Join(c.Dir, "scans", recordsDir)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".state.gz") && time.Since(info.ModTime()) > recordMaxAge {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

type change struct {
	Time time.Time `json:"t"`
	Path string    `json:"path,omitempty"`
	// All marks a change that can't be pinned to paths (e.g. a command).
	All bool `json:"all,omitempty"`
}

// Changed notes paths dscowboy changed (deleted, cleared, restored), so a
// refresh reads them again instead of trusting its record. An empty path
// stands for a change anywhere: refreshes then start over.
func (c *Cache) Changed(paths []string) error {
	if c == nil || c.Dir == "" || len(paths) == 0 {
		return nil
	}
	dir := filepath.Join(c.Dir, "scans", recordsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	now := time.Now()
	keep, _ := c.changes(now.Add(-recordMaxAge))
	for _, p := range paths {
		if p == "" {
			keep = append(keep, change{Time: now, All: true})
		} else {
			keep = append(keep, change{Time: now, Path: absClean(p)})
		}
	}
	var b strings.Builder
	for _, ch := range keep {
		line, _ := json.Marshal(ch)
		b.Write(line)
		b.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(dir, ".changes-*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(b.String())
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return errors.Join(werr, cerr)
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, changesFile))
}

func (c *Cache) changes(since time.Time) ([]change, error) {
	data, err := os.ReadFile(filepath.Join(c.Dir, "scans", recordsDir, changesFile))
	if err != nil {
		return nil, err
	}
	var out []change
	for _, line := range strings.Split(string(data), "\n") {
		var ch change
		if line == "" || json.Unmarshal([]byte(line), &ch) != nil || ch.Time.Before(since) {
			continue
		}
		out = append(out, ch)
	}
	return out, nil
}

// changedSince lists paths changed after t; ok is false when a change
// can't be pinned to paths.
func (c *Cache) changedSince(t time.Time) (paths []string, ok bool) {
	chs, _ := c.changes(t)
	for _, ch := range chs {
		if ch.All {
			return nil, false
		}
		paths = append(paths, ch.Path)
	}
	return paths, true
}
