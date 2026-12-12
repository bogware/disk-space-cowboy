package scan

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Snapshots keep a compact record of past scans (folder sizes only) so a
// later scan can show what grew. One is saved whenever a scan actually runs.
type Snapshots struct {
	Dir string
}

// Snapshot is the folder-size tree of one scan.
type Snapshot struct {
	Root      string    `json:"root"`
	Signature string    `json:"sig"`
	Time      time.Time `json:"time"`
	Total     int64     `json:"total"`
	Files     int64     `json:"files"`
	Errors    int64     `json:"errors,omitempty"`
	Tree      *SnapNode `json:"tree"`
}

// SnapNode is one folder in a snapshot. Folders smaller than SnapshotMinSize,
// beyond snapMaxKids per parent or deeper than snapMaxDepth are left out;
// Trunc marks a folder whose children were cut that way.
type SnapNode struct {
	Name  string      `json:"n"`
	Size  int64       `json:"s"`
	Kids  []*SnapNode `json:"k,omitempty"`
	Trunc bool        `json:"t,omitempty"`
}

const (
	// SnapshotMinSize is the smallest folder a snapshot records.
	SnapshotMinSize = 1 << 20
	snapMaxKids     = 64
	snapMaxDepth    = 12

	snapKeepRecent = 24             // every snapshot from the last two days, up to this many
	snapRecentAge  = 48 * time.Hour // then one per day ...
	snapMaxAge     = 90 * 24 * time.Hour
)

type snapMeta struct {
	Root      string `json:"root"`
	Signature string `json:"sig"`
}

// signature identifies the scan options that change folder sizes, so only
// comparable snapshots are compared.
func signature(opts Options) string {
	ex := slices.Clone(opts.Exclude)
	sort.Strings(ex)
	return fmt.Sprintf("onefs=%v|exclude=%s", opts.OneFileSystem, strings.Join(ex, "\x00"))
}

func (s *Snapshots) keyDir(root, sig string) string {
	h := sha256.Sum256([]byte(filepath.Clean(root) + "|" + sig))
	return filepath.Join(s.Dir, hex.EncodeToString(h[:])[:24])
}

// Prune copies a scan tree into snapshot form.
func Prune(n *DirNode) *SnapNode { return prune(n, 0) }

func prune(n *DirNode, depth int) *SnapNode {
	out := &SnapNode{Name: n.Name, Size: n.Size}
	if depth >= snapMaxDepth {
		out.Trunc = len(n.Children) > 0
		return out
	}
	for i, c := range n.Children { // largest first
		if i >= snapMaxKids || c.Size < SnapshotMinSize {
			out.Trunc = true
			break
		}
		out.Kids = append(out.Kids, prune(c, depth+1))
	}
	return out
}

// FromResult turns a scan result into snapshot form.
func FromResult(r *Result) *Snapshot {
	return &Snapshot{Root: r.Root, Time: r.ScannedAt, Total: r.TotalSize, Files: r.Files,
		Errors: r.Errors, Tree: Prune(r.Tree)}
}

// Save records a snapshot of r and thins out old ones.
func (s *Snapshots) Save(opts Options, r *Result) error {
	if s == nil || s.Dir == "" || r == nil || r.Tree == nil {
		return nil
	}
	sig := signature(opts)
	dir := s.keyDir(r.Root, sig)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	meta, _ := json.Marshal(snapMeta{Root: r.Root, Signature: sig})
	if err := writeFileAtomic(filepath.Join(dir, "meta.json"), func(f *os.File) error {
		_, err := f.Write(meta)
		return err
	}); err != nil {
		return err
	}
	snap := FromResult(r)
	snap.Signature = sig
	name := strconv.FormatInt(r.ScannedAt.UnixNano(), 10) + ".json.gz"
	if err := writeFileAtomic(filepath.Join(dir, name), func(f *os.File) error {
		zw := gzip.NewWriter(f)
		if err := json.NewEncoder(zw).Encode(snap); err != nil {
			return err
		}
		return zw.Close()
	}); err != nil {
		return err
	}
	return thin(dir, time.Now())
}

func writeFileAtomic(path string, write func(*os.File) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	werr := write(tmp)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return errors.Join(werr, cerr)
	}
	return os.Rename(tmp.Name(), path)
}

// snapTimes lists the snapshot times in dir, newest first.
func snapTimes(dir string) []time.Time {
	ents, _ := os.ReadDir(dir)
	var out []time.Time
	for _, e := range ents {
		num, ok := strings.CutSuffix(e.Name(), ".json.gz")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(num, 10, 64); err == nil {
			out = append(out, time.Unix(0, n))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].After(out[j]) })
	return out
}

func snapFile(dir string, t time.Time) string {
	return filepath.Join(dir, strconv.FormatInt(t.UnixNano(), 10)+".json.gz")
}

// thin keeps every snapshot from the last two days (up to snapKeepRecent),
// then the newest one of each day, and nothing older than snapMaxAge.
func thin(dir string, now time.Time) error {
	seenDay := map[string]bool{}
	recent := 0
	var errs []error
	for _, t := range snapTimes(dir) {
		age := now.Sub(t)
		keep := false
		switch {
		case age > snapMaxAge:
		case age <= snapRecentAge && recent < snapKeepRecent:
			keep = true
			recent++
		default:
			day := t.Local().Format("2006-01-02")
			keep = !seenDay[day]
			seenDay[day] = true
		}
		if keep {
			seenDay[t.Local().Format("2006-01-02")] = true
			continue
		}
		if err := os.Remove(snapFile(dir, t)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func loadSnapshot(path string) (*Snapshot, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var s Snapshot
	if err := json.NewDecoder(zr).Decode(&s); err != nil {
		return nil, err
	}
	if s.Tree == nil {
		return nil, errors.New("snapshot has no tree")
	}
	return &s, nil
}

// Baseline finds the snapshot to compare a scan of root (taken with opts at
// time now) against: the newest one taken before cutoff, or when none is
// that old, the oldest one taken before now. Snapshots of a parent folder
// count too, using the part of their tree under root. It returns nil when
// there is nothing earlier to compare with.
func (s *Snapshots) Baseline(opts Options, root string, now, cutoff time.Time) (*Snapshot, error) {
	if s == nil || s.Dir == "" {
		return nil, nil
	}
	root = filepath.Clean(root)
	sig := signature(opts)
	type cand struct {
		t    time.Time
		dir  string
		root string
	}
	var cands []cand
	ents, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(s.Dir, e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
		if err != nil {
			continue
		}
		var m snapMeta
		if json.Unmarshal(raw, &m) != nil || m.Signature != sig || !within(m.Root, root) {
			continue
		}
		for _, t := range snapTimes(dir) {
			if t.UnixNano() < now.UnixNano() {
				cands = append(cands, cand{t, dir, m.Root})
			}
		}
	}
	// Newest first; for equal times prefer the snapshot of root itself
	// (deepest root) since it has the most detail.
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].t.Equal(cands[j].t) {
			return cands[i].t.After(cands[j].t)
		}
		return len(cands[i].root) > len(cands[j].root)
	})
	pick := func(c cand) *Snapshot {
		snap, err := loadSnapshot(snapFile(c.dir, c.t))
		if err != nil {
			return nil
		}
		return snap.Sub(root)
	}
	for _, c := range cands {
		if !c.t.After(cutoff) {
			if snap := pick(c); snap != nil {
				return snap, nil
			}
		}
	}
	for i := len(cands) - 1; i >= 0; i-- { // nothing that old: the oldest there is
		if snap := pick(cands[i]); snap != nil {
			return snap, nil
		}
	}
	return nil, nil
}

// within reports whether path is parent or equal to child.
func within(parent, child string) bool {
	if samePath(filepath.Clean(parent), filepath.Clean(child)) {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// Sub returns the snapshot narrowed to the folder at path, or nil when the
// snapshot did not record that folder.
func (s *Snapshot) Sub(path string) *Snapshot {
	path = filepath.Clean(path)
	if samePath(filepath.Clean(s.Root), path) {
		return s
	}
	rel, err := filepath.Rel(s.Root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil
	}
	n := s.Tree
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		n = n.child(part)
		if n == nil {
			return nil
		}
	}
	cp := *s
	cp.Root = path
	cp.Total = n.Size
	cp.Files = 0 // unknown below the root of the snapshot
	cp.Tree = n
	return &cp
}

func (n *SnapNode) child(name string) *SnapNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Kids {
		if c.Name == name {
			return c
		}
	}
	for _, c := range n.Kids {
		if samePath(c.Name, name) {
			return c
		}
	}
	return nil
}
