// Package chat implements `dscowboy chat`: an inline terminal REPL with
// Doc Bytewell.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/readline"

	"github.com/bogware/disk-space-cowboy/internal/agent"
	"github.com/bogware/disk-space-cowboy/internal/approve"
	"github.com/bogware/disk-space-cowboy/internal/config"
	"github.com/bogware/disk-space-cowboy/internal/llm"
	"github.com/bogware/disk-space-cowboy/internal/plan"
	"github.com/bogware/disk-space-cowboy/internal/ui"
)

// Options configures a chat session.
type Options struct {
	Cfg      *config.Config
	Persona  ui.Persona
	Deps     agent.Deps
	StateDir string
	Provider string
	Model    string
	Resume   string // session id, "last", or "" for a new session
	Out      io.Writer

	// For tests: a provider to use instead of building one from config, and
	// scripted input in place of the terminal.
	provider llm.Provider
	stdin    io.Reader
}

type repl struct {
	opts    Options
	rl      *readline.Instance
	agent   *agent.Agent
	session *Session
	store   *Store
	out     io.Writer

	mu        sync.Mutex
	spin      *spinner
	textOpen  bool
	lineBuf   strings.Builder
	sawOutput bool
}

const userPrompt = "\033[1;38;5;153myou ›\033[0m "
const plainPrompt = "you › "

// Run starts the REPL and blocks until the user exits.
func Run(opts Options) error {
	ctx := context.Background() // turns get their own Ctrl-C handling
	store := NewStore(opts.StateDir)
	sess := NewSession()
	if opts.Resume != "" {
		s, err := store.Load(opts.Resume)
		if err != nil {
			return err
		}
		sess = s
		if opts.Provider == "" {
			opts.Provider = s.Provider
		}
		if opts.Model == "" && opts.Provider == s.Provider {
			opts.Model = s.Model
		}
	}
	var prov llm.Provider
	var red *agent.Redactor
	var err error
	if opts.provider != nil {
		prov, red = opts.provider, agent.NewRedactor(opts.Cfg.Provider(opts.provider.Name()).Privacy)
	} else if prov, red, err = agent.NewProvider(ctx, opts.Cfg, opts.Provider, opts.Model); err != nil {
		return err
	}
	red.Restore(sess.Handles)
	pc := opts.Cfg.Provider(prov.Name())
	a := agent.New(prov, red, opts.Deps, opts.Persona, pc.MaxTokens)
	freshNote := ""
	if len(sess.Messages) > 0 && !agent.HistoryCompatible(sess.Provider, sess.Privacy, prov.Name(), red.Level) {
		// Replaying it would send earlier messages somewhere new, or under
		// weaker redaction than they need now.
		freshNote = fmt.Sprintf("This session was with %s at %s privacy; its messages won't be sent to %s at %s. Starting a fresh conversation.",
			sess.Provider, orDefault(sess.Privacy, "unknown"), prov.Name(), red.Level)
		sess = NewSession()
	}
	a.History = sess.Messages
	a.HistoryProvider, a.HistoryPrivacy = sess.Provider, sess.Privacy
	a.Usage = sess.Usage

	prompt := plainPrompt
	if ui.ColorEnabled() {
		prompt = userPrompt
	}
	rlCfg := &readline.Config{
		Prompt:          prompt,
		HistoryFile:     filepath.Join(opts.StateDir, "chat_history"),
		HistoryLimit:    1000,
		InterruptPrompt: "^C",
		EOFPrompt:       "",
	}
	if opts.stdin != nil {
		rlCfg.Stdin = opts.stdin
		rlCfg.Stdout = opts.Out
		rlCfg.FuncIsTerminal = func() bool { return false }
		rlCfg.HistoryFile = ""
	}
	if rlCfg.HistoryFile != "" {
		_ = os.MkdirAll(opts.StateDir, 0o700)
		// Typed prompts can be personal: keep the history file private.
		if f, err := os.OpenFile(rlCfg.HistoryFile, os.O_CREATE|os.O_RDONLY, 0o600); err == nil {
			f.Close()
		}
		_ = os.Chmod(rlCfg.HistoryFile, 0o600)
	}
	rl, err := readline.NewFromConfig(rlCfg)
	if err != nil {
		return err
	}
	defer rl.Close()

	r := &repl{opts: opts, rl: rl, agent: a, session: sess, store: store, out: rl.Stdout()}
	r.wire()
	r.banner(len(sess.Messages) > 0)
	if freshNote != "" {
		fmt.Fprintln(r.out, ui.Paint(ui.S.Warn, freshNote))
	}

	for {
		line, err := rl.ReadLine()
		if errors.Is(err, readline.ErrInterrupt) {
			if strings.TrimSpace(line) == "" {
				fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "(Ctrl-D or /exit to leave)"))
			}
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			if quit := r.command(ctx, line); quit {
				break
			}
			continue
		}
		r.turn(ctx, line)
	}
	r.save()
	if s := ui.Signoff(opts.Persona); s != "" {
		fmt.Fprintln(r.out, ui.Paint(ui.S.Persona, s))
	}
	return nil
}

func (r *repl) banner(resumed bool) {
	fmt.Fprintln(r.out, ui.Paint(ui.S.Title, "Disk Space Cowboy")+ui.Paint(ui.S.Muted, " — chat with "+ui.DocName))
	fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, fmt.Sprintf("%s · %s · privacy %s · /help for commands · nothing changes without your approval",
		r.agent.Provider.Name(), r.agent.Provider.Model(), r.agent.Redactor.Level)))
	if resumed {
		fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, fmt.Sprintf("Resumed session %s (%d messages).", r.session.ID, len(r.session.Messages))))
	} else if g := ui.Greeting(r.opts.Persona); g != "" {
		fmt.Fprintln(r.out)
		fmt.Fprintln(r.out, ui.Paint(ui.S.Accent, "Doc › ")+ui.Paint(ui.S.Persona, g))
		fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, `      Try: "where did my space go?", "find junk I can safely clear", "any duplicates in ~/Pictures?"`))
	}
	fmt.Fprintln(r.out)
}

// wire connects agent callbacks to terminal output.
func (r *repl) wire() {
	r.agent.OnText = func(s string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stopSpinLocked()
		if !r.textOpen {
			fmt.Fprint(r.out, ui.Paint(ui.S.Accent, "Doc › "))
			r.textOpen = true
		}
		r.sawOutput = true
		if r.agent.Redactor.Level == config.PrivacyStrict {
			// Buffer by line so path handles can be revealed whole.
			r.lineBuf.WriteString(s)
			buf := r.lineBuf.String()
			if i := strings.LastIndexByte(buf, '\n'); i >= 0 {
				fmt.Fprint(r.out, r.agent.Redactor.Reveal(buf[:i+1]))
				r.lineBuf.Reset()
				r.lineBuf.WriteString(buf[i+1:])
			}
			return
		}
		fmt.Fprint(r.out, s)
	}
	r.agent.OnToolStart = func(name, summary string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stopSpinLocked()
		r.flushTextLocked()
		label := toolLabels[name]
		if label == "" {
			label = name
		}
		if summary != "" {
			label += " " + ui.Truncate(summary, 60)
		}
		if name == "propose_plan" {
			fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "  ⚙ "+label))
			return
		}
		r.spin = startSpinner(r.out, "  ⚙ "+label)
	}
	r.agent.OnToolEnd = func(name string, err error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.stopSpinLocked()
		if err != nil {
			fmt.Fprintln(r.out, ui.Paint(ui.S.Warn, "    ↳ "+ui.Truncate(err.Error(), 100)))
		}
		r.spin = startSpinner(r.out, "  thinking")
	}
	r.agent.Approve = func(ctx context.Context, p *plan.Plan) ([]int, error) {
		r.mu.Lock()
		r.stopSpinLocked()
		r.mu.Unlock()
		ids, err := approve.Ask(r.out, rlReader{r.rl}, p)
		if err == nil && len(ids) == 0 {
			fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "Declined — nothing changed."))
		}
		return ids, err
	}
	r.agent.OnPlanApplied = func(p *plan.Plan, rep plan.Report) {
		approve.RenderReport(r.out, p, rep)
		fmt.Fprintln(r.out)
	}
}

var toolLabels = map[string]string{
	"list_volumes": "checking volumes", "scan_directory": "scanning", "largest_files": "finding largest files in",
	"file_types": "tallying file types in", "stale_files": "looking for stale files in", "find_junk": "hunting junk",
	"find_duplicates": "looking for duplicates in", "disk_health": "checking disk health", "doctor": "examining your disks", "list_plans": "reviewing plans",
	"propose_plan": "proposing a plan:",
}

func (r *repl) flushTextLocked() {
	if r.lineBuf.Len() > 0 {
		fmt.Fprint(r.out, r.agent.Redactor.Reveal(r.lineBuf.String()))
		r.lineBuf.Reset()
	}
	if r.textOpen {
		fmt.Fprintln(r.out)
		r.textOpen = false
	}
}

func (r *repl) stopSpinLocked() {
	if r.spin != nil {
		r.spin.Stop()
		r.spin = nil
	}
}

// turn sends one message; Ctrl-C cancels it.
func (r *repl) turn(parent context.Context, text string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	go func() {
		select {
		case <-sig:
			cancel()
		case <-ctx.Done():
		}
	}()

	r.mu.Lock()
	r.sawOutput = false
	r.spin = startSpinner(r.out, "  thinking")
	r.mu.Unlock()

	_, err := r.agent.Send(ctx, text)

	r.mu.Lock()
	r.stopSpinLocked()
	r.flushTextLocked()
	r.mu.Unlock()
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "(interrupted)"))
	case err != nil:
		fmt.Fprintln(r.out, ui.Paint(ui.S.Bad, "error: ")+err.Error())
		if contextTooLong(err) {
			fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "The conversation is too long for this model. /new starts a fresh one (this one stays saved)."))
		}
	}
	fmt.Fprintln(r.out)
	if r.session.Title == "" {
		r.session.Title = ui.Truncate(text, 60)
	}
	r.save()
}

func (r *repl) save() {
	if len(r.agent.History) == 0 {
		return
	}
	r.session.Messages = r.agent.History
	r.session.Usage = r.agent.Usage
	r.session.Provider = r.agent.HistoryProvider
	if r.session.Provider == "" {
		r.session.Provider = r.agent.Provider.Name()
	}
	r.session.Privacy = r.agent.HistoryPrivacy
	r.session.Model = r.agent.Provider.Model()
	r.session.Handles = r.agent.Redactor.Paths
	if err := r.store.Save(r.session); err != nil {
		fmt.Fprintln(r.out, ui.Paint(ui.S.Warn, "could not save session: "+err.Error()))
	}
}

const helpText = `Commands:
  /help                 this help
  /new                  start a fresh conversation
  /provider <name> [m]  switch provider (anthropic, openai, bedrock, ollama), optionally model
  /model <name>         switch model on the current provider
  /privacy <level>      strict | standard | full for this session
  /persona <level>      off | light | full
  /prompt               show exactly what was last sent to the model
  /usage                tokens used this session
  /plans                recent plans
  /undo                 restore what the last plan moved to the trash
  /sessions             saved sessions (resume with: dscowboy chat --resume <id>)
  /exit                 leave (Ctrl-D also works; Ctrl-C interrupts a reply)`

func (r *repl) command(ctx context.Context, line string) (quit bool) {
	f := strings.Fields(line)
	cmd, args := strings.ToLower(f[0]), f[1:]
	switch cmd {
	case "/exit", "/quit", "/q":
		return true
	case "/help", "/?":
		fmt.Fprintln(r.out, helpText)
	case "/new", "/clear":
		r.save()
		r.agent.Reset()
		r.session = NewSession()
		fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "Fresh start."))
	case "/provider":
		if len(args) == 0 {
			fmt.Fprintf(r.out, "Current: %s (%s)\n", r.agent.Provider.Name(), r.agent.Provider.Model())
			return false
		}
		model := ""
		if len(args) > 1 {
			model = args[1]
		}
		r.switchProvider(ctx, args[0], model)
	case "/model":
		if len(args) == 0 {
			fmt.Fprintf(r.out, "Current: %s\n", r.agent.Provider.Model())
			return false
		}
		r.switchProvider(ctx, r.agent.Provider.Name(), args[0])
	case "/privacy":
		if len(args) == 0 || (args[0] != config.PrivacyStrict && args[0] != config.PrivacyStandard && args[0] != config.PrivacyFull) {
			fmt.Fprintf(r.out, "Current: %s. Use /privacy strict|standard|full\n", r.agent.Redactor.Level)
			return false
		}
		red := agent.NewRedactor(args[0])
		if r.agent.SetProvider(r.agent.Provider, red) {
			r.session = NewSession()
			fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "Earlier messages were sent with less redaction, so they won't be sent again. Starting a fresh conversation."))
		}
		fmt.Fprintf(r.out, "Privacy set to %s for this session.\n", args[0])
	case "/persona":
		if len(args) == 0 {
			fmt.Fprintf(r.out, "Current: %s\n", r.agent.Persona)
			return false
		}
		p, err := ui.ParsePersona(args[0])
		if err != nil {
			fmt.Fprintln(r.out, err)
			return false
		}
		r.agent.SetPersona(p)
		r.opts.Persona = p
		fmt.Fprintf(r.out, "Persona set to %s.\n", p)
	case "/prompt":
		if r.agent.LastRequest == nil {
			fmt.Fprintln(r.out, "Nothing sent yet.")
			return false
		}
		data, _ := json.MarshalIndent(struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
			System   string `json:"system"`
			Tools    []string
			Messages any `json:"messages"`
		}{r.agent.Provider.Name(), r.agent.Provider.Model(), r.agent.LastRequest.System, toolNames(r.agent), r.agent.LastRequest.Messages}, "", "  ")
		fmt.Fprintln(r.out, string(data))
	case "/usage":
		fmt.Fprintf(r.out, "Session tokens: %s in, %s out.\n", ui.Count(r.agent.Usage.InputTokens), ui.Count(r.agent.Usage.OutputTokens))
	case "/plans":
		plans, err := r.opts.Deps.Plans.List()
		if err != nil {
			fmt.Fprintln(r.out, err)
			return false
		}
		for i, p := range plans {
			if i >= 10 {
				break
			}
			fmt.Fprintf(r.out, "  %s  %-9s %8s  %s\n", ui.Paint(ui.S.Accent, p.ID), p.Status, ui.Bytes(p.TotalSize()), p.Title)
		}
		if len(plans) == 0 {
			fmt.Fprintln(r.out, "No plans yet.")
		}
	case "/undo":
		ans, err := rlReader{r.rl}.ReadLine("Restore everything the last plan moved to the trash? [y/N] ")
		if err != nil || !strings.HasPrefix(strings.ToLower(ans), "y") {
			fmt.Fprintln(r.out, "Cancelled.")
			return false
		}
		restored, failed, err := plan.Undo(plan.NewJournal(r.opts.StateDir), "")
		if err != nil {
			fmt.Fprintln(r.out, err)
			return false
		}
		var paths []string
		for _, e := range restored {
			paths = append(paths, e.Path)
		}
		_ = r.opts.Deps.ScanCache.Changed(paths)
		_ = r.opts.Deps.ScanCache.Clear()
		fmt.Fprintf(r.out, "Restored %d item(s).", len(restored))
		if len(failed) > 0 {
			fmt.Fprintf(r.out, " %d failed.", len(failed))
		}
		fmt.Fprintln(r.out)
	case "/sessions":
		list, _ := r.store.List()
		for i, s := range list {
			if i >= 15 {
				break
			}
			fmt.Fprintf(r.out, "  %s  %s  %s\n", ui.Paint(ui.S.Accent, s.ID), s.Updated.Format("2006-01-02 15:04"), s.Title)
		}
		if len(list) == 0 {
			fmt.Fprintln(r.out, "No saved sessions.")
		}
	default:
		fmt.Fprintf(r.out, "Unknown command %s. /help lists commands.\n", cmd)
	}
	return false
}

func (r *repl) switchProvider(ctx context.Context, name, model string) {
	p, red, err := agent.NewProvider(ctx, r.opts.Cfg, name, model)
	if err != nil {
		fmt.Fprintln(r.out, ui.Paint(ui.S.Bad, "error: ")+err.Error())
		return
	}
	if r.agent.SetProvider(p, red) {
		r.session = NewSession()
		fmt.Fprintln(r.out, ui.Paint(ui.S.Muted, "The conversation so far stays with the previous provider; starting a fresh one."))
	}
	r.agent.MaxTokens = r.opts.Cfg.Provider(p.Name()).MaxTokens
	fmt.Fprintf(r.out, "Now using %s (%s), privacy %s.\n", p.Name(), p.Model(), red.Level)
}

func toolNames(a *agent.Agent) []string {
	var out []string
	for _, s := range a.ToolSpecs() {
		out = append(out, s.Name)
	}
	return out
}

// rlReader adapts readline to approve.LineReader.
type rlReader struct{ rl *readline.Instance }

func (r rlReader) ReadLine(prompt string) (string, error) {
	old := r.rl.GetConfig().Prompt
	r.rl.SetPrompt(prompt)
	r.rl.DisableHistory()
	defer func() {
		r.rl.SetPrompt(old)
		r.rl.EnableHistory()
	}()
	line, err := r.rl.ReadLine()
	if errors.Is(err, readline.ErrInterrupt) {
		return "", nil // Ctrl-C at an approval prompt declines
	}
	return strings.TrimSpace(line), err
}

// spinner animates a status line until stopped.
type spinner struct {
	stop chan struct{}
	done chan struct{}
}

func startSpinner(w io.Writer, label string) *spinner {
	s := &spinner{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-s.stop:
				fmt.Fprint(w, "\r\033[K")
				return
			case <-t.C:
				fmt.Fprintf(w, "\r\033[K%s %s", ui.Paint(ui.S.Muted, label), ui.Paint(ui.S.Accent, frames[i%len(frames)]))
			}
		}
	}()
	return s
}

func (s *spinner) Stop() {
	close(s.stop)
	<-s.done
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// contextTooLong recognizes providers' "prompt is too long" errors.
func contextTooLong(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "context length") || strings.Contains(m, "context window") ||
		strings.Contains(m, "prompt is too long") || strings.Contains(m, "maximum context") ||
		strings.Contains(m, "too many tokens") || strings.Contains(m, "context_length_exceeded")
}
