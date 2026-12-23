// Package ui holds terminal presentation helpers: sizes, bars, styles, tables
// and persona flavor text.
package ui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Bytes formats a byte count using binary units (KiB-based) with short labels,
// e.g. 1.5 GB. Values below 1 KB are shown exactly.
func Bytes(n int64) string {
	const unit = 1024
	if n < 0 {
		return "-" + Bytes(-n)
	}
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB", "EB"}
	v := float64(n)
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	if v >= 10 {
		return fmt.Sprintf("%.1f %s", v, units[i])
	}
	return fmt.Sprintf("%.2f %s", v, units[i])
}

// ParseBytes parses sizes such as "500", "10MB", "1.5 GiB", "2g".
// Units are binary (1 KB = 1024 bytes).
func ParseBytes(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	i := 0
	for i < len(s) && (unicode.IsDigit(rune(s[i])) || s[i] == '.') {
		i++
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	suffix := strings.TrimSpace(s[i:])
	suffix = strings.TrimSuffix(suffix, "IB")
	suffix = strings.TrimSuffix(suffix, "B")
	mult := map[string]float64{
		"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40, "P": 1 << 50,
	}
	m, ok := mult[suffix]
	if !ok {
		return 0, fmt.Errorf("invalid size unit in %q", s)
	}
	v := num * m
	if v > math.MaxInt64 {
		return 0, fmt.Errorf("size %q too large", s)
	}
	return int64(v), nil
}

// Percent formats part/total as a percentage string.
func Percent(part, total int64) string {
	if total <= 0 {
		return "0%"
	}
	p := float64(part) / float64(total) * 100
	if p < 10 && p > 0 {
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

// Bar renders a fixed-width usage bar for ratio in [0,1].
func Bar(ratio float64, width int) string {
	if width <= 0 {
		return ""
	}
	if ratio < 0 || math.IsNaN(ratio) {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	// Eighth-block resolution for smooth bars.
	partials := []string{"", "▏", "▎", "▍", "▌", "▋", "▊", "▉"}
	total := ratio * float64(width)
	full := int(total)
	frac := int((total - float64(full)) * 8)
	var b strings.Builder
	b.WriteString(strings.Repeat("█", full))
	if full < width {
		b.WriteString(partials[frac])
		pad := width - full
		if frac > 0 {
			pad--
		}
		b.WriteString(strings.Repeat(" ", pad))
	}
	return b.String()
}

// Age renders a coarse human duration such as "3 days" or "2 years".
func Age(d time.Duration) string {
	days := int(d.Hours() / 24)
	switch {
	case days >= 730:
		return fmt.Sprintf("%d years", days/365)
	case days >= 365:
		return "1 year"
	case days >= 60:
		return fmt.Sprintf("%d months", days/30)
	case days >= 2:
		return fmt.Sprintf("%d days", days)
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	default:
		return "just now"
	}
}

// Count formats an integer with thousands separators.
func Count(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// Truncate shortens s to at most n display cells, eliding the middle so both
// the start and the (usually informative) end of a path remain visible.
func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 5 {
		return s
	}
	keepEnd := (n - 1) * 2 / 3
	keepStart := n - 1 - keepEnd
	return string(r[:keepStart]) + "…" + string(r[len(r)-keepEnd:])
}

// Clip shortens s to n runes, cutting the end (for prose; Truncate keeps
// both ends, which suits paths).
func Clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 2 {
		return s
	}
	return strings.TrimRight(string(r[:n-1]), " ,;:") + "…"
}

// Sanitize makes text from files or a model safe to print in a terminal:
// control characters (escape sequences, carriage returns, newlines) and
// bidirectional overrides are shown as visible escapes instead of acting on
// the display.
func Sanitize(s string) string {
	clean := true
	for _, r := range s {
		if unsafeRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !unsafeRune(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, "\\x%02x", r)
		default:
			fmt.Fprintf(&b, "\\u%04x", r)
		}
	}
	return b.String()
}

func unsafeRune(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		return true
	}
	return false
}

// FullIn words a fill-up forecast of days; under a day reads in hours.
func FullIn(days float64) string {
	switch {
	case days < 1.0/24:
		return "full within the hour"
	case days < 1:
		return fmt.Sprintf("full in ~%.0f hours", math.Max(1, math.Round(days*24)))
	case days < 1.5:
		return "full in ~1 day"
	}
	return fmt.Sprintf("full in ~%.0f days", days)
}
