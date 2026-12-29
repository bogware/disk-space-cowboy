package scan

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// State is a scan's per-folder record: every folder's own size, file count,
// recent writes and modification time, plus the running lists. A scan saves
// one while it runs, so a stopped scan can continue where it left off, and
// one when it completes, so a later scan can refresh from it: folders that
// are unchanged and were cold are taken from the record instead of read.
type State struct {
	Root string `json:"root"`
	// StartedAt is when the first session of the scan began; Elapsed is the
	// time spent scanning across sessions.
	StartedAt time.Time     `json:"started_at"`
	SavedAt   time.Time     `json:"saved_at"`
	Elapsed   time.Duration `json:"elapsed_ns"`
	Sessions  int           `json:"sessions"`
	// Pending counts folders not read yet; 0 in a completed scan's record.
	Pending int64 `json:"pending"`
	Files   int64 `json:"files"`
	Dirs    int64 `json:"dirs"`
	Bytes   int64 `json:"bytes"`

	Largest      []FileEntry   `json:"largest,omitempty"`
	Stale        []FileEntry   `json:"stale,omitempty"`
	Recent       [][]FileEntry `json:"recent,omitempty"`
	Types        []TypeStat    `json:"types,omitempty"`
	Errors       int64         `json:"errors,omitempty"`
	ErrorSamples []string      `json:"error_samples,omitempty"`
	Skipped      []string      `json:"skipped,omitempty"`
	Inodes       [][2]uint64   `json:"inodes,omitempty"`

	RefreshedFrom time.Time `json:"refreshed_from,omitzero"`
	ReusedDirs    int64     `json:"reused_dirs,omitempty"`
	Approx        bool      `json:"approx,omitempty"`

	tree []byte   // encoded folder tree
	root *DirNode // decoded tree, built on first use
}

const stateMagic = "dscowboy-scan-state 1\n"

// Complete reports whether the state covers every folder.
func (s *State) Complete() bool { return s != nil && s.Pending == 0 }

// Write stores the state, gzip-compressed.
func (s *State) Write(w io.Writer) error {
	meta, err := json.Marshal(s)
	if err != nil {
		return err
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	head := binary.AppendUvarint([]byte(stateMagic), uint64(len(meta)))
	for _, part := range [][]byte{head, meta, s.tree} {
		if _, err := zw.Write(part); err != nil {
			return err
		}
	}
	return zw.Close()
}

// ReadState reads a state written by Write.
func ReadState(r io.Reader) (*State, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	br := bufio.NewReaderSize(zr, 1<<20)
	magic := make([]byte, len(stateMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != stateMagic {
		return nil, errors.New("not a scan state file")
	}
	n, err := binary.ReadUvarint(br)
	if err != nil || n > 256<<20 {
		return nil, errors.New("bad scan state header")
	}
	meta := make([]byte, n)
	if _, err := io.ReadFull(br, meta); err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(meta, &s); err != nil {
		return nil, err
	}
	if s.tree, err = io.ReadAll(br); err != nil {
		return nil, err
	}
	return &s, nil
}

// Tree decodes the folder tree, with own sizes and read flags; its totals
// are filled in. It is decoded once and then shared, so the caller must
// not use it after passing the state to Run.
func (s *State) Tree() (*DirNode, error) {
	if s.root != nil {
		return s.root, nil
	}
	d := decoder{buf: s.tree}
	n, err := d.node(0)
	if err != nil {
		return nil, err
	}
	if d.off != len(d.buf) {
		return nil, errors.New("scan state: trailing data")
	}
	finalize(n)
	s.root = n
	return n, nil
}

// Tree encoding, depth first: name, own size, own files, own recent bytes,
// modification time, flags, child count, then the children.
const flagRead = 1

func appendNode(b []byte, n *DirNode, pending *int64) []byte {
	b = binary.AppendUvarint(b, uint64(len(n.Name)))
	b = append(b, n.Name...)
	b = binary.AppendVarint(b, n.ownSize)
	b = binary.AppendVarint(b, n.ownFiles)
	for _, r := range n.ownRecent {
		b = binary.AppendVarint(b, r)
	}
	b = binary.AppendVarint(b, n.ModTime)
	var flags byte
	if n.read {
		flags |= flagRead
	} else {
		*pending++
	}
	b = append(b, flags)
	b = binary.AppendUvarint(b, uint64(len(n.Children)))
	for _, c := range n.Children {
		b = appendNode(b, c, pending)
	}
	return b
}

type decoder struct {
	buf []byte
	off int
}

var errCorrupt = errors.New("scan state: corrupt folder tree")

func (d *decoder) uvarint() (uint64, error) {
	v, n := binary.Uvarint(d.buf[d.off:])
	if n <= 0 {
		return 0, errCorrupt
	}
	d.off += n
	return v, nil
}

func (d *decoder) varint() (int64, error) {
	v, n := binary.Varint(d.buf[d.off:])
	if n <= 0 {
		return 0, errCorrupt
	}
	d.off += n
	return v, nil
}

func (d *decoder) node(depth int) (*DirNode, error) {
	if depth > 4096 {
		return nil, errCorrupt
	}
	l, err := d.uvarint()
	if err != nil || l > uint64(len(d.buf)-d.off) {
		return nil, errCorrupt
	}
	n := &DirNode{Name: string(d.buf[d.off : d.off+int(l)])}
	d.off += int(l)
	vals := []*int64{&n.ownSize, &n.ownFiles, &n.ownRecent[0], &n.ownRecent[1], &n.ownRecent[2], &n.ModTime}
	for _, p := range vals {
		if *p, err = d.varint(); err != nil {
			return nil, err
		}
	}
	if d.off >= len(d.buf) {
		return nil, errCorrupt
	}
	n.read = d.buf[d.off]&flagRead != 0
	d.off++
	k, err := d.uvarint()
	if err != nil || k > uint64(len(d.buf)-d.off) {
		return nil, errCorrupt
	}
	if k > 0 {
		n.Children = make([]*DirNode, 0, k)
	}
	for range k {
		c, err := d.node(depth + 1)
		if err != nil {
			return nil, err
		}
		n.Children = append(n.Children, c)
	}
	return n, nil
}

// StoppedError is returned when a scan is cancelled (e.g. Ctrl-C) before it
// completes. Saved reports whether its progress was saved to continue later.
type StoppedError struct {
	Saved   bool
	Files   int64
	Pending int64
}

func (e *StoppedError) Error() string {
	if e.Saved {
		return fmt.Sprintf("scan stopped after %d files; progress saved", e.Files)
	}
	return "scan stopped"
}
