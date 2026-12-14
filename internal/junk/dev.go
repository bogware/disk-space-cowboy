package junk

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/scan"
)

// artifactRule recognizes a build/dependency directory by name and, when
// markers are given, by a sibling file that proves what kind of project it is.
type artifactRule struct {
	name    string
	markers []string // sibling files (glob patterns); empty = always matches
	inside  string   // a file that must exist inside the dir instead of a sibling
	// ageMarkers date the project when markers don't (rules matched by
	// inside); the newest one is when the project was last worked on.
	ageMarkers []string
	label      string
	safety     string
	note       string
}

var artifactRules = []artifactRule{
	{name: "node_modules", markers: []string{"package.json"}, label: "node_modules", safety: Safe, note: "restore with npm/yarn/pnpm install"},
	{name: "target", markers: []string{"Cargo.toml"}, label: "Rust target/", safety: Safe, note: "rebuilt by cargo"},
	{name: "__pycache__", label: "Python bytecode cache", safety: Safe, note: "regenerated automatically"},
	{name: ".pytest_cache", label: "pytest cache", safety: Safe},
	{name: ".mypy_cache", label: "mypy cache", safety: Safe},
	{name: ".ruff_cache", label: "ruff cache", safety: Safe},
	{name: ".tox", markers: []string{"tox.ini", "pyproject.toml", "setup.cfg"}, label: "tox environments", safety: Safe},
	{name: ".venv", inside: "pyvenv.cfg", ageMarkers: pythonProjectFiles, label: "Python virtualenv", safety: Review, note: "recreate and reinstall dependencies"},
	{name: "venv", inside: "pyvenv.cfg", ageMarkers: pythonProjectFiles, label: "Python virtualenv", safety: Review, note: "recreate and reinstall dependencies"},
	{name: "bin", markers: []string{"*.csproj", "*.fsproj", "*.vbproj"}, label: ".NET bin/", safety: Safe, note: "rebuilt by dotnet build"},
	{name: "obj", markers: []string{"*.csproj", "*.fsproj", "*.vbproj"}, label: ".NET obj/", safety: Safe, note: "rebuilt by dotnet build"},
	{name: ".next", markers: []string{"package.json"}, label: "Next.js build", safety: Safe},
	{name: ".nuxt", markers: []string{"package.json"}, label: "Nuxt build", safety: Safe},
	{name: ".turbo", markers: []string{"package.json", "turbo.json"}, label: "Turborepo cache", safety: Safe},
	{name: ".parcel-cache", markers: []string{"package.json"}, label: "Parcel cache", safety: Safe},
	{name: ".svelte-kit", markers: []string{"package.json"}, label: "SvelteKit build", safety: Safe},
	{name: ".angular", markers: []string{"angular.json"}, label: "Angular cache", safety: Safe},
	{name: ".gradle", markers: []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"}, label: "Gradle project cache", safety: Safe},
	{name: "build", markers: []string{"build.gradle", "build.gradle.kts"}, label: "Gradle build/", safety: Safe, note: "rebuilt by gradle"},
	{name: ".dart_tool", markers: []string{"pubspec.yaml"}, label: "Dart tool cache", safety: Safe},
	{name: "_build", markers: []string{"mix.exs"}, label: "Elixir _build", safety: Safe},
	{name: ".zig-cache", markers: []string{"build.zig"}, label: "Zig cache", safety: Safe},
	{name: "zig-cache", markers: []string{"build.zig"}, label: "Zig cache", safety: Safe},
	{name: ".terraform", markers: []string{"*.tf"}, label: "Terraform providers", safety: Review, note: "re-downloaded by terraform init"},
}

// pythonProjectFiles change when a Python project's code or dependencies do.
var pythonProjectFiles = []string{"pyproject.toml", "requirements*.txt", "setup.py", "setup.cfg",
	"Pipfile", "Pipfile.lock", "uv.lock", "poetry.lock", "*.py"}

const minArtifactSize = 512 << 10

func matchArtifact(dir, name string) *artifactRule {
	for i := range artifactRules {
		r := &artifactRules[i]
		if r.name != name {
			continue
		}
		if r.inside != "" {
			if _, err := os.Stat(filepath.Join(dir, name, r.inside)); err != nil {
				continue
			}
			return r
		}
		if len(r.markers) == 0 {
			return r
		}
		for _, m := range r.markers {
			if matches, _ := filepath.Glob(filepath.Join(dir, m)); len(matches) > 0 {
				return r
			}
		}
	}
	return nil
}

// projectAge returns the newest modification time among the project's
// marker files, as a proxy for when the project was last worked on.
func projectAge(dir string, r *artifactRule) time.Time {
	var newest time.Time
	markers := r.markers
	if len(markers) == 0 {
		markers = r.ageMarkers
	}
	for _, m := range markers {
		matches, _ := filepath.Glob(filepath.Join(dir, m))
		for _, f := range matches {
			if info, err := os.Stat(f); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
	}
	return newest
}

func findDevArtifacts(c *Context) ([]Finding, error) {
	type hit struct {
		path string
		rule *artifactRule
		age  time.Time
	}
	var hits []hit
	seenHit := map[string]bool{}
	// consider records p if it is a build artifact and reports whether the
	// search must not descend into it.
	consider := func(p, name string) (skip bool) {
		if c.Progress != nil {
			c.Progress.Dirs.Add(1)
		}
		// Never reach into app bundles: deleting caches inside a signed
		// .app breaks its code signature.
		if strings.HasSuffix(strings.ToLower(name), ".app") || strings.HasSuffix(strings.ToLower(name), ".framework") {
			return true
		}
		if r := matchArtifact(filepath.Dir(p), name); r != nil {
			if !isDir(p) { // gone since a saved scan
				return true
			}
			if !seenHit[strings.ToLower(p)] { // overlapping --root values
				seenHit[strings.ToLower(p)] = true
				hits = append(hits, hit{p, r, projectAge(filepath.Dir(p), r)})
			}
			return true
		}
		return name == ".git" || name == ".hg" || name == ".svn" || name == "$RECYCLE.BIN"
	}
	for _, root := range c.Roots {
		root, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if c.SavedScan != nil {
			if saved := c.SavedScan(root); saved != nil {
				if node := saved.Find(root); node != nil {
					c.note("Build artifacts under %s were located with the saved scan of %s from %s; sizes are measured now. Add --fresh to search the disk instead.",
						root, saved.Root, saved.ScannedAt.Local().Format("Jan 2 15:04"))
					walkSaved(c, root, node, consider)
					continue
				}
			}
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if c.Ctx.Err() != nil {
				return c.Ctx.Err()
			}
			if !d.IsDir() || p == root {
				return nil
			}
			if scan.SkipEntry(p, d) || consider(p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		})
	}

	out := make([]Finding, len(hits))
	const activeProjectDays = 14
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, h := range hits {
		wg.Add(1)
		go func(i int, h hit) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			note := h.rule.note
			safety := h.rule.safety
			if !h.age.IsZero() {
				days := int(time.Since(h.age).Hours() / 24)
				if note != "" {
					note += "; "
				}
				if days < activeProjectDays {
					// Rebuilding costs the person time right now.
					safety = Review
					note += "project in active use"
				} else {
					note += "project untouched for " + strconv.Itoa(days) + " days"
				}
			}
			out[i] = Finding{Name: h.rule.label, Path: h.path, Kind: plan.KindDelete,
				Size: plan.DirSize(h.path), Safety: safety, Note: strings.TrimSpace(note)}
		}(i, h)
	}
	wg.Wait()
	kept := out[:0]
	for _, f := range out {
		if f.Size >= minArtifactSize {
			kept = append(kept, f)
		}
	}
	return kept, c.Ctx.Err()
}

// walkSaved visits the folders below node, a saved scan's view of dir. Only
// folders that still exist are considered, so a stale scan can miss new build
// output but never reports something that is gone.
func walkSaved(c *Context, dir string, node *scan.DirNode, consider func(p, name string) bool) {
	for _, child := range node.Children {
		if c.Ctx.Err() != nil {
			return
		}
		p := filepath.Join(dir, child.Name)
		if consider(p, child.Name) {
			continue
		}
		walkSaved(c, p, child, consider)
	}
}
