// Package dupes finds duplicate files: candidates are grouped by size, then
// by a partial hash of the head and tail, then confirmed with a full SHA-256.
package dupes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/disk"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
)

// Options configures a duplicate search.
type Options struct {
	Roots   []string
	MinSize int64 // default 1 MiB
	Exclude []string
	Workers int
	// Progress, if set, receives live counters.
	Progress *Progress
	// Cache, if set, reuses hashes from earlier runs for files whose size and
	// modification time are unchanged, and records new ones.
	Cache *HashCache
	// SeekPenalty and VolumeKey default to the disk package; tests replace them.
	SeekPenalty func(path string) (spinning, known bool)
	VolumeKey   func(path string) string
}

// On a spinning disk, reading several files at once makes the heads jump
// between them; hashing is limited to this many files at a time per disk.
const (
	spinningPartialReaders = 2
	spinningFullReaders    = 1
)

// Progress exposes live counters.
type Progress struct {
	Files  atomic.Int64
	Hashed atomic.Int64
	Stage  atomic.Value // string
}

// File is one copy within a group.
type File struct {
	Path    string    `json:"path"`
	ModTime time.Time `json:"mod_time"`
}

// Group is a set of identical files.
type Group struct {
	Size   int64  `json:"size"`
	Hash   string `json:"sha256"`
	Files  []File `json:"files"`
	Wasted int64  `json:"wasted"`
}

// Result is the outcome of a search.
type Result struct {
	Groups  []Group `json:"groups"`
	Wasted  int64   `json:"wasted"`
	Scanned int64   `json:"files_scanned"`
	// Aliases counts extra names of one file (hard links) that were left out.
	Aliases  int64         `json:"hard_links_skipped,omitempty"`
	Errors   int64         `json:"errors"`
	Duration time.Duration `json:"duration_ns"`
	// Spinning lists roots on spinning disks, which were read one file at a
	// time.
	Spinning []string `json:"spinning_roots,omitempty"`
	// Reused counts hashes taken from earlier runs instead of reading files.
	Reused int64 `json:"hashes_reused,omitempty"`
}

type candidate struct {
	path string
	size int64
	mod  time.Time
	info fs.FileInfo
	vol  int // index into the per-volume reader limits; -1 for none
}

const partialChunk = 16 << 10

// Find searches the roots for duplicate files.
func Find(ctx context.Context, opts Options) (*Result, error) {
	start := time.Now()
	if opts.MinSize <= 0 {
		// Empty files are all "identical" but waste nothing.
		opts.MinSize = 1
	}
	if opts.Workers <= 0 {
		opts.Workers = max(2, runtime.NumCPU())
	}
	prog := opts.Progress
	if prog == nil {
		prog = &Progress{}
	}
	if opts.SeekPenalty == nil {
		opts.SeekPenalty = disk.SeekPenalty
	}
	if opts.VolumeKey == nil {
		opts.VolumeKey = disk.VolumeKey
	}
	res := &Result{}
	if opts.Cache != nil {
		// Keep what was hashed even if the search is cancelled or fails.
		stop := opts.Cache.autosave(time.Minute)
		defer func() {
			stop()
			_ = opts.Cache.Save()
		}()
	}

	prog.Stage.Store("scanning")
	bySize := map[int64][]candidate{}
	seenPath := map[string]bool{}
	// Spinning volumes, by key, and their index into the reader limits.
	spinning := map[string]int{}
	for _, root := range opts.Roots {
		root, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		vol := -1
		if s, known := opts.SeekPenalty(root); s && known {
			key := opts.VolumeKey(root)
			i, ok := spinning[key]
			if !ok {
				i = len(spinning)
				spinning[key] = i
			}
			vol = i
			res.Spinning = append(res.Spinning, root)
		}
		werr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				res.Errors++
				if d != nil && d.IsDir() && p != root {
					return fs.SkipDir
				}
				return nil
			}
			if p != root && scan.SkipEntry(p, d) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if excluded(opts.Exclude, d.Name(), p) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil || !scan.HasData(info) || info.Size() < opts.MinSize || scan.CloudOnly(info) {
				return nil
			}
			key := strings.ToLower(p)
			if runtime.GOOS == "linux" {
				key = p
			}
			if seenPath[key] {
				return nil
			}
			seenPath[key] = true
			res.Scanned++
			prog.Files.Add(1)
			bySize[info.Size()] = append(bySize[info.Size()], candidate{p, info.Size(), info.ModTime(), info, vol})
			return nil
		})
		if werr != nil && ctx.Err() != nil {
			return nil, werr
		}
	}

	// Stage 2: partial hash on same-size groups.
	prog.Stage.Store("hashing")
	// Names of the same file (hard links, the same folder reached by two
	// paths) are not duplicates: removing one frees nothing and may remove
	// the only copy. Keep one name per file identity.
	var groups [][]candidate
	for _, g := range bySize {
		if len(g) < 2 {
			continue
		}
		seen := map[[2]uint64]bool{}
		var uniq []candidate
		for _, c := range g {
			if id, ok := fileID(c.path, c.info); ok {
				if seen[id] {
					res.Aliases++
					continue
				}
				seen[id] = true
			}
			c.info = nil
			uniq = append(uniq, c)
		}
		if len(uniq) > 1 {
			groups = append(groups, uniq)
		}
	}
	partial := regroup(ctx, groups, opts.Workers, limits(len(spinning), spinningPartialReaders), prog, &res.Errors, func(c candidate) (string, error) {
		return opts.Cache.hash(c, true, &res.Reused)
	})
	// Stage 3: full hash. Files that fit in the partial window are already
	// fully hashed, so their partial key is exact.
	var needFull [][]candidate
	var final []bucket
	for _, b := range partial {
		if b.files[0].size <= 2*partialChunk {
			final = append(final, b)
		} else {
			needFull = append(needFull, b.files)
		}
	}
	final = append(final, regroup(ctx, needFull, opts.Workers, limits(len(spinning), spinningFullReaders), prog, &res.Errors, func(c candidate) (string, error) {
		return opts.Cache.hash(c, false, &res.Reused)
	})...)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, b := range final {
		g := b.files
		grp := Group{Size: g[0].size, Hash: b.key, Wasted: g[0].size * int64(len(g)-1)}
		for _, c := range g {
			grp.Files = append(grp.Files, File{Path: c.path, ModTime: c.mod})
		}
		sort.Slice(grp.Files, func(i, j int) bool { return grp.Files[i].Path < grp.Files[j].Path })
		res.Groups = append(res.Groups, grp)
		res.Wasted += grp.Wasted
	}
	sort.Slice(res.Groups, func(i, j int) bool {
		if res.Groups[i].Wasted != res.Groups[j].Wasted {
			return res.Groups[i].Wasted > res.Groups[j].Wasted
		}
		return res.Groups[i].Files[0].Path < res.Groups[j].Files[0].Path
	})
	res.Duration = time.Since(start)
	prog.Stage.Store("done")
	return res, nil
}

type bucket struct {
	key   string
	files []candidate
}

// limits returns one reader slot pool of size n per spinning volume.
func limits(volumes, n int) []chan struct{} {
	out := make([]chan struct{}, volumes)
	for i := range out {
		out[i] = make(chan struct{}, n)
	}
	return out
}

// regroup splits each group by key(candidate), keeping subgroups with >1 member.
// A candidate on a spinning volume waits for one of that volume's reader slots.
func regroup(ctx context.Context, groups [][]candidate, workers int, slots []chan struct{}, prog *Progress, errs *int64,
	key func(candidate) (string, error)) []bucket {
	type job struct {
		g int
		c candidate
	}
	type out struct {
		g   int
		c   candidate
		key string
		err error
	}
	jobs := make(chan job)
	results := make(chan out)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				var slot chan struct{}
				if j.c.vol >= 0 && j.c.vol < len(slots) {
					slot = slots[j.c.vol]
					slot <- struct{}{}
				}
				k, err := key(j.c)
				if slot != nil {
					<-slot
				}
				prog.Hashed.Add(1)
				results <- out{j.g, j.c, k, err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for gi, g := range groups {
			for _, c := range g {
				select {
				case jobs <- job{gi, c}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()

	buckets := map[int]map[string][]candidate{}
	for r := range results {
		if r.err != nil {
			*errs++
			continue
		}
		if buckets[r.g] == nil {
			buckets[r.g] = map[string][]candidate{}
		}
		buckets[r.g][r.key] = append(buckets[r.g][r.key], r.c)
	}
	var next []bucket
	for _, b := range buckets {
		for k, g := range b {
			if len(g) > 1 {
				next = append(next, bucket{key: k, files: g})
			}
		}
	}
	return next
}

func hashFile(path string, size int64, partial bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if partial && size > 2*partialChunk {
		if _, err := io.CopyN(h, f, partialChunk); err != nil {
			return "", err
		}
		if _, err := f.Seek(-partialChunk, io.SeekEnd); err != nil {
			return "", err
		}
		if _, err := io.CopyN(h, f, partialChunk); err != nil {
			return "", err
		}
	} else if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func excluded(patterns []string, name, full string) bool {
	for _, p := range patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
		if ok, _ := filepath.Match(p, full); ok {
			return true
		}
	}
	return false
}

// KeepRule chooses which copy of a group survives.
type KeepRule string

// Keep rules.
const (
	KeepOldest   KeepRule = "oldest"
	KeepNewest   KeepRule = "newest"
	KeepShortest KeepRule = "shortest"
)

// ParseKeep validates a keep rule; "path:<dir>" prefers copies inside dir.
func ParseKeep(s string) (KeepRule, error) {
	switch KeepRule(s) {
	case KeepOldest, KeepNewest, KeepShortest:
		return KeepRule(s), nil
	}
	if strings.HasPrefix(s, "path:") && len(s) > 5 {
		return KeepRule(s), nil
	}
	return "", fmt.Errorf("invalid keep rule %q (oldest, newest, shortest, path:<dir>)", s)
}

// Keeper returns the index of the file to keep in g.
func (k KeepRule) Keeper(g Group) int {
	best := 0
	for i := 1; i < len(g.Files); i++ {
		a, b := g.Files[i], g.Files[best]
		switch {
		case strings.HasPrefix(string(k), "path:"):
			dir := filepath.Clean(strings.TrimPrefix(string(k), "path:"))
			ina, inb := within(a.Path, dir), within(b.Path, dir)
			if ina != inb {
				if ina {
					best = i
				}
				continue
			}
			if a.ModTime.Before(b.ModTime) {
				best = i
			}
		case k == KeepNewest:
			if a.ModTime.After(b.ModTime) {
				best = i
			}
		case k == KeepShortest:
			if len(a.Path) < len(b.Path) {
				best = i
			}
		default: // oldest
			if a.ModTime.Before(b.ModTime) {
				best = i
			}
		}
	}
	return best
}

func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && !strings.HasPrefix(rel, "..")
}

// LinkSkips counts copies AddLinksToPlan left out, by reason.
type LinkSkips struct {
	// Recent copies changed within the idle period: a file still being
	// written must not share its bytes.
	Recent int `json:"recent,omitempty"`
	// Elsewhere copies are on another volume than the copy kept.
	Elsewhere int `json:"elsewhere,omitempty"`
}

// AddLinksToPlan adds, for each group, actions replacing the copies on the
// kept copy's volume with hard links to it. Groups with a copy changed in
// the last idle period are left out.
func AddLinksToPlan(p *plan.Plan, g *plan.Guard, groups []Group, keep KeepRule, idle time.Duration) (LinkSkips, []error) {
	var skips LinkSkips
	var errs []error
	cutoff := time.Now().Add(-idle)
	for gi, grp := range groups {
		if slices.ContainsFunc(grp.Files, func(f File) bool { return f.ModTime.After(cutoff) }) {
			skips.Recent += len(grp.Files) - 1
			continue
		}
		k := keep.Keeper(grp)
		kinfo, err := os.Lstat(grp.Files[k].Path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		kid, ok := fileID(grp.Files[k].Path, kinfo)
		for i, f := range grp.Files {
			if i == k {
				continue
			}
			info, err := os.Lstat(f.Path)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if id, ok2 := fileID(f.Path, info); !ok || !ok2 || id[0] != kid[0] {
				skips.Elsewhere++
				continue
			}
			reason := fmt.Sprintf("becomes a link to %s (same bytes)", grp.Files[k].Path)
			if _, err := p.AddLink(g, f.Path, grp.Files[k].Path, reason, fmt.Sprintf("duplicate-group-%d", gi+1)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return skips, errs
}

// AddToPlan adds trash actions for every copy except the keeper in each group.
func AddToPlan(p *plan.Plan, g *plan.Guard, groups []Group, keep KeepRule) []error {
	var errs []error
	for gi, grp := range groups {
		k := keep.Keeper(grp)
		for i, f := range grp.Files {
			if i == k {
				continue
			}
			reason := fmt.Sprintf("duplicate of %s", grp.Files[k].Path)
			a, err := p.AddPath(g, plan.KindTrash, f.Path, reason, fmt.Sprintf("duplicate-group-%d", gi+1), grp.Size)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			a.Keep = grp.Files[k].Path
		}
	}
	return errs
}
