//go:build !windows && !linux

package disk

// macOS and the BSDs don't expose this simply; Macs have used SSDs for years.
func seekPenalty(string) (bool, bool) { return false, false }
