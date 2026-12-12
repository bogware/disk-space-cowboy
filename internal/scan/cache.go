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
	f, err := os.Open(c.path(opts))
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
	if time.Since(r.ScannedAt) > c.TTL {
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
