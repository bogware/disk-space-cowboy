package scan

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	if !ok || time.Since(r.ScannedAt) > c.TTL {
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

// Clear removes every cached scan. Called after a plan changes the disk.
func (c *Cache) Clear() error {
	if c == nil || c.Dir == "" {
		return nil
	}
	return os.RemoveAll(filepath.Join(c.Dir, "scans"))
}

// RunCached returns a fresh cached result when available, otherwise scans and
// caches. fromCache reports which happened.
func RunCached(ctx context.Context, c *Cache, opts Options, fresh bool) (res *Result, fromCache bool, err error) {
	if !fresh {
		if r, ok := c.Get(opts); ok {
			return r, true, nil
		}
	}
	r, err := Run(ctx, opts)
	if err != nil {
		return nil, false, err
	}
	_ = c.Put(opts, r) // cache failures are non-fatal
	if c != nil {
		_ = c.Snapshots.Save(opts, r)
	}
	return r, false, nil
}
