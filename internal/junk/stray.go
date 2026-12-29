package junk

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
)

// minStray is the smallest cache outside its usual place worth a row.
var minStray int64 = 256 << 20

// straySig recognizes a cache by the names of the folders inside it, so it
// is found wherever it was put (HF_HOME, cache_dir=, OLLAMA_MODELS, pip
// --cache-dir ...). check confirms a match on disk; at returns the folder to
// clear, which can be a subfolder of the match.
type straySig struct {
	name, safety, note string
	match              func(f scan.Folder) bool
	check              func(dir string) bool
	at                 func(dir string) string
}

var straySigs = []straySig{
	{
		name: "Hugging Face cache", safety: Review,
		note: "downloaded models and datasets; re-downloaded when needed (`hf cache scan` lists them)",
		match: func(f scan.Folder) bool {
			return anyKid(f, func(k string) bool {
				return strings.HasPrefix(k, "models--") || strings.HasPrefix(k, "datasets--") || strings.HasPrefix(k, "spaces--")
			})
		},
		// .locks holds a models--* folder per model too, with no blobs.
		check: func(dir string) bool {
			ents, _ := os.ReadDir(dir)
			for _, e := range ents {
				if e.IsDir() && strings.Contains(e.Name(), "--") && isDir(filepath.Join(dir, e.Name(), "blobs")) {
					return true
				}
			}
			return false
		},
	},
	{
		name: "Ollama models", safety: Review,
		note:  "every downloaded model; `ollama rm` removes one at a time",
		match: func(f scan.Folder) bool { return hasKids(f, "blobs", "manifests") },
		check: func(dir string) bool { return isDir(filepath.Join(dir, "manifests", "registry.ollama.ai")) },
	},
	{
		name: "pip cache", safety: Safe, note: "wheels re-downloaded on demand",
		match: func(f scan.Folder) bool { return hasKids(f, "wheels") && (hasKids(f, "http") || hasKids(f, "http-v2")) },
	},
	{
		name: "uv cache", safety: Safe, note: "re-downloaded on demand",
		match: func(f scan.Folder) bool {
			n := 0
			for _, p := range []string{"archive-v", "wheels-v", "simple-v", "sdists-v"} {
				if anyKid(f, func(k string) bool { return strings.HasPrefix(k, p) }) {
					n++
				}
			}
			return n >= 2
		},
		check: func(dir string) bool { return exists(filepath.Join(dir, "CACHEDIR.TAG")) },
	},
	{
		name: "npm cache", safety: Safe, note: "packages re-downloaded on demand",
		match: func(f scan.Folder) bool { return hasKids(f, "_cacache") },
		check: func(dir string) bool { return isDir(filepath.Join(dir, "_cacache", "index-v5")) },
		at:    func(dir string) string { return filepath.Join(dir, "_cacache") },
	},
	{
		name: "PyTorch hub cache", safety: Review, note: "downloaded checkpoints; re-downloaded when needed",
		match: func(f scan.Folder) bool {
			return strings.EqualFold(filepath.Base(f.Path), "hub") &&
				strings.EqualFold(filepath.Base(filepath.Dir(f.Path)), "torch") && hasKids(f, "checkpoints")
		},
	},
}

func hasKids(f scan.Folder, names ...string) bool {
	for _, n := range names {
		if !anyKid(f, func(k string) bool { return strings.EqualFold(k, n) }) {
			return false
		}
	}
	return true
}

func anyKid(f scan.Folder, ok func(string) bool) bool {
	for _, k := range f.Kids {
		if ok(k) {
			return true
		}
	}
	return false
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// findStrayCaches looks through saved scans for caches outside the places
// the other detectors know. Matches come from the folder names a scan
// recorded, are confirmed on disk, and are measured now; caches the other
// detectors report are left to them.
func findStrayCaches(c *Context) ([]Finding, error) {
	if c.Records == nil {
		return nil, nil
	}
	type hit struct {
		path string
		sig  *straySig
	}
	var hits []hit
	var roots []string
	for _, st := range c.Records() {
		roots = append(roots, st.Root)
		err := st.Folders(func(f scan.Folder) bool {
			if f.Size < minStray {
				return c.Ctx.Err() == nil
			}
			for i := range straySigs {
				s := &straySigs[i]
				if s.match(f) {
					hits = append(hits, hit{f.Path, s})
					break
				}
			}
			return c.Ctx.Err() == nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err := c.Ctx.Err(); err != nil {
		return nil, err
	}
	var out []Finding
	for _, h := range hits {
		if !isDir(h.path) || (h.sig.check != nil && !h.sig.check(h.path)) {
			continue
		}
		p := h.path
		if h.sig.at != nil {
			p = h.sig.at(p)
		}
		if nestedIn(p, out) {
			continue
		}
		size := plan.ClearableSize(p, 0)
		if size < minStray {
			continue
		}
		out = append(out, Finding{Name: h.sig.name, Path: filepath.Clean(p), Kind: plan.KindClear,
			Size: size, Safety: h.sig.safety, Note: h.sig.note})
	}
	if len(roots) > 0 {
		c.note("Caches in other places were looked for in saved scans of %s; scan another drive to search it too.", strings.Join(roots, ", "))
	}
	return out, nil
}

// nestedIn reports whether p is inside, or holds, a finding's path.
func nestedIn(p string, fs []Finding) bool {
	for _, f := range fs {
		if Within(p, f.Path) || Within(f.Path, p) {
			return true
		}
	}
	return false
}
