// Package scan implements a fast, parallel, read-only filesystem scanner that
// produces a compact summary: a directory-size tree, the largest files, stale
// large files and per-type usage.
package scan

import (
	"container/heap"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configures a scan.
type Options struct {
	Root          string
	Exclude       []string // glob patterns matched against base names and full paths
	OneFileSystem bool
	Workers       int
	TopFiles      int           // how many largest files to keep (default 200)
	StaleAfter    time.Duration // files not modified for this long are "stale" (default 180d)
	StaleMinSize  int64         // ignore stale files smaller than this (default 10 MiB)
	TopStale      int           // how many stale files to keep (default 200)
	// Progress, if set, is updated atomically as the scan runs.
	Progress *Progress
}

// Progress exposes live counters for UI spinners.
type Progress struct {
	Files atomic.Int64
	Dirs  atomic.Int64
	Bytes atomic.Int64
}

// RecentWindows are the ages a scan tracks recent writes for: per folder,
// the bytes of files modified within each window before the scan, and the
// largest such files.
var RecentWindows = [nRecent]time.Duration{24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour}

const nRecent = 3

// RecentWindow returns the index of the smallest tracked window covering
// age, and false when age is longer than all of them.
func RecentWindow(age time.Duration) (int, bool) {
	for i, w := range RecentWindows {
		if age <= w {
			return i, true
		}
	}
	return nRecent - 1, false
}

// DirNode is one directory in the size tree.
type DirNode struct {
	Name     string     `json:"name"`
	Size     int64      `json:"size"`
	Files    int64      `json:"files"`
	Dirs     int64      `json:"dirs"`
	Children []*DirNode `json:"children,omitempty"`
	// Recent holds, per RecentWindows entry, the bytes of files in this tree
	// modified within that window before the scan; nil when there are none.
	Recent []int64 `json:"recent,omitempty"`

	ownSize   int64
	ownFiles  int64
	ownRecent [nRecent]int64
}

// RecentBytes returns the bytes in n written within window i.
func (n *DirNode) RecentBytes(i int) int64 {
	if n == nil || i < 0 || i >= len(n.Recent) {
		return 0
	}
	return n.Recent[i]
}

// FileEntry is a file reference with size and modification time.
type FileEntry struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// TypeStat aggregates usage by extension.
type TypeStat struct {
	Ext      string `json:"ext"`
	Category string `json:"category"`
	Size     int64  `json:"size"`
	Count    int64  `json:"count"`
}

// Result is the summary of a scan.
type Result struct {
	Root         string        `json:"root"`
	ScannedAt    time.Time     `json:"scanned_at"`
	Duration     time.Duration `json:"duration_ns"`
	TotalSize    int64         `json:"total_size"`
	Files        int64         `json:"files"`
	Dirs         int64         `json:"dirs"`
	Tree         *DirNode      `json:"tree"`
	LargestFiles []FileEntry   `json:"largest_files"`
	Stale        []FileEntry   `json:"stale_files"`
	StaleAfter   time.Duration `json:"stale_after_ns"`
	Types        []TypeStat    `json:"types"`
	// RecentFiles holds, per RecentWindows entry, the largest files
	// modified within it. Nil in scans saved before it was tracked.
	RecentFiles  [][]FileEntry `json:"recent_files,omitempty"`
	Errors       int64         `json:"errors"`
	ErrorSamples []string      `json:"error_samples,omitempty"`
	Skipped      []string      `json:"skipped,omitempty"`
}

const maxErrorSamples = 20

type scanner struct {
	opts    Options
	rootDev uint64
	sem     chan struct{}
	wg      sync.WaitGroup
	ctx     context.Context

	mu         sync.Mutex
	largest    fileHeap
	stale      fileHeap
	recent     [nRecent]fileHeap
	recentCut  [nRecent]time.Time
	types      map[string]*TypeStat
	errs       int64
	errSamples []string
	skipped    []string
	seenInodes map[[2]uint64]struct{}
	staleCut   time.Time
}

// Run scans opts.Root and returns the summary. It never modifies anything.
func Run(ctx context.Context, opts Options) (*Result, error) {
	root, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	// Stat, not Lstat: a root given as a link (macOS /tmp, a Windows
	// junction) is scanned as the folder it points to. Links found inside
	// the tree are still never followed.
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "scan", Path: root, Err: errNotDir}
	}
	if opts.Workers <= 0 {
		opts.Workers = max(4, runtime.NumCPU()*2)
	}
	if opts.TopFiles <= 0 {
		opts.TopFiles = 200
	}
	if opts.TopStale <= 0 {
		opts.TopStale = 200
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = 180 * 24 * time.Hour
	}
	if opts.StaleMinSize <= 0 {
		opts.StaleMinSize = 10 << 20
	}
	opts.Root = root

	s := &scanner{
		opts:       opts,
		sem:        make(chan struct{}, opts.Workers),
		ctx:        ctx,
		types:      map[string]*TypeStat{},
		seenInodes: map[[2]uint64]struct{}{},
		staleCut:   time.Now().Add(-opts.StaleAfter),
	}
	for i, w := range RecentWindows {
		s.recentCut[i] = time.Now().Add(-w)
	}
	if dev, ok := deviceID(info); ok {
		s.rootDev = dev
	}

	start := time.Now()
	tree := &DirNode{Name: root}
	s.wg.Add(1)
	s.walk(root, tree)
	s.wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	finalize(tree)

	res := &Result{
		Root:         root,
		ScannedAt:    start,
		Duration:     time.Since(start),
		TotalSize:    tree.Size,
		Files:        tree.Files,
		Dirs:         tree.Dirs,
		Tree:         tree,
		LargestFiles: s.largest.sorted(),
		Stale:        s.stale.sorted(),
		RecentFiles:  make([][]FileEntry, nRecent),
		StaleAfter:   opts.StaleAfter,
		Errors:       s.errs,
		ErrorSamples: s.errSamples,
		Skipped:      s.skipped,
	}
	for i := range s.recent {
		res.RecentFiles[i] = s.recent[i].sorted()
	}
	for _, t := range s.types {
		res.Types = append(res.Types, *t)
	}
	sort.Slice(res.Types, func(i, j int) bool { return res.Types[i].Size > res.Types[j].Size })
	return res, nil
}

// walk processes one directory. Subdirectories are processed concurrently when
// a worker slot is free and inline otherwise, which bounds goroutines without
// risking deadlock.
func (s *scanner) walk(dir string, node *DirNode) {
	defer s.wg.Done()
	if s.ctx.Err() != nil {
		return
	}
	entries, err := readDir(dir, s.opts.OneFileSystem && s.rootDev != 0)
	if err != nil {
		s.recordErr(err)
		// readDir may return partial results along with an error.
	}
	if s.opts.Progress != nil {
		s.opts.Progress.Dirs.Add(1)
	}

	var (
		localLargest []FileEntry
		localStale   []FileEntry
		localRecent  [nRecent][]FileEntry
		localTypes   = map[string]*TypeStat{}
		subdirs      []string
		subnodes     []*DirNode
	)
	threshold, recentMin := s.thresholds()

	for _, e := range entries {
		name := e.name
		full := filepath.Join(dir, name)
		if s.excluded(name, full) {
			continue
		}
		if e.skip {
			continue // never follow links, junctions or special files
		}
		if e.dir {
			if e.devOK && s.opts.OneFileSystem && s.rootDev != 0 && e.dev != s.rootDev {
				s.mu.Lock()
				s.skipped = append(s.skipped, full)
				s.mu.Unlock()
				continue
			}
			child := &DirNode{Name: name}
			subdirs = append(subdirs, full)
			subnodes = append(subnodes, child)
			continue
		}
		if e.err != nil {
			s.recordErr(e.err)
			continue
		}
		size := e.size
		if e.cloud {
			continue // placeholder (e.g. OneDrive online-only): uses no local space
		}
		if e.linked && s.seenBefore(e.id) {
			continue // another hard link to this file was already counted
		}
		modTime := e.mod
		node.ownSize += size
		node.ownFiles++
		ext := extOf(name)
		ts := localTypes[ext]
		if ts == nil {
			ts = &TypeStat{Ext: ext, Category: Category(ext)}
			localTypes[ext] = ts
		}
		ts.Size += size
		ts.Count++
		if size >= threshold {
			localLargest = append(localLargest, FileEntry{Path: full, Size: size, ModTime: modTime})
		}
		if size >= s.opts.StaleMinSize && modTime.Before(s.staleCut) {
			localStale = append(localStale, FileEntry{Path: full, Size: size, ModTime: modTime})
		}
		for i, cut := range s.recentCut {
			if !modTime.After(cut) {
				continue // a wider window may still hold it
			}
			node.ownRecent[i] += size
			if size >= recentMin[i] {
				localRecent[i] = append(localRecent[i], FileEntry{Path: full, Size: size, ModTime: modTime})
			}
		}
		if s.opts.Progress != nil {
			s.opts.Progress.Files.Add(1)
			s.opts.Progress.Bytes.Add(size)
		}
	}
	node.Children = subnodes

	s.merge(localLargest, localStale, localRecent, localTypes)

	for i, sub := range subdirs {
		s.wg.Add(1)
		select {
		case s.sem <- struct{}{}:
			go func(p string, n *DirNode) {
				defer func() { <-s.sem }()
				s.walk(p, n)
			}(sub, subnodes[i])
		default:
			s.walk(sub, subnodes[i])
		}
	}
}

// seenBefore records a hard-linked inode and reports whether it was already
// counted, so totals reflect real disk usage.
func (s *scanner) seenBefore(id [2]uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.seenInodes[id]; ok {
		return true
	}
	s.seenInodes[id] = struct{}{}
	return false
}

// thresholds returns the smallest size that can still enter the largest
// files list, and each recent files list.
func (s *scanner) thresholds() (largest int64, recent [nRecent]int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	min := func(h fileHeap) int64 {
		if len(h) < s.opts.TopFiles {
			return 0
		}
		return h[0].Size
	}
	for i := range s.recent {
		recent[i] = min(s.recent[i])
	}
	return min(s.largest), recent
}

func (s *scanner) merge(largest, stale []FileEntry, recent [nRecent][]FileEntry, types map[string]*TypeStat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range largest {
		s.largest.pushBounded(f, s.opts.TopFiles)
	}
	for i := range recent {
		for _, f := range recent[i] {
			s.recent[i].pushBounded(f, s.opts.TopFiles)
		}
	}
	for _, f := range stale {
		s.stale.pushBounded(f, s.opts.TopStale)
	}
	for k, v := range types {
		t := s.types[k]
		if t == nil {
			cp := *v
			s.types[k] = &cp
			continue
		}
		t.Size += v.Size
		t.Count += v.Count
	}
}

func (s *scanner) recordErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs++
	if len(s.errSamples) < maxErrorSamples {
		s.errSamples = append(s.errSamples, err.Error())
	}
}

func (s *scanner) excluded(name, full string) bool {
	for _, pat := range s.opts.Exclude {
		if ok, _ := filepath.Match(pat, name); ok {
			return true
		}
		if ok, _ := filepath.Match(pat, full); ok {
			return true
		}
		if filepath.IsAbs(pat) && (full == filepath.Clean(pat)) {
			return true
		}
	}
	return false
}

// finalize computes cumulative sizes bottom-up and sorts children by size.
func finalize(n *DirNode) {
	n.Size = n.ownSize
	n.Files = n.ownFiles
	n.Dirs = 0
	recent := n.ownRecent
	for _, c := range n.Children {
		finalize(c)
		n.Size += c.Size
		n.Files += c.Files
		n.Dirs += c.Dirs + 1
		for i, b := range c.Recent {
			recent[i] += b
		}
	}
	n.Recent = nil
	if recent != ([nRecent]int64{}) {
		n.Recent = recent[:]
	}
	sort.Slice(n.Children, func(i, j int) bool { return n.Children[i].Size > n.Children[j].Size })
}

// Find returns the node for an absolute path inside the tree, or nil.
func (r *Result) Find(path string) *DirNode {
	path = filepath.Clean(path)
	if samePath(path, r.Root) {
		return r.Tree
	}
	rel, err := filepath.Rel(r.Root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	n := r.Tree
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		var next *DirNode
		for _, c := range n.Children {
			if samePath(c.Name, part) {
				next = c
				break
			}
		}
		if next == nil {
			return nil
		}
		n = next
	}
	return n
}

// Contains reports whether path lies within the scanned root.
func (r *Result) Contains(path string) bool {
	rel, err := filepath.Rel(r.Root, filepath.Clean(path))
	return err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func extOf(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" || len(ext) > 12 {
		return "(none)"
	}
	return ext
}

// fileHeap is a min-heap by size used to keep the N largest entries.
type fileHeap []FileEntry

func (h fileHeap) Len() int           { return len(h) }
func (h fileHeap) Less(i, j int) bool { return h[i].Size < h[j].Size }
func (h fileHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *fileHeap) Push(x any)        { *h = append(*h, x.(FileEntry)) }
func (h *fileHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

func (h *fileHeap) pushBounded(f FileEntry, limit int) {
	if h.Len() < limit {
		heap.Push(h, f)
		return
	}
	if (*h)[0].Size < f.Size {
		(*h)[0] = f
		heap.Fix(h, 0)
	}
}

func (h fileHeap) sorted() []FileEntry {
	out := append([]FileEntry(nil), h...)
	sort.Slice(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out
}

type scanError string

func (e scanError) Error() string { return string(e) }

const errNotDir = scanError("not a directory")
