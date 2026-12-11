package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/bogware/disk-space-cowboy/internal/config"
)

// Redactor applies a provider's privacy level to everything sent to a model
// and maps model-supplied references back to real paths.
//
//	full:     nothing is changed.
//	standard: the home directory becomes "~" and the username "<user>".
//	strict:   every non-root path becomes an opaque handle like @p12[.mp4].
type Redactor struct {
	Level string
	home  string
	user  string

	mu    sync.Mutex
	ids   map[string]int
	Paths []string `json:"paths"` // handle n refers to Paths[n-1]
}

// NewRedactor builds a redactor for level.
func NewRedactor(level string) *Redactor {
	r := &Redactor{Level: level, ids: map[string]int{}}
	r.home, _ = os.UserHomeDir()
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexAny(name, `\/`); i >= 0 {
			name = name[i+1:]
		}
		r.user = name
	}
	if r.user == "" && r.home != "" {
		r.user = filepath.Base(r.home)
	}
	return r
}

// Restore reloads strict-mode handles (e.g. from a saved session).
func (r *Redactor) Restore(paths []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Paths = append([]string(nil), paths...)
	r.ids = map[string]int{}
	for i, p := range r.Paths {
		r.ids[p] = i + 1
	}
}

var handleHints = map[string]bool{
	"node_modules": true, "target": true, "__pycache__": true, ".cache": true, "cache": true, "Cache": true,
	"Caches": true, "Temp": true, "tmp": true, "temp": true, "Downloads": true, "Documents": true, "Desktop": true,
	"Pictures": true, "Videos": true, "Movies": true, "Music": true, "Library": true, "AppData": true, "Local": true,
	"Roaming": true, "build": true, "dist": true, ".venv": true, "venv": true, "bin": true, "obj": true,
	".gradle": true, ".m2": true, ".npm": true, ".cargo": true, "Trash": true, ".Trash": true, "Logs": true,
}

func samePrefix(p, prefix string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.HasPrefix(strings.ToLower(p), strings.ToLower(prefix))
	}
	return strings.HasPrefix(p, prefix)
}

// Path redacts one absolute path.
func (r *Redactor) Path(p string) string {
	switch r.Level {
	case config.PrivacyFull:
		return p
	case config.PrivacyStrict:
		if filepath.Dir(p) == p { // a filesystem root is not identifying
			return p
		}
		r.mu.Lock()
		id, ok := r.ids[p]
		if !ok {
			r.Paths = append(r.Paths, p)
			id = len(r.Paths)
			r.ids[p] = id
		}
		r.mu.Unlock()
		base := filepath.Base(p)
		hint := strings.ToLower(filepath.Ext(base))
		if handleHints[base] {
			hint = base
		}
		if hint == "" {
			return "@p" + strconv.Itoa(id)
		}
		return fmt.Sprintf("@p%d[%s]", id, hint)
	default:
		if r.home != "" && samePrefix(p, r.home) && (len(p) == len(r.home) || os.IsPathSeparator(p[len(r.home)])) {
			p = "~" + p[len(r.home):]
		}
		return r.Text(p)
	}
}

// Text redacts free text: the home directory and username are masked at
// standard and strict levels. (Strict cannot find arbitrary paths in prose;
// tool output is redacted structurally instead.)
func (r *Redactor) Text(s string) string {
	if r.Level == config.PrivacyFull || s == "" {
		return s
	}
	if r.home != "" {
		s = replaceFold(s, r.home, "~")
		s = replaceFold(s, filepath.ToSlash(r.home), "~")
	}
	if len(r.user) >= 3 {
		s = replaceFold(s, r.user, "<user>")
	}
	return s
}

func replaceFold(s, old, repl string) string {
	if old == "" {
		return s
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(old))
	return re.ReplaceAllLiteralString(s, repl)
}

var handleRe = regexp.MustCompile(`@p(\d+)(\[[^\]]*\])?`)

// Resolve maps a model-supplied path or handle back to a real path.
func (r *Redactor) Resolve(s string) string {
	s = strings.TrimSpace(s)
	if m := handleRe.FindStringSubmatch(s); m != nil && m[0] == s {
		n, _ := strconv.Atoi(m[1])
		r.mu.Lock()
		defer r.mu.Unlock()
		if n >= 1 && n <= len(r.Paths) {
			return r.Paths[n-1]
		}
		return s
	}
	if r.user != "" {
		s = strings.ReplaceAll(s, "<user>", r.user)
	}
	if r.home != "" && (s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`)) {
		s = filepath.Join(r.home, s[1:])
	}
	return s
}

// Reveal replaces handles in model output with real paths for display.
func (r *Redactor) Reveal(s string) string {
	if r.Level != config.PrivacyStrict {
		return s
	}
	return handleRe.ReplaceAllStringFunc(s, func(h string) string {
		return r.Resolve(h)
	})
}

// JSON marshals v and redacts every string in it: absolute paths through
// Path, everything else through Text.
func (r *Redactor) JSON(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	if r.Level == config.PrivacyFull {
		return string(data), nil
	}
	var generic any
	if err := json.Unmarshal(data, &generic); err != nil {
		return "", err
	}
	out, err := json.Marshal(r.walk(generic))
	return string(out), err
}

func (r *Redactor) walk(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = r.walk(x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = r.walk(x)
		}
		return t
	case string:
		if looksLikePath(t) {
			return r.Path(t)
		}
		return r.Text(t)
	default:
		return v
	}
}

func looksLikePath(s string) bool {
	if strings.ContainsAny(s, "\n") || len(s) < 2 {
		return false
	}
	return filepath.IsAbs(s) || (len(s) > 2 && s[1] == ':' && (s[2] == '\\' || s[2] == '/'))
}
