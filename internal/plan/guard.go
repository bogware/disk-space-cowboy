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
	for _, t := range extraTrees {
		if t = strings.TrimSpace(t); t != "" {
			g.trees = append(g.trees, expandHome(t, home))
		}
	}
	return g
}

// ProtectTree adds a directory tree to the guard (e.g. dscowboy's own state dir).
func (g *Guard) ProtectTree(dir string) { g.trees = append(g.trees, dir) }

// Check returns an error if path must not be modified.
func (g *Guard) Check(path string) error {
	p := filepath.Clean(path)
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
func (g *Guard) CheckContents(dir string) error {
	p := filepath.Clean(dir)
	err := g.Check(p)
	if err == nil {
		return nil
	}
	for _, t := range tempDirs() {
		if samePath(p, t) {
			// Still refuse if a protected tree lives inside.
			for _, tr := range g.trees {
				if isWithin(tr, p) || samePath(tr, p) || isWithin(p, tr) {
					return err
				}
			}
			return nil
		}
	}
	return err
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
