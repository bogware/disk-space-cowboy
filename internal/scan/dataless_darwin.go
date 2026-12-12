//go:build darwin

package scan

import "syscall"

// sfDataless is SF_DATALESS from <sys/stat.h>: the file's content lives in
// the cloud and is fetched on access.
const sfDataless = 0x40000000

func dataless(st *syscall.Stat_t) bool { return st.Flags&sfDataless != 0 }
