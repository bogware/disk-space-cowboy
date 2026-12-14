//go:build linux

package disk

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func seekPenalty(path string) (bool, bool) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return false, false
	}
	dev := fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev))
	// A partition has no queue of its own; its disk is the parent directory.
	// The paths are passed to the kernel uncleaned so ".." follows the link.
	for _, p := range []string{dev + "/queue/rotational", dev + "/../queue/rotational"} {
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b)) == "1", true
		}
	}
	return false, false
}
