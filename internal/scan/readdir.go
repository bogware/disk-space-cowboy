package scan

import (
	"os"
	"path/filepath"
	"time"
)

// dirEntry is what the scanner needs to know about one entry of a folder.
type dirEntry struct {
	name  string
	dir   bool
	skip  bool // link, junction, mount point or special file: never followed or counted
	cloud bool // online-only placeholder: uses no local space
	size  int64
	mod   time.Time
	// id identifies the file's storage. When linked is set the same storage
	// may appear under other names (hard links) and is counted only once.
	id     [2]uint64
	linked bool
	dev    uint64 // device of a folder, when devOK (for OneFileSystem)
	devOK  bool
	err    error // the entry could not be read
}

// readDirGeneric lists dir with os.ReadDir. needDev asks for the device of
// each folder.
func readDirGeneric(dir string, needDev bool) ([]dirEntry, error) {
	ents, err := os.ReadDir(dir) // may return partial results with an error
	out := make([]dirEntry, 0, len(ents))
	for _, e := range ents {
		de := dirEntry{name: e.Name()}
		switch {
		case SkipEntry(filepath.Join(dir, e.Name()), e):
			de.skip = true
		case e.IsDir():
			de.dir = true
			if needDev {
				if info, err := e.Info(); err == nil {
					de.dev, de.devOK = deviceID(info)
				}
			}
		default:
			info, err := e.Info()
			if err != nil {
				de.err = err
				break
			}
			de.size, de.mod, de.cloud = diskSize(info), info.ModTime(), CloudOnly(info)
			if id, nlink, ok := inodeID(info); ok && nlink > 1 {
				de.id, de.linked = id, true
			}
		}
		out = append(out, de)
	}
	return out, err
}
