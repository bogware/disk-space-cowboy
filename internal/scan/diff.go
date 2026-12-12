package scan

import (
	"path/filepath"
	"sort"
	"time"
)

// Change is one folder that grew or shrank between two scans.
type Change struct {
	Path   string `json:"path"`
	Delta  int64  `json:"delta"`
	Before int64  `json:"before"`
	After  int64  `json:"after"`
	// New: the folder did not exist before. Gone: it no longer exists.
	New  bool `json:"new,omitempty"`
	Gone bool `json:"gone,omitempty"`
	// Rest: the change is spread over files and small folders directly
	// inside Path, after the larger changes listed separately.
	Rest bool `json:"rest,omitempty"`
	// WasSmall / NowSmall: the folder was (is) below SnapshotMinSize, too
	// small to record, so Before (After) is only known to be under that.
	WasSmall bool `json:"was_small,omitempty"`
	NowSmall bool `json:"now_small,omitempty"`
}

// Diff compares an earlier snapshot of a folder with a current one.
type Diff struct {
	Root   string    `json:"root"`
	Since  time.Time `json:"since"`
	Now    time.Time `json:"now"`
	Before int64     `json:"before"`
	After  int64     `json:"after"`
	Delta  int64     `json:"delta"`
	// Grown and Shrunk are the gross totals behind Delta.
	Grown  int64    `json:"grown"`
	Shrunk int64    `json:"shrunk"`
	Min    int64    `json:"min_change"`
	Grew   []Change `json:"grew"`
	Shrank []Change `json:"shrank"`
	// Unreadable is set when either scan could not read some items, so
	// part of a change may only be a difference in what was readable.
	Unreadable bool `json:"unreadable,omitempty"`
}

// Compare diffs base (earlier) against cur. Changes smaller than min are not
// listed; min <= 0 picks 1% of the larger gross change, at least 1 MiB.
// At most limit changes are listed each way (limit <= 0: 20).
func Compare(base, cur *Snapshot, min int64, limit int) *Diff {
	d := &Diff{Root: cur.Root, Since: base.Time, Now: cur.Time, Before: base.Tree.Size, After: cur.Tree.Size,
		Unreadable: base.Errors > 0 || cur.Errors > 0}
	d.Delta = d.After - d.Before
	d.Grown = gross(base.Tree, cur.Tree)
	d.Shrunk = gross(cur.Tree, base.Tree)
	if min <= 0 {
		min = max(int64(SnapshotMinSize), max(d.Grown, d.Shrunk)/100)
	}
	if limit <= 0 {
		limit = 20
	}
	d.Min = min
	d.Grew = hotspots(base.Tree, cur.Tree, cur.Root, min, false)
	d.Shrank = hotspots(cur.Tree, base.Tree, cur.Root, min, true)
	for _, list := range []*[]Change{&d.Grew, &d.Shrank} {
		sort.SliceStable(*list, func(i, j int) bool { return (*list)[i].Delta > (*list)[j].Delta })
		if len(*list) > limit {
			*list = (*list)[:limit]
		}
	}
	for i := range d.Shrank {
		d.Shrank[i].Delta = -d.Shrank[i].Delta
	}
	return d
}

// own is the size of a node not accounted for by its recorded children.
func own(n *SnapNode) int64 {
	if n == nil {
		return 0
	}
	s := n.Size
	for _, k := range n.Kids {
		s -= k.Size
	}
	return s
}

// gross is the total growth from a to b: the sum of every positive change
// in the tree, so growth in one folder is not hidden by shrinking in
// another. A folder missing from a counts from zero.
func gross(a, b *SnapNode) int64 {
	if b == nil {
		return 0
	}
	if a == nil {
		return b.Size
	}
	g := max(0, own(b)-own(a))
	for _, bk := range b.Kids {
		g += gross(a.child(bk.Name), bk)
	}
	// Children recorded only in a are inside own(b) now; their shrinking is
	// counted by the reverse pass, and any growth is in own(b).
	return g
}

// hotspots lists where b grew relative to a. Folders new in b are reported
// whole; otherwise it descends into children that grew by at least min and
// reports what is left over as a Rest change. invert labels the result for
// the shrinking pass (a and b swapped: new means gone).
func hotspots(a, b *SnapNode, path string, min int64, invert bool) []Change {
	g := gross(a, b)
	if g < min {
		return nil
	}
	if a == nil {
		c := Change{Path: path, Delta: b.Size}
		if invert {
			c.Gone, c.Before = true, b.Size
		} else {
			c.New, c.After = true, b.Size
		}
		return []Change{c}
	}
	var out []Change
	var covered int64
	for _, bk := range b.Kids {
		ak := a.child(bk.Name)
		kg := gross(ak, bk)
		if kg < min {
			continue
		}
		if ak == nil && a.Trunc {
			// It may have existed before, too small to record:
			// report it as grown, not as new.
			c := Change{Path: filepath.Join(path, bk.Name), Delta: kg, After: bk.Size, WasSmall: true}
			if invert {
				c = Change{Path: c.Path, Delta: kg, Before: bk.Size, NowSmall: true}
			}
			out = append(out, c)
			covered += kg
			continue
		}
		out = append(out, hotspots(ak, bk, filepath.Join(path, bk.Name), min, invert)...)
		covered += kg
	}
	if rest := g - covered; rest >= min {
		c := Change{Path: path, Delta: rest, Before: a.Size, After: b.Size}
		if invert {
			c.Before, c.After = b.Size, a.Size
		}
		c.Rest = covered > 0
		out = append(out, c)
	}
	return out
}
