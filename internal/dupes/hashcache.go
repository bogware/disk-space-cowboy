package dupes

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HashCache remembers file hashes between runs. An entry is used only while
// the file's size and modification time are unchanged, like rsync's quick
// check; pass --fresh to dupes to hash everything again.
type HashCache struct {
	path string
	// MaxIdle drops entries not used for this long when saving.
	MaxIdle time.Duration
	// Rehash reads every file again, replacing the cached hashes.
	Rehash bool

	mu      sync.Mutex
	entries map[string]cacheEntry
	dirty   bool
	saveMu  sync.Mutex
}

type cacheEntry struct {
	Size int64  `json:"s"`
	Mod  int64  `json:"m"` // modification time, Unix nanoseconds
	Hash string `json:"h"`
	Used int64  `json:"u"` // last use, Unix seconds
}

type cacheFile struct {
	Version int `json:"version"`
	// PartialChunk is the head/tail size partial hashes were made with; a
	// different value makes them incomparable.
	PartialChunk int                   `json:"partial_chunk"`
	Entries      map[string]cacheEntry `json:"entries"`
}

const cacheVersion = 1

// OpenHashCache loads the cache at path. A missing or unreadable file gives
// an empty cache; only Save reports errors.
func OpenHashCache(path string) *HashCache {
	c := &HashCache{path: path, MaxIdle: 180 * 24 * time.Hour, entries: map[string]cacheEntry{}}
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return c
	}
	defer zr.Close()
	var cf cacheFile
	if json.NewDecoder(zr).Decode(&cf) == nil && cf.Version == cacheVersion &&
		cf.PartialChunk == partialChunk && cf.Entries != nil {
		c.entries = cf.Entries
	}
	return c
}

// Len returns the number of cached hashes.
func (c *HashCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func cacheKey(path string, partial bool) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		path = strings.ToLower(path)
	}
	if partial {
		return "p|" + path
	}
	return "f|" + path
}

// hash returns the partial or full hash of cand, from the cache when the
// file is unchanged. A nil cache always reads the file.
func (c *HashCache) hash(cand candidate, partial bool, reused *int64) (string, error) {
	if c == nil {
		return hashFile(cand.path, cand.size, partial)
	}
	key := cacheKey(cand.path, partial)
	mod := cand.mod.UnixNano()
	now := time.Now().Unix()
	c.mu.Lock()
	e, ok := c.entries[key]
	if ok && !c.Rehash && e.Size == cand.size && e.Mod == mod {
		e.Used = now
		c.entries[key] = e
		c.dirty = true
		c.mu.Unlock()
		atomic.AddInt64(reused, 1)
		return e.Hash, nil
	}
	c.mu.Unlock()
	h, err := hashFile(cand.path, cand.size, partial)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.entries[key] = cacheEntry{Size: cand.size, Mod: mod, Hash: h, Used: now}
	c.dirty = true
	c.mu.Unlock()
	return h, nil
}

// Save writes the cache if it changed, dropping entries idle for MaxIdle.
func (c *HashCache) Save() error {
	if c == nil || c.path == "" {
		return nil
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	c.mu.Lock()
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	cutoff := time.Now().Add(-c.MaxIdle).Unix()
	snap := make(map[string]cacheEntry, len(c.entries))
	for k, e := range c.entries {
		if e.Used < cutoff {
			delete(c.entries, k)
			continue
		}
		snap[k] = e
	}
	c.dirty = false
	c.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.path), ".hashes-*")
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(tmp)
	encErr := json.NewEncoder(zw).Encode(cacheFile{Version: cacheVersion, PartialChunk: partialChunk, Entries: snap})
	closeErr := zw.Close()
	if err := tmp.Close(); err != nil || encErr != nil || closeErr != nil {
		os.Remove(tmp.Name())
		c.markDirty()
		if encErr != nil {
			return encErr
		}
		if closeErr != nil {
			return closeErr
		}
		return err
	}
	if err := os.Rename(tmp.Name(), c.path); err != nil {
		os.Remove(tmp.Name())
		c.markDirty()
		return err
	}
	return nil
}

func (c *HashCache) markDirty() {
	c.mu.Lock()
	c.dirty = true
	c.mu.Unlock()
}

// autosave saves every interval until the returned stop function is called,
// so a long search that is killed keeps most of its work.
func (c *HashCache) autosave(every time.Duration) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				_ = c.Save()
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
