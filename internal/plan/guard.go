package plan

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Guard rejects paths that must never be modified, regardless of who
// proposed the change.
type Guard struct {
	// exact paths that are protected along with all their ancestors.
	exact []string
	// trees that are protected in their entirety.
	trees []string
	// labels names some trees (e.g. "Claude Code sessions") for messages.
	labels map[string]string
}

// NewGuard builds a guard from OS defaults plus extra user-configured paths.
// extraTrees are protected in their entirety.
func NewGuard(extraTrees ...string) *Guard {
	g := &Guard{}
	home, _ := os.UserHomeDir()
	if home != "" {
		g.exact = append(g.exact, home)
		// Common top-level user folders are fine to act *inside*, but never as a whole.
		for _, d := range []string{"Desktop", "Documents", "Downloads", "Pictures", "Music", "Videos", "Movies", "OneDrive", ".ssh", ".gnupg"} {
			g.exact = append(g.exact, filepath.Join(home, d))
		}
		// Credentials are never touched.
		g.trees = append(g.trees, filepath.Join(home, ".ssh"), filepath.Join(home, ".gnupg"))
	}
	switch runtime.GOOS {
	case "windows":
		sys := os.Getenv("SystemRoot")
		if sys == "" {
			sys = `C:\Windows`
		}
		g.trees = append(g.trees, sys)
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "ProgramData"} {
			if v := os.Getenv(env); v != "" {
				g.trees = append(g.trees, v)
			}
		}
		if v := os.Getenv("SystemDrive"); v != "" {
			g.exact = append(g.exact, v+`\`, filepath.Join(v+`\`, "Users"))
		}
	case "darwin":
		g.trees = append(g.trees, "/System", "/bin", "/sbin", "/usr", "/etc", "/private/etc", "/Library/Apple", "/Applications")
		g.exact = append(g.exact, "/Users", "/Volumes", "/Library", "/private", "/private/var")
	default:
		g.trees = append(g.trees, "/bin", "/sbin", "/usr", "/etc", "/boot", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/sys", "/dev", "/run", "/snap")
		g.exact = append(g.exact, "/home", "/root", "/var", "/opt", "/srv", "/mnt", "/media", "/tmp", "/var/tmp")
	}
	if home != "" {
		// App data folders are fine to act inside, never as a whole.
		g.exact = append(g.exact, filepath.Join(home, "AppData"), filepath.Join(home, "AppData", "Local"),
			filepath.Join(home, "AppData", "Roaming"), filepath.Join(home, "Library"), filepath.Join(home, ".config"),
			filepath.Join(home, ".local"), filepath.Join(home, ".local", "share"))
	}
	for _, t := range extraTrees {
		if t = strings.TrimSpace(t); t != "" {
			g.trees = append(g.trees, expandHome(t, home))
		}
	}
	g.exact = withResolved(g.exact)
	g.trees = withResolved(g.trees)
	return g
}

// withResolved appends the OS-resolved form of each entry (symlinked or
// junctioned parents, /tmp -> /private/tmp on macOS) so either spelling matches.
func withResolved(paths []string) []string {
	out := append([]string(nil), paths...)
	for _, p := range paths {
		if p == "" {
			continue
		}
		if r := resolveLoose(p); !samePath(r, p) {
			out = append(out, r)
		}
	}
	return out
}

// resolveLoose resolves path through the OS like realPath, but also works for
// paths that don't exist yet: the deepest existing ancestor is resolved and
// the rest appended. A protection for a folder that appears later (such as a
// scratchpad) must still match its canonical spelling.
func resolveLoose(path string) string {
	p := filepath.Clean(path)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	var rest []string
	for cur := p; ; {
		if r, err := realPath(cur); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return r
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

// Canonical returns path with its parent folders resolved by the OS
// (junctions, symlinked folders, 8.3 short names and letter case on Windows),
// keeping the final element as given so a link itself is acted on, not its
// target. It falls back to the cleaned absolute path.
func Canonical(path string) string {
	p := filepath.Clean(path)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	dir, base := filepath.Split(p)
	if base == "" {
		return p
	}
	if r, err := realPath(dir); err == nil {
		p = filepath.Join(r, base)
	}
	if info, err := os.Lstat(p); err == nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		// Not a link: resolving it fully only expands a short name or fixes case.
		if r, err := realPath(p); err == nil {
			p = r
		}
	}
	return p
}

// aliases lists the spellings of path the guard must check: as given and
// canonical.
func aliases(path string) []string {
	p := filepath.Clean(path)
	c := Canonical(p)
	if samePath(c, p) {
		return []string{p}
	}
	return []string{p, c}
}

// ProtectTree adds a directory tree to the guard (e.g. dscowboy's own state dir).
func (g *Guard) ProtectTree(dir string) {
	g.trees = append(g.trees, withResolved([]string{filepath.Clean(dir)})...)
}

// ProtectNamed adds a file or directory tree with a human-readable label that
// is shown when a cleanup keeps it.
func (g *Guard) ProtectNamed(path, label string) {
	forms := withResolved([]string{filepath.Clean(path)})
	g.trees = append(g.trees, forms...)
	if g.labels == nil {
		g.labels = map[string]string{}
	}
	for _, p := range forms {
		g.labels[p] = label
	}
}

// With returns a copy of g that also keeps the trees given, unlabelled. A
// nil g yields a guard that keeps only those trees.
func (g *Guard) With(trees ...string) *Guard {
	out := &Guard{}
	if g != nil {
		out.exact = g.exact
		out.trees = append(out.trees, g.trees...)
		out.labels = g.labels
	}
	var clean []string
	for _, t := range trees {
		if t != "" {
			clean = append(clean, filepath.Clean(t))
		}
	}
	out.trees = append(out.trees, withResolved(clean)...)
	return out
}

// Covered reports whether path is itself protected (equal to or inside a
// protected tree). A clear skips covered entries.
func (g *Guard) Covered(path string) bool {
	if g == nil {
		return false
	}
	p := filepath.Clean(path)
	for _, t := range g.trees {
		if t != "" && (samePath(p, t) || isWithin(p, t)) {
			return true
		}
	}
	return false
}

// Shelters reports whether a protected tree lies strictly inside dir. A clear
// descends into such a directory instead of removing it whole.
func (g *Guard) Shelters(dir string) bool {
	if g == nil {
		return false
	}
	p := filepath.Clean(dir)
	for _, t := range g.trees {
		if t != "" && isWithin(t, p) {
			return true
		}
	}
	return false
}

// KeptWithin returns the labels of named protected items that exist inside
// dir, for notes such as "keeps Claude Code scratchpad".
func (g *Guard) KeptWithin(dir string) []string {
	if g == nil {
		return nil
	}
	p := filepath.Clean(dir)
	seen := map[string]bool{}
	var out []string
	for _, t := range g.trees {
		label := g.labels[t]
		if label == "" || seen[label] || !isWithin(t, p) {
			continue
		}
		if _, err := os.Lstat(t); err != nil {
			continue
		}
		seen[label] = true
		out = append(out, label)
	}
	return out
}

// Label returns the label of the named protected item covering path, if any.
func (g *Guard) Label(path string) string {
	if g == nil {
		return ""
	}
	p := filepath.Clean(path)
	for t, label := range g.labels {
		if samePath(p, t) || isWithin(p, t) || isWithin(t, p) {
			return label
		}
	}
	return ""
}

// Check returns an error if path must not be modified. Every spelling of the
// path is checked, so a junction or short name can't reach a protected place.
func (g *Guard) Check(path string) error {
	for _, p := range aliases(path) {
		if err := g.check(p); err != nil {
			return err
		}
	}
	return nil
}

func (g *Guard) check(p string) error {
	if isRoot(p) {
		return fmt.Errorf("refusing to touch a filesystem root: %s", p)
	}
	for _, t := range g.trees {
		if t == "" {
			continue
		}
		if samePath(p, t) || isWithin(p, t) {
			return fmt.Errorf("refusing to touch protected location %s", t)
		}
		if isWithin(t, p) {
			return fmt.Errorf("refusing: %s contains protected location %s", p, t)
		}
	}
	for _, e := range g.exact {
		if e == "" {
			continue
		}
		if samePath(p, e) {
			return fmt.Errorf("refusing to remove %s as a whole; choose items inside it", p)
		}
		if isWithin(e, p) {
			return fmt.Errorf("refusing: %s contains protected location %s", p, e)
		}
	}
	return nil
}

// CheckContents returns an error if the contents of dir must not be cleared.
// Temporary directories may be cleared even though they cannot be removed.
// Protected trees inside dir do not block a clear: the clear skips them (see
// Covered and Shelters).
func (g *Guard) CheckContents(dir string) error {
	all := aliases(dir)
	// A clear acts on what the folder resolves to, link or not.
	if r, err := realPath(dir); err == nil {
		all = append(all, r)
	}
	for _, p := range all {
		if err := g.checkContents(p); err != nil {
			return err
		}
	}
	return nil
}

func (g *Guard) checkContents(p string) error {
	if isRoot(p) {
		return fmt.Errorf("refusing to touch a filesystem root: %s", p)
	}
	for _, t := range g.trees {
		if t != "" && (samePath(p, t) || isWithin(p, t)) {
			return fmt.Errorf("refusing to touch protected location %s", t)
		}
	}
	for _, t := range tempDirs() {
		if samePath(p, t) {
			return nil
		}
	}
	for _, e := range g.exact {
		if e == "" {
			continue
		}
		if samePath(p, e) {
			return fmt.Errorf("refusing to clear %s as a whole; choose items inside it", p)
		}
		if isWithin(e, p) {
			return fmt.Errorf("refusing: %s contains protected location %s", p, e)
		}
	}
	return nil
}

func tempDirs() []string {
	out := []string{filepath.Clean(os.TempDir())}
	if runtime.GOOS != "windows" {
		out = append(out, "/tmp", "/var/tmp")
	}
	return out
}

func isRoot(p string) bool {
	return filepath.Dir(p) == p
}

// isWithin reports whether child is strictly inside parent.
func isWithin(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil || rel == "." {
		return false
	}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		// filepath.Rel is case-sensitive; retry case-folded.
		if strings.HasPrefix(rel, "..") {
			rel2, err2 := filepath.Rel(strings.ToLower(parent), strings.ToLower(child))
			if err2 == nil {
				rel = rel2
			}
		}
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func expandHome(p, home string) string {
	if home != "" && (p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`)) {
		return filepath.Join(home, p[1:])
	}
	return p
}
