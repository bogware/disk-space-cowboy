package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
)

// Styles groups the lipgloss styles used across the CLI.
type Styles struct {
	Title   lipgloss.Style
	Header  lipgloss.Style
	Muted   lipgloss.Style
	Good    lipgloss.Style
	Warn    lipgloss.Style
	Bad     lipgloss.Style
	Accent  lipgloss.Style
	Path    lipgloss.Style
	Size    lipgloss.Style
	Persona lipgloss.Style
}

var colorEnabled = true

// SetColor globally enables or disables color output.
func SetColor(on bool) {
	colorEnabled = on
}

// ColorEnabled reports whether color output is on.
func ColorEnabled() bool { return colorEnabled }

// ColorAllowed reports whether color should be used for w, honoring NO_COLOR.
func ColorAllowed(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if f, ok := w.(*os.File); ok {
		return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
	}
	return false
}

// S is the shared style set.
var S = newStyles()

func newStyles() Styles {
	return Styles{
		Title:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214")),
		Header:  lipgloss.NewStyle().Bold(true).Underline(true),
		Muted:   lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		Good:    lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		Warn:    lipgloss.NewStyle().Foreground(lipgloss.Color("214")),
		Bad:     lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true),
		Accent:  lipgloss.NewStyle().Foreground(lipgloss.Color("180")),
		Path:    lipgloss.NewStyle().Foreground(lipgloss.Color("153")),
		Size:    lipgloss.NewStyle().Bold(true),
		Persona: lipgloss.NewStyle().Italic(true).Foreground(lipgloss.Color("180")),
	}
}

// Paint renders s with style st when color is enabled.
func Paint(st lipgloss.Style, s string) string {
	if !colorEnabled {
		return s
	}
	return st.Render(s)
}

// UsageColor picks a style for a usage ratio.
func UsageColor(ratio float64) lipgloss.Style {
	switch {
	case ratio >= 0.9:
		return S.Bad
	case ratio >= 0.75:
		return S.Warn
	default:
		return S.Good
	}
}

// Table is a minimal aligned text table. Cells may contain ANSI color codes;
// widths are measured on visible characters.
type Table struct {
	Headers []string
	Rows    [][]string
	// RightAlign marks columns to right-align (e.g. sizes).
	RightAlign map[int]bool
}

// Render writes the table to w.
func (t *Table) Render(w io.Writer) {
	cols := len(t.Headers)
	for _, r := range t.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	widths := make([]int, cols)
	measure := func(row []string) {
		for i, c := range row {
			if l := lipgloss.Width(c); l > widths[i] {
				widths[i] = l
			}
		}
	}
	measure(t.Headers)
	for _, r := range t.Rows {
		measure(r)
	}
	line := func(row []string, header bool) {
		var b strings.Builder
		for i := 0; i < cols; i++ {
			c := ""
			if i < len(row) {
				c = row[i]
			}
			pad := widths[i] - lipgloss.Width(c)
			if pad < 0 {
				pad = 0
			}
			if header {
				c = Paint(S.Muted, c)
			}
			if t.RightAlign[i] {
				b.WriteString(strings.Repeat(" ", pad) + c)
			} else {
				b.WriteString(c)
				if i < cols-1 {
					b.WriteString(strings.Repeat(" ", pad))
				}
			}
			if i < cols-1 {
				b.WriteString("  ")
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
	if len(t.Headers) > 0 {
		line(t.Headers, true)
	}
	for _, r := range t.Rows {
		line(r, false)
	}
}
