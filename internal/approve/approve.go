// Package approve renders a plan for human review and collects the decision.
// It is the only path by which a plan's actions get selected for execution.
package approve

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/trash"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// LineReader reads one line of input after showing prompt.
type LineReader interface {
	ReadLine(prompt string) (string, error)
}

// StdinReader adapts an io.Reader/io.Writer pair to LineReader.
type StdinReader struct {
	In  *bufio.Reader
	Out io.Writer
}

// NewStdinReader wraps r and w.
func NewStdinReader(r io.Reader, w io.Writer) *StdinReader {
	return &StdinReader{In: bufio.NewReader(r), Out: w}
}

// ReadLine implements LineReader.
func (s *StdinReader) ReadLine(prompt string) (string, error) {
	fmt.Fprint(s.Out, prompt)
	line, err := s.In.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// Render prints a plan as a numbered table.
func Render(w io.Writer, p *plan.Plan) {
	fmt.Fprintf(w, "\n%s %s\n", ui.Paint(ui.S.Title, "Plan "+p.ID), ui.Paint(ui.S.Muted, "("+p.Source+")"))
	if p.Title != "" {
		fmt.Fprintf(w, "%s\n", p.Title)
	}
	t := &ui.Table{
		Headers:    []string{"#", "ACTION", "SIZE", "ITEM", "WHY"},
		RightAlign: map[int]bool{0: true, 2: true},
	}
	irreversible, trashed := 0, 0
	for _, a := range p.Actions {
		kind := string(a.Kind)
		switch a.Kind {
		case plan.KindTrash:
			kind = ui.Paint(ui.S.Good, "trash")
			trashed++
		default:
			kind = ui.Paint(ui.S.Bad, kind+"!")
			irreversible++
		}
		t.Rows = append(t.Rows, []string{
			strconv.Itoa(a.ID), kind, ui.Bytes(a.Size),
			ui.Paint(ui.S.Path, ui.Truncate(a.Describe(), 70)), ui.Clip(a.Reason, 56),
		})
	}
	t.Render(w)
	fmt.Fprintf(w, "\nTotal: %s across %d action(s).", ui.Paint(ui.S.Size, ui.Bytes(p.TotalSize())), len(p.Actions))
	if irreversible > 0 {
		fmt.Fprintf(w, " %s", ui.Paint(ui.S.Bad, fmt.Sprintf("%d action(s) marked ! cannot be undone.", irreversible)))
	}
	if trashed > 0 {
		fmt.Fprintf(w, " Trashed items can be restored with `dscowboy undo` or from the %s.", trash.Name())
	}
	fmt.Fprintln(w)
	for _, n := range p.Notes {
		fmt.Fprintf(w, "%s %s\n", ui.Paint(ui.S.Warn, "note:"), n)
	}
}

// Ask shows p and asks which actions to approve. It returns the approved IDs
// (empty means declined).
func Ask(w io.Writer, in LineReader, p *plan.Plan) ([]int, error) {
	if len(p.Actions) == 0 {
		fmt.Fprintln(w, "Nothing to do.")
		return nil, nil
	}
	Render(w, p)
	for {
		ans, err := in.ReadLine(fmt.Sprintf("\nApprove? [%s]ll / [%s]one / [%s]elect (e.g. 1-3,7) : ",
			ui.Paint(ui.S.Good, "a"), ui.Paint(ui.S.Bad, "n"), ui.Paint(ui.S.Accent, "s")))
		if err != nil {
			return nil, err
		}
		ans = strings.ToLower(strings.TrimSpace(ans))
		switch {
		case ans == "a" || ans == "all" || ans == "y" || ans == "yes":
			ids := make([]int, len(p.Actions))
			for i, a := range p.Actions {
				ids[i] = a.ID
			}
			return ids, nil
		case ans == "n" || ans == "no" || ans == "none" || ans == "q" || ans == "":
			return nil, nil
		case ans == "s" || ans == "select":
			sel, err := in.ReadLine("Action numbers to approve: ")
			if err != nil {
				return nil, err
			}
			ids, perr := ParseSelection(sel, len(p.Actions))
			if perr != nil {
				fmt.Fprintln(w, ui.Paint(ui.S.Warn, perr.Error()))
				continue
			}
			return confirmSubset(w, in, p, ids)
		default:
			if ids, perr := ParseSelection(ans, len(p.Actions)); perr == nil {
				return confirmSubset(w, in, p, ids)
			}
			fmt.Fprintln(w, ui.Paint(ui.S.Warn, "Please answer a, n, or s."))
		}
	}
}

func confirmSubset(w io.Writer, in LineReader, p *plan.Plan, ids []int) ([]int, error) {
	var total int64
	for _, id := range ids {
		if a := p.Action(id); a != nil {
			total += a.Size
		}
	}
	ans, err := in.ReadLine(fmt.Sprintf("Run %d action(s), %s? [y/N] ", len(ids), ui.Bytes(total)))
	if err != nil {
		return nil, err
	}
	if a := strings.ToLower(strings.TrimSpace(ans)); a == "y" || a == "yes" {
		return ids, nil
	}
	return nil, nil
}

// ParseSelection parses "1-3,7 9" into sorted unique IDs within [1,n].
func ParseSelection(s string, n int) ([]int, error) {
	s = strings.NewReplacer(" ", ",", ";", ",").Replace(strings.TrimSpace(s))
	set := map[int]bool{}
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			continue
		}
		lo, hi := part, part
		if i := strings.Index(part, "-"); i > 0 {
			lo, hi = part[:i], part[i+1:]
		}
		a, err1 := strconv.Atoi(lo)
		b, err2 := strconv.Atoi(hi)
		if err1 != nil || err2 != nil || a < 1 || b > n || a > b {
			return nil, fmt.Errorf("invalid selection %q (valid: 1-%d)", part, n)
		}
		for i := a; i <= b; i++ {
			set[i] = true
		}
	}
	if len(set) == 0 {
		return nil, errors.New("empty selection")
	}
	out := make([]int, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Ints(out)
	return out, nil
}

// RenderReport prints execution results.
func RenderReport(w io.Writer, p *plan.Plan, rep plan.Report) {
	for _, r := range rep.Results {
		a := p.Action(r.ActionID)
		if a == nil {
			continue
		}
		switch {
		case r.OK:
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Good, "✓"), ui.Truncate(a.Describe(), 80), ui.Paint(ui.S.Muted, ui.Bytes(r.Freed)))
		case r.Skipped:
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Warn, "-"), ui.Truncate(a.Describe(), 80), ui.Paint(ui.S.Muted, "skipped: "+r.Error))
		default:
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Bad, "✗"), ui.Truncate(a.Describe(), 80), ui.Paint(ui.S.Bad, r.Error))
		}
	}
	fmt.Fprintf(w, "\nReclaimed ~%s · %d ok, %d failed, %d skipped.\n",
		ui.Paint(ui.S.Size, ui.Bytes(rep.Freed)), rep.OK, rep.Failed, rep.Skipped)
}
