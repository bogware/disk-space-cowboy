// Command dscowboy is Disk Space Cowboy: a CLI and terminal chat assistant
// that finds wasted space and helps you fix it safely.
package main

import (
	"os"

	"github.com/bogware/disk-space-cowboy/internal/cli"
)

// Set by the release build (-ldflags "-X main.version=...").
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	cli.Version, cli.Commit, cli.Date = version, commit, date
	os.Exit(cli.Execute())
}
