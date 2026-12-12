package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// link makes a directory link: a junction on Windows, a symlink elsewhere.
func link(t *testing.T, target, at string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", at, target).CombinedOutput(); err != nil {
			t.Skipf("mklink: %v %s", err, out)
		}
		return
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skip(err)
	}
}

func TestGuardSeesThroughLinkedParents(t *testing.T) {
	base := t.TempDir()
	secret := filepath.Join(base, "secret")
	if err := os.MkdirAll(filepath.Join(secret, "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := NewGuard(secret)
	alias := filepath.Join(base, "alias")
	link(t, secret, alias)

	for _, p := range []string{filepath.Join(alias, "keys"), filepath.Join(alias, "keys", "id")} {
		if err := g.Check(p); err == nil {
			t.Errorf("Check(%s) allowed a protected tree reached through a link", p)
		}
	}
	// The link itself is not the protected tree; removing it removes only the link.
	if err := g.Check(alias); err != nil {
		t.Errorf("Check(link itself) = %v", err)
	}
	if err := g.CheckContents(alias); err == nil {
		t.Error("CheckContents allowed clearing a protected tree through a link")
	}
}

func TestCanonicalKeepsFinalLink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	l := filepath.Join(base, "l")
	link(t, target, l)
	got := Canonical(l)
	if filepath.Base(got) != "l" {
		t.Errorf("Canonical(%s) = %s; the link itself must stay the subject", l, got)
	}
}

func TestGuardWindowsAliases(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	g := NewGuard()
	home, _ := os.UserHomeDir()
	// C:\Documents and Settings is a junction to C:\Users on every Windows install.
	das := filepath.Join(os.Getenv("SystemDrive")+`\`, "Documents and Settings", filepath.Base(home))
	if _, err := os.Lstat(filepath.Dir(das)); err == nil {
		for _, p := range []string{das, filepath.Join(das, ".ssh"), filepath.Join(das, "Documents")} {
			if err := g.Check(p); err == nil {
				t.Errorf("Check(%s) allowed a protected path via the Documents and Settings junction", p)
			}
		}
	}
	// 8.3 short names, when the volume has them.
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		short := filepath.Join(filepath.VolumeName(pf)+`\`, "PROGRA~1")
		if _, err := os.Stat(short); err == nil {
			if err := g.Check(filepath.Join(short, "x")); err == nil {
				t.Errorf("Check(%s) allowed Program Files via its short name", short)
			}
		}
	}
}
