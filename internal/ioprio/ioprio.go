// Package ioprio lowers the disk priority of the running process, so a long
// read-only job such as a scan yields to everything else using the disk.
package ioprio

// Background lowers this process's I/O priority until the returned function
// is called. It does nothing where the OS offers no way to do it without
// extra privileges; ok reports whether the priority was lowered.
func Background() (restore func(), ok bool) { return background() }
