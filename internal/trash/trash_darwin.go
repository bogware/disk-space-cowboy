//go:build darwin

package trash

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const osTrashName = "Trash"

// trash asks Finder to move the item to the Trash, which works on every
// volume and keeps Finder's "Put Back" working. If Finder is unavailable
// (no GUI session, automation denied) it falls back to moving the item into
// ~/.Trash when it lives on the home volume.
func trash(path string) (Record, error) {
	dest, err := finderTrash(path)
	if err == nil {
		return Record{Original: path, TrashedPath: dest, Method: "finder"}, nil
	}
	dest, fbErr := moveToHomeTrash(path)
	if fbErr != nil {
		return Record{}, fmt.Errorf("move %s to Trash: %v (fallback: %v)", path, err, fbErr)
	}
	return Record{Original: path, TrashedPath: dest, Method: "home-trash"}, nil
}

func finderTrash(path string) (string, error) {
	script := []string{
		"on run argv",
		`tell application "Finder"`,
		"set t to delete (POSIX file (item 1 of argv) as alias)",
		"return POSIX path of (t as alias)",
		"end tell",
		"end run",
	}
	var args []string
	for _, l := range script {
		args = append(args, "-e", l)
	}
	args = append(args, path)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript", args...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("finder: %s", strings.TrimSpace(stderr.String()))
	}
	dest := strings.TrimRight(strings.TrimSpace(out.String()), "/")
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("finder reported success but item is still present")
	}
	return dest, nil
}

func moveToHomeTrash(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".Trash")
	base := filepath.Base(path)
	dest := filepath.Join(dir, base)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			break
		}
		ext := filepath.Ext(base)
		dest = filepath.Join(dir, fmt.Sprintf("%s %d%s", strings.TrimSuffix(base, ext), i, ext))
	}
	if err := os.Rename(path, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// Usage reports the size of ~/.Trash (best effort; may need Full Disk Access).
func Usage() (int64, int64, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, 0, err
	}
	return dirUsage(filepath.Join(home, ".Trash"))
}

// Empty permanently empties the Trash via Finder.
func Empty() error {
	out, err := exec.Command("osascript", "-e", `tell application "Finder" to empty trash`).CombinedOutput()
	if err != nil {
		return fmt.Errorf("empty trash: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
