// Package disk answers questions about the storage under a path that change
// how dscowboy should read it.
package disk

// SeekPenalty reports whether the device holding path is a spinning disk,
// where reading many files at once makes the heads jump between them and is
// far slower than reading one file after another. known is false when the
// OS cannot tell (network shares, some RAID and virtual devices, macOS).
func SeekPenalty(path string) (spinning, known bool) { return seekPenalty(path) }

// VolumeKey returns an identifier shared by paths on the same volume, or ""
// when it cannot be determined.
func VolumeKey(path string) string { return volumeKey(path) }
