package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/myco-man/qwen-harness/internal/assemble"
	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/sanitize"
	"github.com/myco-man/qwen-harness/internal/session"
	"github.com/myco-man/qwen-harness/internal/tokcount"
	"github.com/myco-man/qwen-harness/internal/tui"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// cmdRepl runs the interactive UI.
//
// It is a front-end over the same machinery the one-shot commands use —
// sessions, the context assembler, refs, token counting, streaming — rather
// than a parallel implementation. The one-shot path stays, because piping
// (`git diff | qh review`) is genuinely useful and a REPL cannot do it.
func cmdRepl(args []string) error {
	fs := flag.NewFlagSet("repl", flag.ContinueOnError)
	profileName := fs.String("profile", "", "profile name")
	sessionID := fs.String("session", "", "session to resume")
	if err := fs.Parse(args); err != nil {
		return err
	}

	r := &app{}
	if err := r.init(*profileName, *sessionID); err != nil {
		return err
	}

	err := tui.Run(func(t *tui.Terminal) error {
		r.term = t
		w, h, err := t.Size()
		if err != nil {
			return err
		}
		r.screen = tui.NewScreen(w, h, t.Out())
		return r.loop()
	})
	if errors.Is(err, tui.ErrNotATerminal) {
		return errors.New("qh repl needs a terminal; pipe or use qh ask instead")
	}
	return err
}

// delta is one streamed chunk, delivered to the main loop so that all state
// mutation and drawing happens on one goroutine. The generation runs
// elsewhere; only messages cross the boundary.
type delta struct {
	text  string
	done  bool
	err   error
	usage *provider.Usage
}

type app struct {
	term   *tui.Terminal
	screen *tui.Screen
	editor *tui.Editor

	entries []tui.Entry
	scroll  int
	notice  string

	prof    profile.Profile
	sess    *session.Session
	counter *tokcount.Counter
	saveCnt func()

	streaming bool
	cancel    context.CancelFunc
	pending   strings.Builder // the answer accumulating during a generation
	emoji     *sanitize.Filter

	lastUsage *provider.Usage
	estimated bool
	quit      bool

	// streamIdx is the entry streamed text is written into. It is an explicit
	// index rather than "the last entry" because say() appends notices: a
	// warning arriving mid-generation would otherwise steal the slot, and the
	// answer would freeze at whatever had arrived when it fired.
	streamIdx int
}

func (a *app) init(profileName, sessionID string) error {
	a.editor = tui.NewEditor()

	if sessionID == "" {
		sessionID = session.Current()
	}
	if sessionID != "" {
		if sessionID == "latest" {
			if id, err := session.Latest(); err == nil {
				sessionID = id
			}
		}
		if s, err := session.Open(sessionID); err == nil {
			a.sess = s
		}
	}
	if profileName == "" && a.sess != nil {
		profileName = a.sess.Profile
	}
	if profileName == "" {
		profileName = "default"
	}
	p, err := profile.Load(profileName)
	if err != nil {
		return err
	}
	a.prof = p

	prov := provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey)
	a.counter, a.saveCnt = newCounter(p, prov)

	a.loadEntries()
	if a.sess == nil {
		a.entries = append(a.entries, tui.Entry{
			Role: tui.RoleNotice,
			Text: "No session — this conversation is kept in memory but not saved. /new to save it, /help for commands.",
		})
	}
	return nil
}

// loadEntries rebuilds the visible transcript from the session file, which is
// the source of truth. Anything shown that the file does not say would be a
// second, divergent copy of the conversation.
func (a *app) loadEntries() {
	a.entries = nil
	if a.sess == nil {
		return
	}
	for _, t := range a.sess.Turns {
		role := tui.RoleAssistant
		if t.Role == provider.RoleUser {
			role = tui.RoleUser
		}
		a.entries = append(a.entries, tui.Entry{Role: role, Text: t.Text})
	}
	for _, p := range a.sess.Problems() {
		a.entries = append(a.entries, tui.Entry{
			Role: tui.RoleNotice, Text: p + " — /edit to fix",
		})
	}
}

func (a *app) loop() error {
	defer func() {
		if a.saveCnt != nil {
			a.saveCnt()
		}
	}()

	keys := make(chan tui.Key, 64)
	go a.readInput(keys)

	deltas := make(chan delta, 256)
	a.render()

	for !a.quit {
		select {
		case k := <-keys:
			a.handleKey(k, deltas)
		case d := <-deltas:
			a.handleDelta(d)
			// Coalesce whatever else has already arrived before drawing: at
			// 30 tok/s the channel is usually non-empty, and one frame per
			// token would be wasted work.
			for drained := false; !drained; {
				select {
				case d := <-deltas:
					a.handleDelta(d)
				default:
					drained = true
				}
			}
		case <-a.term.Resized():
			w, h, err := a.term.Size()
			if err == nil {
				a.screen.Resize(w, h)
			}
		}
		a.render()
	}
	return nil
}

// readInput decodes stdin on its own goroutine and posts key events. Reading
// blocks, so it cannot live in the select loop.
func (a *app) readInput(out chan<- tui.Key) {
	var dec tui.Decoder
	buf := make([]byte, 4096)
	for {
		n, err := a.term.Read(buf)
		if n > 0 {
			for _, k := range dec.Feed(buf[:n]) {
				out <- k
			}
			// A held ESC with nothing following it is a real Escape press.
			// Resolving it after a short idle is the conventional compromise.
			if dec.Pending() {
				time.Sleep(20 * time.Millisecond)
				for _, k := range dec.Flush() {
					out <- k
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (a *app) handleKey(k tui.Key, deltas chan delta) {
	switch a.editor.Handle(k) {
	case tui.ActionSubmit:
		a.submit(deltas)
	case tui.ActionCancel:
		if a.streaming {
			// Ctrl-C stops the generation but keeps what arrived: those tokens
			// took real seconds, and an aborted answer is usually still
			// worth reading.
			a.cancel()
			return
		}
		a.editor.Reset()
	case tui.ActionQuit:
		a.quit = true
	case tui.ActionRedraw:
		w, h, err := a.term.Size()
		if err == nil {
			a.screen.Resize(w, h)
		}
		a.screen.Clear()
	case tui.ActionScrollUp:
		a.scroll += 10
	case tui.ActionScrollDown:
		a.scroll = maxInt(0, a.scroll-10)
	case tui.ActionComplete:
		if done := completeSlash(strings.TrimSpace(a.editor.Text())); done != "" {
			a.editor.SetText(done + " ")
		}
	}
}

func (a *app) submit(deltas chan delta) {
	text := strings.TrimSpace(a.editor.Text())
	if text == "" || a.streaming {
		return
	}
	a.editor.Remember(text)
	a.editor.Reset()
	a.scroll = 0

	if cmd, ok := parseSlash(text); ok {
		if !knownSlash(cmd.Name) {
			a.say("unknown command " + cmd.Name + " — /help")
			return
		}
		a.runSlash(cmd, deltas)
		return
	}
	a.ask(text, deltas)
}

func (a *app) ask(text string, deltas chan delta) {
	a.entries = append(a.entries, tui.Entry{Role: tui.RoleUser, Text: text})
	if a.sess != nil {
		a.sess.Append(provider.RoleUser, text)
	}
	a.startGeneration(deltas)
}

// startGeneration assembles the request and streams it on a goroutine.
func (a *app) startGeneration(deltas chan delta) {
	turns := a.conversationTurns()
	var sysOverride, pinned string
	if a.sess != nil {
		sysOverride, pinned = a.sess.System, a.sess.Pinned
	}

	refSrc, carriedSrc := a.refSources(turns)
	rf := defaultRefFlags()
	journalPath := globalJournalPath()
	if a.sess != nil {
		journalPath = a.sess.SidecarPath()
	}
	resolved, journal, _ := resolveRefsQuiet(refSrc, journalPath, rf)
	carried, _, _ := resolveRefsQuiet(carriedSrc, journalPath, rf)
	carried = dropDuplicateRefs(carried, resolved)
	if journal != nil {
		_ = journal.Save()
	}
	for _, res := range resolved {
		if res.Stale != nil {
			a.entries = append(a.entries, tui.Entry{Role: tui.RoleNotice,
				Text: res.Display + " changed on disk — using current content"})
		}
	}

	built, err := assemble.Build(assemble.Input{
		SystemPrompt:  a.prof.System,
		SessionSystem: sysOverride,
		Pinned:        pinned,
		Turns:         turns,
		Refs:          resolved,
		CarriedRefs:   carried,
		Count:         a.counter.Count,
		Budget:        assemble.DefaultBudget(a.prof.ContextTokens, a.prof.MaxTokens),
		Params: provider.Params{
			Temperature: a.prof.Temperature,
			TopP:        a.prof.TopP,
			TopK:        a.prof.TopK,
			MinP:        a.prof.MinP,
			MaxTokens:   a.prof.MaxTokens,
			Seed:        a.prof.Seed,
		},
	})
	if err != nil {
		a.say(err.Error())
		return
	}
	a.estimated = built.Estimated
	if built.DroppedTurns > 0 {
		a.say(fmt.Sprintf("dropped %d oldest turn%s to fit the context budget",
			built.DroppedTurns, plural(built.DroppedTurns)))
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.streaming = true
	a.pending.Reset()
	a.emoji = &sanitize.Filter{}
	a.entries = append(a.entries, tui.Entry{Role: tui.RoleAssistant})
	a.streamIdx = len(a.entries) - 1

	prov := provider.NewOpenAI(a.prof.BaseURL, a.prof.Model, a.prof.APIKey)
	go func() {
		defer cancel()
		err := prov.Stream(ctx, built.Request, func(ev provider.Event) error {
			if ev.Text != "" {
				deltas <- delta{text: ev.Text}
			}
			if ev.Done && ev.Usage != nil {
				deltas <- delta{usage: ev.Usage}
			}
			return nil
		})
		deltas <- delta{done: true, err: err}
	}()
}

func (a *app) handleDelta(d delta) {
	switch {
	case d.usage != nil:
		a.lastUsage = d.usage

	case d.text != "":
		clean := d.text
		if !a.prof.AllowEmoji {
			clean = a.emoji.Write(d.text)
		}
		a.pending.WriteString(clean)
		a.entries[a.streamIdx].Text = a.pending.String()

	case d.done:
		if !a.prof.AllowEmoji && a.emoji != nil {
			if tail := a.emoji.Flush(); tail != "" {
				a.pending.WriteString(tail)
				a.entries[a.streamIdx].Text = a.pending.String()
			}
		}
		a.streaming = false
		answer := strings.TrimSpace(a.pending.String())

		// A generation stopped by ctrl-c is kept — those tokens cost real
		// seconds — but it must not be stored as if the model had finished.
		// Unmarked, the next turn feeds the model its own half-sentence as a
		// completed reply, and it continues from a thought it never had.
		if errors.Is(d.err, context.Canceled) && answer != "" {
			answer += "\n\n[cut off — stopped with ctrl-c]"
			a.entries[a.streamIdx].Text = answer
		}

		if d.err != nil && !errors.Is(d.err, context.Canceled) {
			if answer == "" && a.streamIdx == len(a.entries)-1 {
				// Drop the empty placeholder so a failed request does not
				// leave a blank assistant block in the transcript.
				a.entries = a.entries[:a.streamIdx]
			}
			a.say(d.err.Error())
		}
		if answer == "" {
			return
		}
		if a.sess != nil {
			a.sess.Append(provider.RoleAssistant, answer)
			if err := a.sess.Save(); err != nil {
				a.handleSaveError(err, answer)
			}
		}
	}
}

// handleSaveError deals with another process having written the transcript.
// The generation already happened, so the answer must land somewhere.
func (a *app) handleSaveError(err error, answer string) {
	if errors.Is(err, session.ErrConcurrentWrite) {
		rescueAnswer(a.sess, answer)
		a.say(a.sess.ID + " was modified elsewhere; this answer was saved alongside it")
		return
	}
	a.say("could not save session: " + err.Error())
}

func (a *app) render() {
	used := 0
	if a.lastUsage != nil {
		used = a.lastUsage.PromptTokens
	}
	st := tui.Status{
		Profile:      a.prof.Name,
		Model:        a.prof.Model,
		ContextUsed:  used,
		ContextTotal: a.prof.ContextTokens,
		Estimated:    a.estimated,
		Message:      a.notice,
		Streaming:    a.streaming,
	}
	if a.sess != nil {
		st.Session, st.Turns = a.sess.ID, len(a.sess.Turns)
	}

	tui.Render(a.screen, tui.View{
		Entries: a.entries,
		Editor:  a.editor,
		Status:  st,
		Scroll:  a.scroll,
	})
	_ = a.screen.Flush()
}

// say posts a harness message into the transcript. Notices go in the
// transcript rather than only the status line so they survive scrollback —
// a warning that vanishes on the next keystroke may as well not exist.
func (a *app) say(msg string) {
	a.entries = append(a.entries, tui.Entry{Role: tui.RoleNotice, Text: msg})
	a.scroll = 0
}

// conversationTurns maps the visible transcript to what actually gets sent.
//
// The displayed conversation IS the conversation. Deriving the request from a
// session instead meant a sessionless REPL showed four exchanges on screen and
// sent only the latest question, so the model could not remember something
// agreed two turns earlier. A session controls whether history is *persisted*,
// never whether it exists.
//
// Two kinds of entry are excluded: notices, which are the harness talking to
// the user rather than part of the conversation, and empty ones, which is the
// placeholder an in-flight answer occupies before its first token arrives.
func (a *app) conversationTurns() []session.Turn {
	turns := make([]session.Turn, 0, len(a.entries))
	for _, e := range a.entries {
		if e.Role == tui.RoleNotice || strings.TrimSpace(e.Text) == "" {
			continue
		}
		role := provider.RoleAssistant
		if e.Role == tui.RoleUser {
			role = provider.RoleUser
		}
		turns = append(turns, session.Turn{Role: role, Text: e.Text})
	}
	return turns
}

// refSources splits turns into the refs that must resolve and those carried
// from earlier, matching the one-shot path's policy exactly.
func (a *app) refSources(turns []session.Turn) (current, carried string) {
	for i := len(turns) - 1; i >= 0; i-- {
		if turns[i].Role != provider.RoleUser {
			continue
		}
		if current == "" {
			current = turns[i].Text
			continue
		}
		carried += turns[i].Text + "\n"
	}
	if a.sess != nil && a.sess.Pinned != "" {
		current += "\n" + a.sess.Pinned
	}
	return current, carried
}

func (a *app) runSlash(c slashCmd, deltas chan delta) {
	switch c.Name {
	case "/help":
		a.say(slashHelpText())

	case "/quit":
		a.quit = true

	case "/clear":
		a.entries = nil
		a.scroll = 0

	case "/new":
		title := c.Arg
		if title == "" {
			title = "session"
		}
		s, err := session.New(title, a.prof.Name)
		if err != nil {
			a.say(err.Error())
			return
		}
		_ = session.SetCurrent(s.ID)
		a.sess = s
		a.loadEntries()
		a.say("started " + s.ID)

	case "/resume":
		id := c.Arg
		if id == "" || id == "latest" {
			var err error
			if id, err = session.Latest(); err != nil {
				a.say(err.Error())
				return
			}
		}
		s, err := session.Open(id)
		if err != nil {
			a.say(err.Error())
			return
		}
		_ = session.SetCurrent(s.ID)
		a.sess = s
		a.loadEntries()
		a.say("resumed " + s.ID)

	case "/end":
		_ = session.ClearCurrent()
		a.sess = nil
		a.say("left the session — this conversation continues but is no longer saved")

	case "/list":
		list, err := session.List()
		if err != nil {
			a.say(err.Error())
			return
		}
		if len(list) == 0 {
			a.say("no sessions yet")
			return
		}
		var b strings.Builder
		for _, info := range list {
			fmt.Fprintf(&b, "%-34s %d turns  %s\n", info.ID, info.Turns, info.Title)
		}
		a.say(strings.TrimRight(b.String(), "\n"))

	case "/edit":
		a.edit()

	case "/redo":
		if a.sess == nil {
			a.say("/redo needs a session")
			return
		}
		if a.streaming {
			return
		}
		dropped := a.sess.TruncateForRedo()
		if _, ok := a.sess.LastUser(); !ok {
			a.say("nothing to redo")
			return
		}
		a.loadEntries()
		a.say(fmt.Sprintf("redo: dropped %d answer%s, re-reading refs",
			dropped, plural(dropped)))
		a.startGeneration(deltas)

	case "/refs":
		a.showRefs(c.Arg)

	case "/pin":
		if a.sess == nil {
			a.say("/pin needs a session")
			return
		}
		if c.Arg == "" {
			a.say("pinned:\n" + a.sess.Pinned)
			return
		}
		if a.sess.Pinned != "" {
			a.sess.Pinned += "\n"
		}
		a.sess.Pinned += c.Arg
		if err := a.sess.Save(); err != nil {
			a.say(err.Error())
			return
		}
		a.say("pinned")

	case "/profile":
		if c.Arg == "" {
			names, _ := profile.List()
			a.say(fmt.Sprintf("profile %s (available: %s)",
				a.prof.Name, strings.Join(names, ", ")))
			return
		}
		p, err := profile.Load(c.Arg)
		if err != nil {
			a.say(err.Error())
			return
		}
		a.prof = p
		// The token cache is keyed per model, so switching profiles needs a
		// counter for the new one rather than the old one's counts.
		if a.saveCnt != nil {
			a.saveCnt()
		}
		a.counter, a.saveCnt = newCounter(p, provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey))
		a.say("profile " + p.Name)

	case "/verbs":
		list, problems, err := verbList()
		if err != nil {
			a.say(err.Error())
			return
		}
		var b strings.Builder
		for _, v := range list {
			fmt.Fprintf(&b, "%-14s %s\n", v.Name, v.Description)
		}
		for _, p := range problems {
			fmt.Fprintf(&b, "%v\n", p)
		}
		a.say(strings.TrimRight(b.String(), "\n"))
	}
}

func (a *app) edit() {
	if a.sess == nil {
		a.say("/edit needs a session")
		return
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	path := a.sess.Path

	err := a.term.Suspend(func() error {
		cmd := exec.Command(editor, path)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	})
	// The screen's contents are gone after the editor had the terminal, so
	// force a repaint rather than diffing against a stale buffer.
	w, h, serr := a.term.Size()
	if serr == nil {
		a.screen.Resize(w, h)
	}
	a.screen.Clear()

	if err != nil {
		a.say(editor + ": " + err.Error())
		return
	}
	s, perr := session.Open(a.sess.ID)
	if perr != nil {
		a.say(perr.Error())
		return
	}
	a.sess = s
	a.loadEntries()
	a.say("reloaded — /redo re-sends from the edited transcript")
}

func (a *app) showRefs(text string) {
	if text == "" {
		a.say("usage: /refs <text containing @paths>")
		return
	}
	resolved, journal, attempted := resolveRefsQuiet(text, globalJournalPath(), defaultRefFlags())
	if journal != nil {
		_ = journal.Save()
	}
	if len(resolved) == 0 {
		if attempted > 0 {
			a.say(fmt.Sprintf("%d ref%s found, none resolved", attempted, plural(attempted)))
			return
		}
		a.say("no refs in that text")
		return
	}
	var b strings.Builder
	total := 0
	for _, res := range resolved {
		n := ref.EstimateTokens(ref.Render(res))
		total += n
		fmt.Fprintf(&b, "%s%s  %d lines, ~%d tokens\n",
			res.Display, res.Ref.Span(), res.Lines, n)
	}
	fmt.Fprintf(&b, "%d ref%s, ~%d tokens total", len(resolved), plural(len(resolved)), total)
	a.say(b.String())
}

// ---------------------------------------------------------------- helpers
//
// The one-shot path reports ref diagnostics by writing to stderr. Inside the
// TUI that is fatal: any write that bypasses the screen buffer lands at
// whatever cursor position the diff renderer last left, corrupting the frame.
// So the REPL uses quiet variants and routes every message through say().

func defaultRefFlags() refFlags {
	no := false
	max := ref.DefaultMaxBytes
	return refFlags{disabled: &no, noGit: &no, maxBytes: &max}
}

// resolveRefsQuiet is resolveRefs with no stderr output. Problems are returned
// to the caller to render inside the UI.
func resolveRefsQuiet(text, journalPath string, f refFlags) ([]ref.Resolved, *ref.Journal, int) {
	refs := ref.Parse(text)
	if len(refs) == 0 {
		return nil, nil, 0
	}
	journal := ref.LoadJournal(journalPath)
	wd, _ := os.Getwd()
	r := &ref.Resolver{
		Root:     wd,
		MaxBytes: *f.maxBytes,
		Journal:  journal,
		NoGit:    *f.noGit,
	}
	resolved, _ := r.Resolve(refs)
	return resolved, journal, len(refs)
}

func verbList() ([]verb.Info, []error, error) { return verb.List() }

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
