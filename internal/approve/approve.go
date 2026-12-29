// Package approve renders a plan for human review and collects the decision.
// It is the only path by which a plan's actions get selected for execution.
package approve

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/trash"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// LineReader reads one line of input after showing prompt.
type LineReader interface {
	ReadLine(prompt string) (string, error)
}

// ErrCancelled is returned when the person interrupts a prompt (Ctrl-C).
var ErrCancelled = errors.New("cancelled")

// StdinReader adapts an io.Reader/io.Writer pair to LineReader.
type StdinReader struct {
	In  *bufio.Reader
	Out io.Writer
	// Ctx, when set, ends a pending read with ErrCancelled once it is done
	// (Ctrl-C), even though the terminal read itself is still blocked.
	Ctx   context.Context
	lines chan lineResult
}

type lineResult struct {
	line string
	err  error
}

// NewStdinReader wraps r and w. When r is a terminal, anything typed before
// the first prompt is discarded.
func NewStdinReader(r io.Reader, w io.Writer) *StdinReader {
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		flushTerminalInput(f)
	}
	return &StdinReader{In: bufio.NewReader(r), Out: w}
}

// ReadLine implements LineReader.
func (s *StdinReader) ReadLine(prompt string) (string, error) {
	fmt.Fprint(s.Out, prompt)
	if s.Ctx == nil {
		return s.read()
	}
	if s.lines == nil {
		s.lines = make(chan lineResult, 1)
		go func() {
			for {
				line, err := s.read()
				s.lines <- lineResult{line, err}
				if err != nil {
					return
				}
			}
		}()
	}
	select {
	case r := <-s.lines:
		if r.err != nil && s.Ctx.Err() != nil {
			return "", ErrCancelled
		}
		return r.line, r.err
	case <-s.Ctx.Done():
		return "", ErrCancelled
	}
}

func (s *StdinReader) read() (string, error) {
	line, err := s.In.ReadString('\n')
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// itemWidth is the widest ITEM cell; longer items are shortened in the table
// and printed in full below it, so nothing being changed is ever hidden.
const itemWidth = 70

// whyWidth is the widest WHY cell; longer reasons are printed in full below.
const whyWidth = 56

// Render prints a plan as a numbered table.
func Render(w io.Writer, p *plan.Plan) {
	fmt.Fprintf(w, "\n%s %s\n", ui.Paint(ui.S.Title, "Plan "+p.ID), ui.Paint(ui.S.Muted, "("+ui.Sanitize(p.Source)+")"))
	if p.Title != "" {
		fmt.Fprintf(w, "%s\n", ui.Sanitize(p.Title))
	}
	fromModel := strings.HasPrefix(p.Source, "agent")
	if fromModel {
		fmt.Fprintln(w, ui.Paint(ui.S.Muted, "The title and WHY text were written by the AI. ACTION and ITEM are exactly what will happen."))
	}
	t := &ui.Table{
		Headers:    []string{"#", "ACTION", "SIZE", "ITEM", "WHY"},
		RightAlign: map[int]bool{0: true, 2: true},
	}
	irreversible, trashed, linked := 0, 0, 0
	type full struct {
		id   int
		text string
	}
	var long []full
	for _, a := range p.Actions {
		kind := string(a.Kind)
		switch a.Kind {
		case plan.KindTrash:
			kind = ui.Paint(ui.S.Good, "trash")
			trashed++
		case plan.KindLink:
			kind = ui.Paint(ui.S.Warn, "link")
			linked++
		default:
			kind = ui.Paint(ui.S.Bad, kind+"!")
			irreversible++
		}
		item := ui.Sanitize(a.Describe())
		cell := ui.Truncate(item, itemWidth)
		reason := ui.Sanitize(a.Reason)
		why := ui.Clip(reason, whyWidth)
		if cell != item || why != reason {
			text := ui.Paint(ui.S.Path, item)
			if why != reason {
				text += "\n     " + ui.Paint(ui.S.Muted, "why: ") + reason
			}
			long = append(long, full{a.ID, text})
		}
		t.Rows = append(t.Rows, []string{
			strconv.Itoa(a.ID), kind, ui.Bytes(a.Size),
			ui.Paint(ui.S.Path, cell), why,
		})
	}
	t.Render(w)
	if len(long) > 0 {
		fmt.Fprintln(w, ui.Paint(ui.S.Muted, "\nFull text of shortened rows:"))
		for _, l := range long {
			fmt.Fprintf(w, "%3d  %s\n", l.id, l.text)
		}
	}
	fmt.Fprintf(w, "\nTotal: %s across %d action(s).", ui.Paint(ui.S.Size, ui.Bytes(p.TotalSize())), len(p.Actions))
	if irreversible > 0 {
		fmt.Fprintf(w, " %s", ui.Paint(ui.S.Bad, fmt.Sprintf("%d action(s) marked ! cannot be undone.", irreversible)))
	}
	if linked > 0 {
		fmt.Fprintf(w, " %s", ui.Paint(ui.S.Warn, fmt.Sprintf("%d duplicate(s) become hard links: each pair is then one file under two names, so a change to either shows in both. Both copies are compared byte for byte first.", linked)))
	}
	if trashed > 0 {
		fmt.Fprintf(w, " Trashed items can be restored with `dscowboy undo` or from the %s.", trash.Name())
	}
	fmt.Fprintln(w)
	for _, n := range p.Notes {
		fmt.Fprintf(w, "%s %s\n", ui.Paint(ui.S.Warn, "note:"), ui.Sanitize(n))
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
		switch ans {
		case "a", "all", "y", "yes":
			ids := make([]int, len(p.Actions))
			for i, a := range p.Actions {
				ids[i] = a.ID
			}
			return ids, nil
		case "n", "no", "none", "q", "":
			return nil, nil
		case "s", "select":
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
			ids, perr := ParseSelection(ans, len(p.Actions))
			if perr == nil {
				return confirmSubset(w, in, p, ids)
			}
			if strings.ContainsAny(ans, "0123456789") {
				fmt.Fprintln(w, ui.Paint(ui.S.Warn, perr.Error()))
				continue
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
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Good, "✓"), ui.Truncate(ui.Sanitize(a.Describe()), 80), ui.Paint(ui.S.Muted, ui.Bytes(r.Freed)))
			if r.Error != "" {
				fmt.Fprintf(w, "    %s\n", ui.Paint(ui.S.Warn, "note: "+r.Error))
			}
		case r.Skipped:
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Warn, "-"), ui.Truncate(ui.Sanitize(a.Describe()), 80), ui.Paint(ui.S.Muted, "skipped: "+r.Error))
		default:
			fmt.Fprintf(w, "  %s %s %s\n", ui.Paint(ui.S.Bad, "✗"), ui.Truncate(ui.Sanitize(a.Describe()), 80), ui.Paint(ui.S.Bad, r.Error))
		}
	}
	fmt.Fprintf(w, "\nReclaimed ~%s · %d ok, %d failed, %d skipped.\n",
		ui.Paint(ui.S.Size, ui.Bytes(rep.Freed)), rep.OK, rep.Failed, rep.Skipped)
	if rep.Trashed > 0 {
		fmt.Fprintf(w, "%s of that is in the %s and still uses disk space until you empty it.\n",
			ui.Bytes(rep.Trashed), trash.Name())
	}
}
