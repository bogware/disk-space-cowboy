//go:build !windows && !darwin

package trash

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const osTrashName = "Trash"

// trash implements the freedesktop.org Trash specification: the home trash
// for items on the home filesystem, $topdir/.Trash-$uid otherwise.
func trash(path string) (Record, error) {
	dir, err := trashDirFor(path)
	if err != nil {
		return Record{}, err
	}
	filesDir := filepath.Join(dir, "files")
	infoDir := filepath.Join(dir, "info")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return Record{}, err
	}
	if err := os.MkdirAll(infoDir, 0o700); err != nil {
		return Record{}, err
	}

	base := filepath.Base(path)
	info := "[Trash Info]\nPath=" + escapePath(path) + "\nDeletionDate=" +
		time.Now().Format("2006-01-02T15:04:05") + "\n"
	for i := 1; i < 10000; i++ {
		name := base
		if i > 1 {
			name = base + "." + strconv.Itoa(i)
		}
		infoPath := filepath.Join(infoDir, name+".trashinfo")
		// Reserve the name atomically by creating the .trashinfo exclusively.
		f, err := os.OpenFile(infoPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return Record{}, err
		}
		_, werr := f.WriteString(info)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			os.Remove(infoPath)
			return Record{}, fmt.Errorf("write trashinfo: %v %v", werr, cerr)
		}
		dest := filepath.Join(filesDir, name)
		if _, err := os.Lstat(dest); err == nil {
			os.Remove(infoPath)
			continue
		}
		if err := os.Rename(path, dest); err != nil {
			os.Remove(infoPath)
			return Record{}, fmt.Errorf("move %s to trash: %w", path, err)
		}
		return Record{Original: path, TrashedPath: dest, MetaPath: infoPath, Method: "xdg"}, nil
	}
	return Record{}, fmt.Errorf("trash: too many items named %s", base)
}

func escapePath(p string) string {
	return (&url.URL{Path: p}).EscapedPath()
}

func homeTrashDir() (string, error) {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "Trash"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "Trash"), nil
}

func trashDirFor(path string) (string, error) {
	home, err := homeTrashDir()
	if err != nil {
		return "", err
	}
	pdev, err := devOf(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	// Compare against the nearest existing ancestor of the home trash.
	probe := home
	for {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	if hdev, err := devOf(probe); err == nil && hdev == pdev {
		return home, nil
	}
	top, err := mountTop(path, pdev)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(top, ".Trash-"+strconv.Itoa(os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("%w: cannot create %s: %v", ErrUnsupported, dir, err)
	}
	return dir, nil
}

func devOf(p string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(p, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil //nolint:unconvert
}

// mountTop walks up from path to the topmost directory on the same device.
func mountTop(path string, dev uint64) (string, error) {
	cur := filepath.Dir(path)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur, nil
		}
		pd, err := devOf(parent)
		if err != nil || pd != dev {
			return cur, nil
		}
		cur = parent
	}
}

// Usage reports the size of the home trash.
func Usage() (int64, int64, error) {
	d, err := homeTrashDir()
	if err != nil {
		return 0, 0, err
	}
	return dirUsage(filepath.Join(d, "files"))
}

// Empty permanently deletes everything in the home trash.
func Empty() error {
	d, err := homeTrashDir()
	if err != nil {
		return err
	}
	for _, sub := range []string{"files", "info", "expunged"} {
		entries, err := os.ReadDir(filepath.Join(d, sub))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(d, sub, e.Name())); err != nil {
				return err
			}
		}
	}
	// directorysizes cache is now stale.
	_ = os.Remove(filepath.Join(d, "directorysizes"))
	return nil
}
