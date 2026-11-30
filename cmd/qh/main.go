// Command qh drives a local LLM from the terminal.
//
// Phases 0-2: streaming one-shot asks, @file references resolved fresh from
// disk, and sessions stored as hand-editable markdown transcripts.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/myco-man/qwen-harness/internal/assemble"
	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/session"
	"github.com/myco-man/qwen-harness/internal/term"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// start is captured first so --timing can report true process startup, which
// is the number that decides whether this is bindable to a key.
var start = time.Now()

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr) // finish the interrupted line
			os.Exit(130)
		}
		fmt.Fprintf(os.Stderr, "qh: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	switch args[0] {
	case "ask":
		return cmdAsk(args[1:])
	case "redo":
		return cmdRedo(args[1:])
	case "refs":
		return cmdRefs(args[1:])
	case "find":
		return cmdFind(args[1:])
	case "new":
		return cmdNew(args[1:])
	case "resume":
		return cmdResume(args[1:])
	case "list", "ls":
		return cmdList()
	case "edit":
		return cmdEdit(args[1:])
	case "show":
		return cmdShow(args[1:])
	case "end":
		return cmdEnd()
	case "profiles":
		return cmdProfiles()
	case "verbs":
		return cmdVerbs()
	case "eval":
		return cmdEval(args[1:])
	case "apply":
		return cmdApply(args[1:])
	case "repl", "chat":
		return cmdRepl(args[1:])
	case "explain":
		return cmdExplain(args[1:])
	case "pane":
		return cmdPane(args[1:])
	case "notify":
		return cmdNotify(args[1:])
	case "-h", "--help", "help":
		usage()
		return nil
	default:
		// An unrecognised word is a verb if a file by that name exists, which
		// is what makes `qh summarize @file` read like a unix tool. Built-in
		// commands always win, so adding a verb can never shadow one.
		if verb.Exists(args[0]) {
			return cmdVerb(args[0], args[1:])
		}
		// A bare question is the most natural thing to type, so answer it
		// rather than lecturing about subcommands: `qh why is my build slow`
		// should just work. A single bare word is far more likely a mistyped
		// command than a question, so that still errors — see looksLikePrompt.
		if looksLikePrompt(args) {
			return cmdAsk(args)
		}
		return fmt.Errorf("unknown command or verb %q — a one-word question is ambiguous, so add words to ask it (qh %s means what?) or try qh help, qh verbs",
			args[0], args[0])
	}
}

// looksLikePrompt reports whether argv should be treated as a question rather
// than a mistyped command.
//
// The distinction is worth drawing carefully. Routing everything unknown to
// ask would turn `qh lsit` into a question about the word "lsit" — a wasted
// generation and a confusing non-answer. Routing nothing there means the
// obvious invocation fails, which is what happened in practice.
func looksLikePrompt(args []string) bool {
	if len(args) == 0 {
		return false
	}
	// Leading flags mean the user is invoking ask with options and omitted the
	// keyword: `qh -timing what is a mutex`.
	if strings.HasPrefix(args[0], "-") {
		return true
	}
	if len(args) > 1 {
		return true
	}
	// One quoted argument containing spaces is a sentence, not a command.
	return strings.ContainsAny(args[0], " \t")
}

func usage() {
	fmt.Fprint(os.Stderr, `qh — phases 0-4

  qh repl [flags]               interactive UI (also: qh chat)
  qh ask [flags] [prompt...]    ask; appends to the active session if any
  qh redo [flags]               re-send the last user turn, re-reading the file
  qh refs [flags] [prompt...]   show what @refs would resolve to, send nothing
  qh find [flags] <pattern>     locate candidate @refs by content; sends nothing

  qh new [-title T] [-profile P]   start a session and make it active
  qh resume <id|latest>            make an existing session active
  qh list                          list sessions, newest first
  qh edit [id]                     open the transcript in $EDITOR
  qh show [id]                     print the transcript
  qh end                           deactivate; qh ask goes back to one-shot
  qh profiles                      list profiles and the resolved backend
  qh verbs                         list task templates
  qh <verb> [input...]             run a verb; reads stdin when piped
  qh eval [flags]                  run the quality suite; exits nonzero on failure
  qh apply [-w] <patch.json>       review a model's patch; -w writes it

  qh explain [flags] [prompt...]   ask about the last command's output
  qh pane [flags]                  open a kitty split (needs kitty)
  qh notify <title> [body...]      desktop notification (needs kitty; silent no-op without it)

  Prompt comes from args, or stdin if args are empty.

refs:
  @path  @path:40  @path:40-90  @path:40-  @"with spaces.md"

  Read fresh on every send, never stored. foo@bar.com is not a ref.
  Refs from earlier turns are carried and re-read too, so follow-up
  questions still see the file; they are dropped first if the budget runs
  short. Refs in the current turn are never dropped.

transcript sections (hand-edit freely, then qh redo):
  ## system    overrides the profile's system prompt
  ## pinned    always sent, never evicted; may contain refs
  ## user / ## assistant

flags:
  -profile NAME     profile to load (default "default")
  -session ID       target a session explicitly
  -no-session       ignore the active session for this command
  -temp F           override temperature
  -system S         override system prompt
  -timing           report startup, TTFT, tok/s and cache hits on stderr
  -think            show reasoning tokens instead of discarding them
  -no-refs          treat @ as literal text
  -no-git           skip git provenance lookup
  -max-ref-bytes N  per-ref size cap (default 262144)
  -raw              (verbs) skip schema validation, print what arrives
  -screen           (explain) use the visible screen, not last command output
  -clip             (explain) use the clipboard, not last command output
  -from focused|previous  (explain) which window to read from (default previous;
                    use focused when running qh explain directly in a shell)
  -location L       (pane) vsplit or hsplit (default vsplit)
  -cmd C            (pane) run C instead of the default editor-on-transcript
  -notify           (ask, redo, verbs) desktop notification when generation
                    finishes (needs kitty; opt-in, off by default)
  -emoji            (ask, redo, explain, verbs) allow emoji through (stripped by default)

env:
  QH_BASE_URL  QH_MODEL  QH_API_KEY  QH_CONFIG_DIR  QH_SESSION
  QH_SESSION_DIR  QH_VERB_DIR  QH_FORCE_HYPERLINKS  NO_COLOR
`)
}

func cmdProfiles() error {
	names, err := profile.List()
	if err != nil {
		return err
	}
	if len(names) == 0 {
		fmt.Printf("no profiles in %s/profiles\n", profile.Dir())
		names = []string{"default"}
	}
	for _, n := range names {
		p, err := profile.Load(n)
		if err != nil {
			fmt.Printf("%-12s  ERROR %v\n", n, err)
			continue
		}
		fmt.Printf("%-12s  %s  model=%s temp=%.2f ctx=%d\n",
			n, p.BaseURL, p.Model, p.Temperature, p.ContextTokens)
	}
	return nil
}

// ---------------------------------------------------------------- sessions

func cmdNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	title := fs.String("title", "", "session title")
	profileName := fs.String("profile", "default", "profile name")
	if err := fs.Parse(args); err != nil {
		return err
	}

	t := *title
	if t == "" {
		t = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}
	if t == "" {
		t = "session"
	}

	s, err := session.New(t, *profileName)
	if err != nil {
		return err
	}
	if err := session.SetCurrent(s.ID); err != nil {
		return err
	}
	fmt.Printf("%s\n", term.FileLink(os.Stdout, s.Path, s.ID, 0))
	fmt.Println(term.Dim(os.Stdout, "  active · "+s.Path))
	return nil
}

func cmdResume(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: qh resume <id|latest>")
	}
	id := args[0]
	if id == "latest" {
		var err error
		if id, err = session.Latest(); err != nil {
			return err
		}
	}
	s, err := session.Open(id)
	if err != nil {
		return err
	}
	if err := session.SetCurrent(s.ID); err != nil {
		return err
	}
	fmt.Printf("%s\n", term.FileLink(os.Stdout, s.Path, s.ID, 0))
	fmt.Println(term.Dim(os.Stdout, fmt.Sprintf("  active · %d turn%s", len(s.Turns), plural(len(s.Turns)))))
	// Resuming a damaged session should tell you, not refuse — the problems
	// may be from a hand-edit the user intends to live with.
	for _, p := range s.Problems() {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, "qh: "+p))
	}
	return nil
}

func cmdList() error {
	list, err := session.List()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Printf("no sessions in %s\n", session.Dir())
		return nil
	}
	current := session.Current()
	for _, info := range list {
		marker := "  "
		if info.ID == current {
			marker = "* "
		}
		title := info.Title
		if title == "" {
			title = "(untitled)"
		}
		if info.Damaged {
			title += "  [damaged]"
		}
		fmt.Printf("%s%-34s %s\n", marker, info.ID, title)
		fmt.Println(term.Dim(os.Stdout, fmt.Sprintf("    %d turn%s · %s · %s ago",
			info.Turns, plural(info.Turns), info.Profile,
			time.Since(info.Modified).Round(time.Minute))))
	}
	return nil
}

func cmdEnd() error {
	if err := session.ClearCurrent(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "no active session; qh ask is one-shot again")
	return nil
}

// resolveSessionID picks the session to act on: an explicit id, else the
// active one.
func resolveSessionID(explicit string) (string, error) {
	if explicit != "" {
		if explicit == "latest" {
			return session.Latest()
		}
		return explicit, nil
	}
	if id := session.Current(); id != "" {
		return id, nil
	}
	return "", errors.New("no active session (qh new, or qh resume <id>)")
}

func cmdEdit(args []string) error {
	var explicit string
	if len(args) > 0 {
		explicit = args[0]
	}
	id, err := resolveSessionID(explicit)
	if err != nil {
		return err
	}
	s, err := session.Open(id)
	if err != nil {
		return err
	}

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}

	// Hand off the terminal wholesale: the editor owns stdin/stdout until it
	// exits, and the next send re-parses whatever it wrote.
	cmd := exec.Command(editor, s.Path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", editor, err)
	}
	fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, "edited · qh redo re-sends from the edited transcript"))
	return nil
}

func cmdShow(args []string) error {
	var explicit string
	if len(args) > 0 {
		explicit = args[0]
	}
	id, err := resolveSessionID(explicit)
	if err != nil {
		return err
	}
	s, err := session.Open(id)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(data)
	return err
}

// ---------------------------------------------------------------- refs

// globalJournalPath is used for one-shot asks. Sessions get a sidecar beside
// the transcript instead.
func globalJournalPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "qh", "refs.json")
}

type refFlags struct {
	disabled *bool
	noGit    *bool
	maxBytes *int64
}

func addRefFlags(fs *flag.FlagSet) refFlags {
	return refFlags{
		disabled: fs.Bool("no-refs", false, "treat @ as literal text"),
		noGit:    fs.Bool("no-git", false, "skip git provenance lookup"),
		maxBytes: fs.Int64("max-ref-bytes", ref.DefaultMaxBytes, "per-ref size cap"),
	}
}

// resolveRefs parses and resolves refs in text, reporting problems and
// staleness on stderr. Resolution errors are surfaced but never fatal: one
// bad path must not throw away an otherwise good question.
//
// attempted reports how many refs were found, which is how the caller
// distinguishes "no refs written" from "every ref failed".
func resolveRefs(text, journalPath string, f refFlags) (res []ref.Resolved, j *ref.Journal, attempted int) {
	if *f.disabled {
		return nil, nil, 0
	}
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

	resolved, errs := r.Resolve(refs)
	for _, err := range errs {
		fmt.Fprintf(os.Stderr, "qh: ref %v\n", err)
	}
	for _, res := range resolved {
		if res.Stale == nil {
			continue
		}
		link := term.FileLink(os.Stderr, res.AbsPath, res.Display, res.Ref.Start)
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: %s changed since last seen (%s ago) — using current content",
			link, time.Since(res.Stale.LastSeen).Round(time.Second))))
	}
	return resolved, journal, len(refs)
}

func saveJournal(j *ref.Journal) {
	if err := j.Save(); err != nil {
		// A cache that will not persist is worth one line, not a failure.
		fmt.Fprintf(os.Stderr, "qh: could not save ref journal: %v\n", err)
	}
}

// dropDuplicateRefs removes anything from carried that the mandatory set
// already covers, so re-asking about the same lines does not inline them twice.
func dropDuplicateRefs(carried, mandatory []ref.Resolved) []ref.Resolved {
	if len(carried) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(mandatory))
	key := func(r ref.Resolved) string { return r.AbsPath + r.Ref.Span() }
	for _, r := range mandatory {
		seen[key(r)] = true
	}
	out := carried[:0]
	for _, r := range carried {
		if seen[key(r)] {
			continue
		}
		seen[key(r)] = true
		out = append(out, r)
	}
	return out
}

// notifyBody composes the -notify body for ask/redo: the command plus the
// session id, when one exists, so a desktop notification is useful without
// dumping the answer into it (see fireNotification in kittycmd.go).
func notifyBody(cmdName string, sess *session.Session) string {
	if sess != nil {
		return fmt.Sprintf("%s finished · session %s", cmdName, sess.ID)
	}
	return cmdName + " finished"
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// isTerminal reports whether f is attached to a terminal, used to decide
// whether reading stdin would block forever waiting on a human.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func readStdin() (string, error) {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return "", fmt.Errorf("reading stdin: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// stdinGrace is how long we wait for the first byte of piped input when the
// command already has a question in its arguments.
//
// It exists because "stdin is not a terminal" does not mean "stdin has data".
// A process started with an inherited pipe — from a script, a cron job, or an
// editor's run command — has a non-tty stdin that may never produce a byte or
// close, and reading it unconditionally hangs forever. 150 ms is far more than
// a pipe carrying an already-buffered file needs, and short enough to be
// invisible otherwise.
const stdinGrace = 150 * time.Millisecond

// readPipedInput returns piped input, waiting at most stdinGrace for it to
// start. Once bytes arrive it reads to EOF without a deadline, so a large pipe
// is never truncated.
//
// Call this only when arguments are also present. With no arguments the user
// has unambiguously piped something and the read should block indefinitely —
// `slow_command | qh` must wait for slow_command.
// The read happens on a goroutine raced against a timer, rather than via
// SetReadDeadline: os.Stdin is not registered with the runtime poller, so
// SetReadDeadline fails on it and any fallback that reads synchronously
// reintroduces the hang. Abandoning a goroutine blocked in read is safe here
// because the process is short-lived and exits moments later.
func readPipedInput() (string, error) {
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		text, err := readStdin()
		ch <- result{text, err}
	}()

	select {
	case r := <-ch:
		return r.text, r.err
	case <-time.After(stdinGrace):
		// Nothing arrived in time. The tradeoff: a producer slower than the
		// grace period loses its input to a question that was already
		// complete without it. Pipe with no arguments to wait indefinitely.
		return "", nil
	}
}

// readPrompt builds the prompt from arguments and piped input.
//
// Both are used when both are present. Taking one or the other silently
// discarded the pipe, and `cat data.csv | qh 'convert this to JSON'` then
// reached the model with an instruction and no data — which it answered
// confidently from a memorised example. Silent input loss that produces
// plausible output is the worst failure mode available, so the two are
// combined rather than one winning.
//
// Order follows the rest of the harness: material first, question last, so the
// stable part of the prompt stays at the head for the backend's prefix cache.
func readPrompt(args []string) (promptParts, error) {
	question := strings.TrimSpace(strings.Join(args, " "))

	var piped string
	if !isTerminal(os.Stdin) {
		var err error
		if question != "" {
			// A question is already present, so piped input is optional and
			// must not be allowed to block. See readPipedInput.
			piped, err = readPipedInput()
		} else {
			// Nothing else to go on: wait for the producer however long it takes.
			piped, err = readStdin()
		}
		if err != nil {
			return promptParts{}, err
		}
	}

	parts := promptParts{Typed: question, Piped: piped}
	if parts.Empty() {
		return promptParts{}, errors.New("empty prompt")
	}
	return parts, nil
}

func cmdRefs(args []string) error {
	fs := flag.NewFlagSet("refs", flag.ContinueOnError)
	rf := addRefFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	prompt, err := readPrompt(fs.Args())
	if err != nil {
		return err
	}

	resolved, journal, attempted := resolveRefs(prompt.RefSource(), globalJournalPath(), rf)
	if journal != nil {
		defer saveJournal(journal)
	}
	if len(resolved) == 0 {
		if attempted > 0 {
			return fmt.Errorf("%d ref%s found, none resolved", attempted, plural(attempted))
		}
		fmt.Fprintln(os.Stderr, "no refs in prompt")
		return nil
	}

	total := 0
	for _, res := range resolved {
		block := ref.Render(res)
		tokens := ref.EstimateTokens(block)
		total += tokens

		label := res.Display + res.Ref.Span()
		fmt.Printf("%s\n", term.FileLink(os.Stdout, res.AbsPath, label, res.Ref.Start))

		detail := fmt.Sprintf("  %d lines in file · ~%d tokens · sha %s",
			res.Lines, tokens, res.SHA256[:12])
		switch {
		case res.Git == nil:
			detail += " · not in git"
		case res.Git.Recoverable:
			detail += fmt.Sprintf(" · git blob %s recoverable", res.Git.Blob[:12])
		default:
			detail += " · uncommitted, NOT recoverable"
		}
		fmt.Println(term.Dim(os.Stdout, detail))
	}
	fmt.Println(term.Dim(os.Stdout, fmt.Sprintf("\n%d ref%s · ~%d tokens total",
		len(resolved), plural(len(resolved)), total)))
	return nil
}

// ---------------------------------------------------------------- send

type askFlags struct {
	profileName *string
	sessionID   *string
	noSession   *bool
	temp        *float64
	system      *string
	timing      *bool
	think       *bool
	notify      *bool
	emoji       *bool
	refs        refFlags
}

func addAskFlags(fs *flag.FlagSet) askFlags {
	return askFlags{
		profileName: fs.String("profile", "", "profile name"),
		sessionID:   fs.String("session", "", "target a session explicitly"),
		noSession:   fs.Bool("no-session", false, "ignore the active session"),
		temp:        fs.Float64("temp", -1, "override temperature"),
		system:      fs.String("system", "", "override system prompt"),
		timing:      fs.Bool("timing", false, "report timing on stderr"),
		think:       fs.Bool("think", false, "show reasoning tokens"),
		notify:      fs.Bool("notify", false, "desktop notification when generation finishes (needs kitty; opt-in)"),
		emoji:       fs.Bool("emoji", false, "allow emoji through (stripped by default)"),
		refs:        addRefFlags(fs),
	}
}

func cmdAsk(args []string) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	af := addAskFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	prompt, err := readPrompt(fs.Args())
	if err != nil {
		return err
	}
	return send(af, prompt, false)
}

func cmdRedo(args []string) error {
	fs := flag.NewFlagSet("redo", flag.ContinueOnError)
	af := addAskFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	return send(af, promptParts{}, true)
}

// loadSession resolves which session a send belongs to, if any.
func loadSession(af askFlags, redo bool) (*session.Session, error) {
	if *af.noSession {
		if redo {
			return nil, errors.New("redo needs a session")
		}
		return nil, nil
	}
	id := *af.sessionID
	if id == "" {
		id = session.Current()
	}
	if id == "" {
		if redo {
			return nil, errors.New("no active session to redo (qh resume <id>)")
		}
		return nil, nil
	}
	if id == "latest" {
		var err error
		if id, err = session.Latest(); err != nil {
			return nil, err
		}
	}
	return session.Open(id)
}

func send(af askFlags, prompt promptParts, redo bool) error {
	sess, err := loadSession(af, redo)
	if err != nil {
		return err
	}

	// Profile precedence: explicit flag, then the session's recorded profile,
	// then "default". A resumed session keeps its sampler settings without
	// the user having to remember them.
	profileName := *af.profileName
	if profileName == "" && sess != nil && sess.Profile != "" {
		profileName = sess.Profile
	}
	if profileName == "" {
		profileName = "default"
	}
	p, err := profile.Load(profileName)
	if err != nil {
		return err
	}
	if *af.temp >= 0 {
		p.Temperature = *af.temp
	}
	if *af.system != "" {
		p.System = *af.system
	}

	journalPath := globalJournalPath()
	if sess != nil {
		journalPath = sess.SidecarPath()
	}

	// Build the turn list for this send.
	switch {
	case redo:
		dropped := sess.TruncateForRedo()
		if _, ok := sess.LastUser(); !ok {
			return errors.New("no user turn to redo")
		}
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"redo · dropped %d assistant turn%s · re-reading refs", dropped, plural(dropped))))
	case sess != nil:
		sess.Append(provider.RoleUser, prompt.Text())
	}

	// The current turn's refs and the pinned section are mandatory. Refs from
	// earlier turns are carried: re-resolved fresh so a follow-up question
	// still sees the file, but evictable when the budget tightens. Without
	// this, "which of those is a constant?" loses the file it refers to and
	// the model answers from the names alone.
	// Refs come from what the user typed, never from captured material: an
	// `@` inside a pasted diff or Java source is content. Session history
	// stores the combined text, so carried refs are stripped the same way.
	refSource := prompt.RefSource()
	carriedSource := ""
	if sess != nil {
		last, _ := sess.LastUser()
		refSource = stripCaptured(last.Text)
		if sess.Pinned != "" {
			refSource += "\n" + sess.Pinned
		}
		var older []string
		for i, t := range sess.Turns {
			if t.Role != provider.RoleUser || i == len(sess.Turns)-1 {
				continue
			}
			older = append(older, stripCaptured(t.Text))
		}
		carriedSource = strings.Join(older, "\n")
	}

	refStart := time.Now()
	resolved, journal, _ := resolveRefs(refSource, journalPath, af.refs)
	carried, carriedJournal, _ := resolveRefs(carriedSource, journalPath, af.refs)
	carried = dropDuplicateRefs(carried, resolved)
	refDur := time.Since(refStart)
	if journal != nil {
		defer saveJournal(journal)
	}
	if carriedJournal != nil {
		defer saveJournal(carriedJournal)
	}

	// A one-shot ask has no session, so the prompt becomes the only turn.
	var turns []session.Turn
	if sess != nil {
		turns = sess.Turns
	} else {
		turns = []session.Turn{{Role: provider.RoleUser, Text: prompt.Text()}}
	}

	var sessSystem, pinned string
	if sess != nil {
		sessSystem, pinned = sess.System, sess.Pinned
	}

	prov := provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey)
	counter, saveCounts := newCounter(p, prov)
	defer saveCounts()

	built, err := assemble.Build(assemble.Input{
		SystemPrompt:  p.System,
		SessionSystem: sessSystem,
		Pinned:        pinned,
		Turns:         turns,
		Refs:          resolved,
		CarriedRefs:   carried,
		Count:         counter.Count,
		Budget:        assemble.DefaultBudget(p.ContextTokens, p.MaxTokens),
		Params: provider.Params{
			Temperature: p.Temperature,
			TopP:        p.TopP,
			TopK:        p.TopK,
			MinP:        p.MinP,
			MaxTokens:   p.MaxTokens,
			Seed:        p.Seed,
		},
	})
	if err != nil {
		return err
	}
	if built.DroppedTurns > 0 {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: dropped %d oldest turn%s to fit the context budget",
			built.DroppedTurns, plural(built.DroppedTurns))))
	}
	if built.DroppedRefs > 0 {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: dropped %d carried ref%s to fit the context budget",
			built.DroppedRefs, plural(built.DroppedRefs))))
	}
	if sess != nil {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: session %s · turn %d", sess.ID, len(sess.Turns))))
	}

	// Last chance before the history goes out as if it were real: a
	// malformed transcript (hand-edit, pre-escaping session) must not be
	// sent silently.
	if sess != nil {
		for _, p := range sess.Problems() {
			fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, "qh: "+p+" — qh edit to fix"))
		}
	}

	// Ctrl-C must stop generation and leave the partial answer on screen,
	// not discard it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sent := time.Now()
	got, streamErr := streamOnce(ctx, prov, built.Request, true, *af.think, p.AllowEmoji || *af.emoji)
	answer, usage, ttft, wrote := got.Answer, got.Usage, got.TTFT, got.Wrote

	// Persist whatever arrived, including a partial answer from Ctrl-C: tokens
	// that took real seconds to generate are worth keeping, and an obviously
	// truncated turn is easy to fix in $EDITOR.
	if sess != nil && wrote {
		sess.Append(provider.RoleAssistant, answer)
		if err := sess.Save(); err != nil {
			if errors.Is(err, session.ErrConcurrentWrite) {
				rescueAnswer(sess, answer)
			} else {
				fmt.Fprintf(os.Stderr, "qh: could not save session: %v\n", err)
			}
		}
	}

	cmdName := "ask"
	if redo {
		cmdName = "redo"
	}
	fireNotification(*af.notify, wrote, notifyBody(cmdName, sess))

	if *af.timing && wrote {
		reportTiming(timings{
			ready: refStart, sent: sent, ttft: ttft, refDur: refDur,
			nrefs: len(resolved), usage: usage, built: built,
		})
	}
	if streamErr != nil && ctx.Err() != nil {
		return context.Canceled
	}
	return streamErr
}

// rescueAnswer is called when Save hits ErrConcurrentWrite: the generation
// already happened and is on the user's screen, so losing it to a clobber
// would be worse than the duplicate-write bug itself. It writes the answer
// beside the transcript rather than into it, so nothing is lost and nothing
// is overwritten; the user reconciles by hand with `qh edit`.
func rescueAnswer(sess *session.Session, answer string) {
	dir := filepath.Dir(sess.Path)
	name := fmt.Sprintf("%s.conflict-%s.md", sess.ID, time.Now().Format("20060102-150405"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(answer), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "qh: session %s changed on disk elsewhere, AND could not save the answer anywhere: %v\n", sess.ID, err)
		fmt.Fprintln(os.Stderr, answer)
		return
	}
	fmt.Fprintf(os.Stderr, "qh: session %s was modified elsewhere; not overwriting it\n", sess.ID)
	fmt.Fprintf(os.Stderr, "qh: your answer is saved at %s — reconcile with qh edit\n", path)
}

type timings struct {
	ready  time.Time // flags parsed and profile loaded: end of startup
	sent   time.Time // request dispatched
	ttft   time.Duration
	refDur time.Duration
	nrefs  int
	usage  *provider.Usage
	built  *assemble.Result

	// Verb-only: how many generations it took, and which rung of the
	// constraint ladder the backend accepted.
	attempts   int
	constraint string
}

func reportTiming(t timings) {
	total := time.Since(t.sent)
	var b strings.Builder

	// Startup is reported at microsecond precision: it is the number that
	// decides whether qh is bindable to a key, and it lives well under 1 ms.
	fmt.Fprintf(&b, "startup %s", t.ready.Sub(start).Round(time.Microsecond))
	if t.nrefs > 0 {
		fmt.Fprintf(&b, " · %d ref%s in %s",
			t.nrefs, plural(t.nrefs), t.refDur.Round(time.Microsecond))
	}
	fmt.Fprintf(&b, " · ttft %s · total %s",
		t.ttft.Round(time.Millisecond), total.Round(time.Millisecond))

	if t.usage != nil {
		if secs := (total - t.ttft).Seconds(); secs > 0 && t.usage.CompletionTokens > 0 {
			fmt.Fprintf(&b, " · %.1f tok/s", float64(t.usage.CompletionTokens)/secs)
		}
		fmt.Fprintf(&b, " · prompt %d", t.usage.PromptTokens)
		if t.usage.CachedTokens > 0 {
			fmt.Fprintf(&b, " (%d cached)", t.usage.CachedTokens)
		}
	} else {
		b.WriteString(" · no usage reported")
	}
	if t.built != nil {
		// "est" when budgets came from the chars/4 fallback, "tok" when they
		// came from the model's own tokenizer. The distinction matters: an
		// approximate budget and an enforced one are different promises, and
		// the estimate has been measured 9% low on markdown-heavy history.
		label := "tok"
		if t.built.Estimated {
			label = "est"
		}
		fmt.Fprintf(&b, " · %s sys %d/refs %d/turns %d",
			label, t.built.SystemTokens, t.built.RefTokens, t.built.TurnTokens)
	}
	if t.constraint != "" {
		fmt.Fprintf(&b, " · constraint %s", t.constraint)
	}
	if t.attempts > 1 {
		fmt.Fprintf(&b, " · %d attempts", t.attempts)
	}
	fmt.Fprintln(os.Stderr, "\n"+term.Dim(os.Stderr, b.String()))
}
