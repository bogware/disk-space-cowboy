// Package scan implements a fast, parallel, read-only filesystem scanner that
// produces a compact summary: a directory-size tree, the largest files, stale
// large files and per-type usage.
package scan

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/disk"
	"github.com/bogware/disk-space-cowboy/internal/ioprio"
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

	// Workers <= 0 picks a default: 2 readers at background priority on a
	// spinning disk, where more only make the heads jump, else 2 per CPU.
	// LowPriority reads at background I/O priority. DiskUse between 0 and 1
	// paces reading so the scan keeps the disk busy only that share of the
	// time (with one reader, e.g. 0.5 leaves it idle half the time).
	LowPriority bool
	DiskUse     float64

	// TimeLimit and MaxFiles stop the scan early with a partial result.
	TimeLimit time.Duration
	MaxFiles  int64
	// Save, when set, receives the scan's State: every so often while it
	// runs, when it stops early, and once complete. Resume continues the
	// scan a State describes.
	Save   func(*State) error
	Resume *State
	// Previous is the record of an earlier complete scan of Root. Folders
	// that had no writes in the 30 days before it and whose modification
	// time is unchanged are taken from it instead of read. Dirty lists
	// paths changed since, which are always read.
	Previous *State
	Dirty    []string
}

// Progress exposes live counters for UI spinners.
type Progress struct {
	Files atomic.Int64
	Dirs  atomic.Int64
	Bytes atomic.Int64
	// Expected, when set by the caller, is how many bytes the scan should
	// find (e.g. the volume's used space), for showing a percentage.
	Expected atomic.Int64
	// Reused counts folders taken from a previous record instead of read.
	Reused atomic.Int64
	// Resumed is set when the scan continues one stopped earlier.
	Resumed atomic.Bool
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
	// ModTime is the folder's own modification time (Unix nanoseconds),
	// which changes when entries are added, removed or renamed in it.
	ModTime int64 `json:"-"`

	read      bool // its entries have been read and recorded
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

	// FinishedAt is when the scan completed; ScannedAt is when it began
	// (the first session's start, for a resumed scan).
	FinishedAt time.Time `json:"finished_at,omitzero"`
	// Sessions is how many runs the scan took (above 1 when resumed).
	Sessions int `json:"sessions,omitempty"`
	// Partial is set when a limit stopped the scan; Pending folders were
	// not read and count as empty.
	Partial bool  `json:"partial,omitempty"`
	Pending int64 `json:"pending_dirs,omitempty"`
	// Gentle describes how reading was held back, if it was.
	Gentle string `json:"gentle,omitempty"`
	// RefreshedFrom is when the record a refresh reused folders from was
	// made; ReusedDirs counts those folders. Approx is set when folders
	// were reused: Types and Stale may then miss files inside them.
	RefreshedFrom time.Time `json:"refreshed_from,omitzero"`
	ReusedDirs    int64     `json:"reused_dirs,omitempty"`
	Approx        bool      `json:"approx,omitempty"`
}

// Finished returns when the scan completed.
func (r *Result) Finished() time.Time {
	if !r.FinishedAt.IsZero() {
		return r.FinishedAt
	}
	return r.ScannedAt.Add(r.Duration)
}

const maxErrorSamples = 20

type scanner struct {
	opts    Options
	rootDev uint64
	sem     chan struct{}
	wg      sync.WaitGroup
	ctx     context.Context
	stop    context.CancelCauseFunc
	files   atomic.Int64 // files read in this session, for MaxFiles
	tree    *DirNode

	// ck is held shared while a folder's results are recorded and
	// exclusively while a checkpoint copies them, so a checkpoint never
	// holds a folder half recorded.
	ck sync.RWMutex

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

	// Sessions of a resumed scan.
	started      time.Time // first session's start
	sessionStart time.Time
	sessions     int
	elapsed      time.Duration // in earlier sessions

	// Refreshing from an earlier record.
	prevLargest   map[string][]FileEntry // the record's largest files, under each folder above them
	prevStale     map[string][]FileEntry
	dirty         []string
	refreshedFrom time.Time
	reusedBefore  int64
}

// errLimit stops a scan at TimeLimit or MaxFiles.
var errLimit = errors.New("scan limit reached")

// autosaveEvery is the shortest interval between saves of a running scan;
// a save that takes long stretches it, to keep saving under 5% of the time.
var autosaveEvery = 30 * time.Second

// Run scans opts.Root and returns the summary. It never modifies anything.
//
// A scan stopped by TimeLimit or MaxFiles returns a partial result; one
// cancelled through ctx returns a *StoppedError. Either way, with Save set
// its progress is saved first, and passing that State as Resume continues.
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
	spinning := false
	if opts.Workers <= 0 {
		if spinning, _ = disk.SeekPenalty(root); spinning {
			opts.Workers, opts.LowPriority = 2, true
		} else {
			opts.Workers = max(4, runtime.NumCPU()*2)
		}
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
	if opts.Progress == nil {
		opts.Progress = &Progress{}
	}
	opts.Root = root

	lowered := false
	if opts.LowPriority {
		var restore func()
		restore, lowered = ioprio.Background()
		defer restore()
	}

	sctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	now := time.Now()
	s := &scanner{
		opts:         opts,
		sem:          make(chan struct{}, opts.Workers),
		ctx:          sctx,
		stop:         stop,
		types:        map[string]*TypeStat{},
		seenInodes:   map[[2]uint64]struct{}{},
		started:      now,
		sessionStart: now,
		sessions:     1,
	}
	if dev, ok := deviceID(info); ok {
		s.rootDev = dev
	}

	tree := &DirNode{Name: root, ModTime: info.ModTime().UnixNano()}
	if st := opts.Resume; st != nil && samePath(st.Root, root) {
		if t, err := st.Tree(); err == nil {
			tree = t
			tree.Name = root
			s.load(st)
		}
	}
	var prev *DirNode
	if p := opts.Previous; p != nil && opts.Resume == nil && p.Complete() && samePath(p.Root, root) {
		if t, err := p.Tree(); err == nil {
			prev = t
			s.indexPrevious(p)
			s.dirty = opts.Dirty
			s.refreshedFrom = p.StartedAt
		}
	}
	s.tree = tree
	s.staleCut = s.started.Add(-opts.StaleAfter)
	for i, w := range RecentWindows {
		s.recentCut[i] = s.started.Add(-w)
	}
	if opts.TimeLimit > 0 {
		t := time.AfterFunc(opts.TimeLimit, func() { stop(errLimit) })
		defer t.Stop()
	}

	done := make(chan struct{})
	var saver sync.WaitGroup
	if opts.Save != nil {
		saver.Add(1)
		go func() {
			defer saver.Done()
			s.autosave(done)
		}()
	}
	s.wg.Add(1)
	s.walk(root, tree, prev)
	s.wg.Wait()
	close(done)
	saver.Wait()

	var partial bool
	var pending int64
	if sctx.Err() != nil {
		st := s.state()
		saved := opts.Save != nil && opts.Save(st) == nil
		if ctx.Err() != nil {
			return nil, &StoppedError{Saved: saved, Files: st.Files, Pending: st.Pending}
		}
		partial, pending = true, st.Pending
	}
	finalize(tree)
	if !partial && opts.Save != nil {
		_ = opts.Save(s.state()) // the record a later refresh starts from
	}

	finished := time.Now()
	res := &Result{
		Root:          root,
		ScannedAt:     s.started,
		FinishedAt:    finished,
		Duration:      s.elapsed + finished.Sub(s.sessionStart),
		Sessions:      s.sessions,
		TotalSize:     tree.Size,
		Files:         tree.Files,
		Dirs:          tree.Dirs,
		Tree:          tree,
		LargestFiles:  s.largest.sorted(),
		Stale:         s.stale.sorted(),
		RecentFiles:   make([][]FileEntry, nRecent),
		StaleAfter:    opts.StaleAfter,
		Errors:        s.errs,
		ErrorSamples:  s.errSamples,
		Skipped:       s.skipped,
		Partial:       partial,
		Pending:       pending,
		Gentle:        gentleNote(opts, spinning, lowered),
		RefreshedFrom: s.refreshedFrom,
		ReusedDirs:    s.reusedBefore + opts.Progress.Reused.Load(),
	}
	res.Approx = res.ReusedDirs > 0
	for i := range s.recent {
		res.RecentFiles[i] = s.recent[i].sorted()
	}
	for _, t := range s.types {
		res.Types = append(res.Types, *t)
	}
	sort.Slice(res.Types, func(i, j int) bool { return res.Types[i].Size > res.Types[j].Size })
	return res, nil
}

// gentleNote describes how reading was held back, or "" if it wasn't.
func gentleNote(opts Options, spinning, lowered bool) string {
	if !spinning && !lowered && (opts.DiskUse <= 0 || opts.DiskUse >= 1) {
		return ""
	}
	var parts []string
	if opts.Workers == 1 {
		parts = append(parts, "1 reader")
	} else {
		parts = append(parts, fmt.Sprintf("%d readers", opts.Workers))
	}
	if lowered {
		parts = append(parts, "background priority")
	}
	if opts.DiskUse > 0 && opts.DiskUse < 1 {
		parts = append(parts, fmt.Sprintf("%.0f%% of disk time", opts.DiskUse*100))
	}
	note := strings.Join(parts, ", ")
	if spinning {
		note = "spinning disk: " + note
	}
	return note
}

// load restores a stopped scan's progress before it continues.
func (s *scanner) load(st *State) {
	for _, f := range st.Largest {
		s.largest.pushBounded(f, s.opts.TopFiles)
	}
	for _, f := range st.Stale {
		s.stale.pushBounded(f, s.opts.TopStale)
	}
	for i := range min(len(st.Recent), nRecent) {
		for _, f := range st.Recent[i] {
			s.recent[i].pushBounded(f, s.opts.TopFiles)
		}
	}
	for _, t := range st.Types {
		cp := t
		s.types[t.Ext] = &cp
	}
	s.errs, s.errSamples, s.skipped = st.Errors, st.ErrorSamples, st.Skipped
	for _, id := range st.Inodes {
		s.seenInodes[id] = struct{}{}
	}
	if !st.StartedAt.IsZero() {
		s.started = st.StartedAt
	}
	s.sessions = st.Sessions + 1
	s.elapsed = st.Elapsed
	s.refreshedFrom, s.reusedBefore = st.RefreshedFrom, st.ReusedDirs
	p := s.opts.Progress
	p.Resumed.Store(true)
	p.Files.Add(st.Files)
	p.Dirs.Add(st.Dirs)
	p.Bytes.Add(st.Bytes)
}

// state copies the scan's progress. Folders not read yet are kept as
// pending, so the scan can continue from it.
func (s *scanner) state() *State {
	s.ck.Lock()
	defer s.ck.Unlock()
	now := time.Now()
	p := s.opts.Progress
	st := &State{
		Root:          s.opts.Root,
		StartedAt:     s.started,
		SavedAt:       now,
		Elapsed:       s.elapsed + now.Sub(s.sessionStart),
		Sessions:      s.sessions,
		Files:         p.Files.Load(),
		Dirs:          p.Dirs.Load(),
		Bytes:         p.Bytes.Load(),
		RefreshedFrom: s.refreshedFrom,
		ReusedDirs:    s.reusedBefore + p.Reused.Load(),
	}
	st.Approx = st.ReusedDirs > 0
	st.tree = appendNode(make([]byte, 0, 1<<16), s.tree, &st.Pending)
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Largest = s.largest.sorted()
	st.Stale = s.stale.sorted()
	st.Recent = make([][]FileEntry, nRecent)
	for i := range s.recent {
		st.Recent[i] = s.recent[i].sorted()
	}
	for _, t := range s.types {
		st.Types = append(st.Types, *t)
	}
	st.Errors = s.errs
	st.ErrorSamples = append([]string(nil), s.errSamples...)
	st.Skipped = append([]string(nil), s.skipped...)
	for id := range s.seenInodes {
		st.Inodes = append(st.Inodes, id)
	}
	return st
}

func (s *scanner) autosave(done <-chan struct{}) {
	every := autosaveEvery
	for {
		t := time.NewTimer(every)
		select {
		case <-done:
			t.Stop()
			return
		case <-t.C:
		}
		began := time.Now()
		_ = s.opts.Save(s.state())
		every = max(autosaveEvery, 20*time.Since(began))
	}
}

// walk reads one folder, unless it was read in an earlier session, then
// its subfolders. They are processed concurrently when a worker slot is
// free and inline otherwise, which bounds goroutines without risking
// deadlock. prev is the folder in the record a refresh starts from.
func (s *scanner) walk(dir string, node, prev *DirNode) {
	defer s.wg.Done()
	if s.ctx.Err() != nil {
		return
	}
	var prevKids []*DirNode
	if !node.read {
		prevKids = s.read(dir, node, prev)
	}
	for i, sub := range node.Children {
		var pk *DirNode
		if prevKids != nil {
			if pk = prevKids[i]; pk == sub {
				continue // taken whole from the record
			}
		}
		s.wg.Add(1)
		p := filepath.Join(dir, sub.Name)
		select {
		case s.sem <- struct{}{}:
			go func(p string, n, pk *DirNode) {
				defer func() { <-s.sem }()
				s.walk(p, n, pk)
			}(p, sub, pk)
		default:
			s.walk(p, sub, pk)
		}
	}
}

// read lists dir and records its files. It returns, for each subfolder,
// its counterpart in the record (the subfolder itself when it was reused),
// or nil without a record.
func (s *scanner) read(dir string, node, prev *DirNode) []*DirNode {
	began := time.Now()
	entries, mod, err := readDir(dir, s.opts.OneFileSystem && s.rootDev != 0)
	busy := time.Since(began)
	var prevByName map[string]*DirNode
	if prev != nil && len(prev.Children) > 0 {
		prevByName = make(map[string]*DirNode, len(prev.Children))
		for _, c := range prev.Children {
			prevByName[foldName(c.Name)] = c
		}
	}

	s.ck.RLock()
	if err != nil {
		s.recordErr(err) // readDir may return partial results along with an error
	}
	if !mod.IsZero() {
		node.ModTime = mod.UnixNano()
	}
	s.opts.Progress.Dirs.Add(1)

	var (
		localLargest []FileEntry
		localStale   []FileEntry
		localRecent  [nRecent][]FileEntry
		localTypes   = map[string]*TypeStat{}
		subnodes     []*DirNode
		prevKids     []*DirNode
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
			pc := prevByName[foldName(name)]
			if pc != nil && s.reusable(full, pc) {
				s.reuse(full, pc)
				child = pc
			}
			subnodes = append(subnodes, child)
			prevKids = append(prevKids, pc)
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
		s.files.Add(1)
		s.opts.Progress.Files.Add(1)
		s.opts.Progress.Bytes.Add(size)
	}
	node.Children = subnodes
	s.merge(localLargest, localStale, localRecent, localTypes)
	node.read = true
	s.ck.RUnlock()

	if s.opts.MaxFiles > 0 && s.files.Load() >= s.opts.MaxFiles {
		s.stop(errLimit)
	}
	s.pace(busy)
	if prev == nil {
		return nil
	}
	return prevKids
}

// pace waits after a folder was read so the scan keeps the disk busy only
// the DiskUse share of the time.
func (s *scanner) pace(busy time.Duration) {
	u := s.opts.DiskUse
	if u <= 0 || u >= 1 || busy <= 0 {
		return
	}
	t := time.NewTimer(min(time.Duration(float64(busy)*(1-u)/u), time.Second))
	defer t.Stop()
	select {
	case <-t.C:
	case <-s.ctx.Done():
	}
}

// reusable reports whether a subfolder can be taken from the record: it
// had no writes in the 30 days before the record, nothing dscowboy changed
// since lies in or above it, and its modification time is unchanged.
// Changes deep inside such a folder go unseen; that is what --fresh is for.
func (s *scanner) reusable(full string, pc *DirNode) bool {
	if !pc.read || pc.ModTime == 0 || pc.RecentBytes(nRecent-1) != 0 {
		return false
	}
	for _, d := range s.dirty {
		if within(d, full) || within(full, d) {
			return false
		}
	}
	// The folder's own time, not the copy in its parent's listing (which
	// NTFS updates lazily): one metadata read per candidate.
	info, err := os.Lstat(full)
	return err == nil && info.IsDir() && info.ModTime().UnixNano() == pc.ModTime
}

// reuse counts a folder taken from the record and carries over the
// record's largest and stale files inside it.
func (s *scanner) reuse(full string, pc *DirNode) {
	p := s.opts.Progress
	p.Reused.Add(pc.Dirs + 1)
	p.Dirs.Add(pc.Dirs + 1)
	p.Files.Add(pc.Files)
	p.Bytes.Add(pc.Size)
	key := foldName(full)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.prevLargest[key] {
		s.largest.pushBounded(f, s.opts.TopFiles)
	}
	for _, f := range s.prevStale[key] {
		s.stale.pushBounded(f, s.opts.TopStale)
	}
}

// indexPrevious files the record's largest and stale files under every
// folder above them, so reusing a folder can find them directly.
func (s *scanner) indexPrevious(p *State) {
	index := func(files []FileEntry) map[string][]FileEntry {
		m := map[string][]FileEntry{}
		for _, f := range files {
			for d := filepath.Dir(f.Path); within(p.Root, d) && !samePath(d, p.Root); d = filepath.Dir(d) {
				k := foldName(d)
				m[k] = append(m[k], f)
			}
		}
		return m
	}
	s.prevLargest = index(p.Largest)
	s.prevStale = index(p.Stale)
}

// foldName is a key under which names that refer to the same file on
// this system compare equal.
func foldName(name string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(name)
	}
	return name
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
