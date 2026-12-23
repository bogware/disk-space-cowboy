package ui

import "testing"

func TestBytes(t *testing.T) {
	cases := map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.00 KB", 1536 << 20: "1.50 GB", 150 << 30: "150 GB"}
	for in, want := range cases {
		if got := Bytes(in); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBytes(t *testing.T) {
	cases := map[string]int64{"500": 500, "10MB": 10 << 20, "1.5 GiB": 3 << 29, "2g": 2 << 30, "4k": 4096}
	for in, want := range cases {
		got, err := ParseBytes(in)
		if err != nil || got != want {
			t.Errorf("ParseBytes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := ParseBytes("12 parsecs"); err == nil {
		t.Error("accepted bad unit")
	}
}

func TestTruncate(t *testing.T) {
	s := Truncate("/very/long/path/to/some/file.txt", 16)
	if len([]rune(s)) != 16 {
		t.Fatalf("len = %d (%q)", len([]rune(s)), s)
	}
}

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"plain ünïcödé 📸":  "plain ünïcödé 📸",
		"a\x1b[31mred":     `a\x1b[31mred`,
		"line\nbreak\tok":  `line\x0abreak\x09ok`,
		"del\x7f":          `del\x7f`,
		"c1\u009b":         `c1\x9b`,
		"rtl\u202eexe.txt": `rtl\u202eexe.txt`,
		"isolate\u2066x":   `isolate\u2066x`,
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFullIn(t *testing.T) {
	for days, want := range map[float64]string{
		0.01: "full within the hour",
		0.4:  "full in ~10 hours",
		1.2:  "full in ~1 day",
		6.6:  "full in ~7 days",
	} {
		if got := FullIn(days); got != want {
			t.Errorf("FullIn(%v) = %q, want %q", days, got, want)
		}
	}
}
