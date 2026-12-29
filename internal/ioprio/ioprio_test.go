package ioprio

import "testing"

func TestBackgroundRestores(t *testing.T) {
	restore, _ := Background()
	restore()
	restore, _ = Background() // can be entered again after restoring
	restore()
}
