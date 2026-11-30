// Phase 4: Kitty integration. Every command here degrades to a clear error
// or a silent no-op when Kitty's remote control is unavailable — see
// internal/term's doc comment for the house rule. qh must stay fully usable
// in any terminal; Kitty only makes it nicer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/myco-man/qwen-harness/internal/assemble"
	"github.com/myco-man/qwen-harness/internal/kitty"
	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/session"
	"github.com/myco-man/qwen-harness/internal/term"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// ---------------------------------------------------------------- explain

// explainSource names where the captured text comes from. The zero value is
// deliberately not a valid source: callers go through selectExplainSource.
type explainSource int

const (
	explainStdin explainSource = iota
	explainClip
	explainScreen
	explainLastOutput
)

// selectExplainSource decides where to read captured text from. Pure over
// its inputs so the precedence rule is testable without a terminal or a
// running Kitty.
//
// stdin wins unconditionally when piped: `make 2>&1 | qh explain` has to
// work in any terminal, Kitty or not, which means Kitty is never even
// consulted in that case.
func selectExplainSource(stdinPiped, clip, screen bool) explainSource {
	switch {
	case stdinPiped:
		return explainStdin
	case clip:
		return explainClip
	case screen:
		return explainScreen
	default:
		return explainLastOutput
	}
}

// fetchExplainSource retrieves the captured text for the chosen source.
// match selects the window for explainScreen/explainLastOutput (see
// explainFromMatch); it is unused by the other two sources.
//
// explainClip does NOT gate on kitty.Available(): ReadClipboard goes through
// `kitten clipboard`, which talks to the terminal over escape sequences, not
// the remote-control socket, so it works even with allow_remote_control off
// (see internal/kitty's requireKitten doc comment). explainScreen and
// explainLastOutput genuinely need remote control, via `kitty @ get-text`.
func fetchExplainSource(src explainSource, match string) (string, error) {
	switch src {
	case explainStdin:
		return readStdin()
	case explainClip:
		return kitty.ReadClipboard()
	case explainScreen:
		if !kitty.Available() {
			return "", fmt.Errorf("-screen needs kitty remote control: %s", kitty.Reason())
		}
		return kitty.ScreenText(match)
	default:
		if !kitty.Available() {
			return "", fmt.Errorf(
				"qh explain needs kitty remote control (%s); pipe the output instead, e.g. make 2>&1 | qh explain",
				kitty.Reason())
		}
		return kitty.LastCommandOutput(match)
	}
}

// explainFromMatch maps the -from flag to the kitty window-match expression.
// Pure so the mapping is testable without flag parsing or a running Kitty.
func explainFromMatch(from string) (string, error) {
	switch from {
	case "focused":
		return "", nil
	case "previous":
		return kitty.MatchPreviousWindow, nil
	default:
		return "", fmt.Errorf(`qh explain: -from must be "focused" or "previous", got %q`, from)
	}
}

const explainDefaultQuestion = "Explain what this terminal output means and whether anything needs fixing."

// buildExplainPrompt assembles the text sent to the model from the captured
// output and the user's question. The captured text is fenced so the model
// never mistakes it for instructions, and the question comes last: the
// harness keeps volatile content at the tail of the prompt for prompt-cache
// reasons (see internal/assemble's doc comment), and a question is the most
// volatile part of this command.
func buildExplainPrompt(captured, question string) string {
	captured = strings.TrimRight(captured, "\n")
	question = strings.TrimSpace(question)
	if question == "" {
		question = explainDefaultQuestion
	}
	var b strings.Builder
	b.WriteString("Captured terminal output:\n---\n")
	b.WriteString(captured)
	b.WriteString("\n---\n\n")
	b.WriteString(question)
	return b.String()
}

// cmdExplain is the headline feature: grab the last command's output (or an
// alternative source) and ask about it. It behaves like a verb — one-shot,
// no session — because a diagnostic question about terminal output has
// nothing to do with whatever conversation happens to be active.
func cmdExplain(args []string) error {
	fs := flag.NewFlagSet("explain", flag.ContinueOnError)
	profileName := fs.String("profile", "default", "profile name")
	timing := fs.Bool("timing", false, "report timing on stderr")
	think := fs.Bool("think", false, "show reasoning tokens")
	screen := fs.Bool("screen", false, "use the visible screen instead of the last command's output")
	clip := fs.Bool("clip", false, "use the clipboard instead of the last command's output")
	emoji := fs.Bool("emoji", false, "allow emoji through (stripped by default)")
	from := fs.String("from", "previous",
		`which window to read from, "focused" or "previous": the overlay `+
			`keybinding in docs/kitty.conf is the primary way this runs, and an `+
			`overlay's own window is never the output you meant, so previous is `+
			`the default; running qh explain directly in a shell wants -from focused`)
	rf := addRefFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	question := strings.TrimSpace(strings.Join(fs.Args(), " "))

	match, err := explainFromMatch(*from)
	if err != nil {
		return err
	}

	src := selectExplainSource(!isTerminal(os.Stdin), *clip, *screen)
	captured, err := fetchExplainSource(src, match)
	if err != nil {
		return err
	}
	captured = strings.TrimSpace(captured)
	if captured == "" {
		return errors.New("qh explain: nothing captured")
	}

	body := buildExplainPrompt(captured, question)

	p, err := profile.Load(*profileName)
	if err != nil {
		return err
	}

	// Prefer a verb named "explain" so the prompt wrapping it stays
	// user-editable in $EDITOR; a built-in default keeps the command useful
	// with zero setup.
	system := p.System
	prompt := body
	if verb.Exists("explain") {
		v, err := verb.Load("explain")
		if err != nil {
			return err
		}
		applyVerbPreset(&p, v)
		if v.Think != nil {
			*think = *v.Think
		}
		system = firstNonEmpty(v.System, p.System)
		prompt = v.Render(body)
	}

	refStart := time.Now()
	// The captured terminal text is material, not a ref source: a stack
	// trace full of @annotations would otherwise be parsed for file refs.
	resolved, journal, _ := resolveRefs(question, globalJournalPath(), rf)
	refDur := time.Since(refStart)
	if journal != nil {
		defer saveJournal(journal)
	}

	prov := provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey)
	counter, saveCounts := newCounter(p, prov)
	defer saveCounts()

	built, err := assemble.Build(assemble.Input{
		SystemPrompt: system,
		Turns:        []session.Turn{{Role: provider.RoleUser, Text: prompt}},
		Refs:         resolved,
		Count:        counter.Count,
		Budget:       assemble.DefaultBudget(p.ContextTokens, p.MaxTokens),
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sent := time.Now()
	got, streamErr := streamOnce(ctx, prov, built.Request, true, *think, p.AllowEmoji || *emoji)
	if *timing && got.Wrote {
		reportTiming(timings{
			ready: refStart, sent: sent, ttft: got.TTFT, refDur: refDur,
			nrefs: len(resolved), usage: got.Usage, built: built,
		})
	}
	if streamErr != nil && ctx.Err() != nil {
		return context.Canceled
	}
	return streamErr
}

// ---------------------------------------------------------------- pane

// paneArgv decides what to run in the new pane: an explicit -cmd always
// wins; otherwise the editor on the active session's transcript, which is
// the one default useful without any extra setup — `qh redo` already
// re-reads the file, so edits made in the pane take effect on the next send
// with nothing to wire up. Pure so it is testable without a real Kitty.
func paneArgv(explicitCmd, editor, transcriptPath string) ([]string, error) {
	if explicitCmd != "" {
		return []string{"sh", "-c", explicitCmd}, nil
	}
	if transcriptPath == "" {
		return nil, errors.New("qh pane: no active session for the default payload (qh new, or qh resume <id>); use -cmd for something else")
	}
	if editor == "" {
		editor = "vi"
	}
	return []string{editor, transcriptPath}, nil
}

func cmdPane(args []string) error {
	fs := flag.NewFlagSet("pane", flag.ContinueOnError)
	location := fs.String("location", "vsplit", "split location: vsplit or hsplit")
	cmdline := fs.String("cmd", "", "run this instead of the default ($EDITOR on the active session)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *location != "vsplit" && *location != "hsplit" {
		return fmt.Errorf("qh pane: -location must be vsplit or hsplit, got %q", *location)
	}
	if !kitty.Available() {
		return fmt.Errorf("qh pane needs kitty remote control: %s", kitty.Reason())
	}

	var transcriptPath string
	if id := session.Current(); id != "" {
		if s, err := session.Open(id); err == nil {
			transcriptPath = s.Path
		}
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}

	argv, err := paneArgv(*cmdline, editor, transcriptPath)
	if err != nil {
		return err
	}

	id, err := kitty.Split(*location, argv)
	if err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf("pane opened · window %d", id)))
	return nil
}

// ---------------------------------------------------------------- notify

// cmdNotify wraps kitty.Notify for use from scripts and long-running verbs.
// A notification is never load-bearing, so absence of Kitty is silent
// success, not an error.
//
// Deliberately does NOT gate on kitty.Available(): that checks remote
// control, but kitty.Notify goes through `kitten notify`, which talks to the
// terminal over OSC escape sequences and works even with
// allow_remote_control off — which it is, by design, on a setup that grants
// remote control per-window instead (see docs/kitty.conf). Gating here would
// make `qh notify` a silent no-op on exactly that setup.
func cmdNotify(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: qh notify <title> [body...]")
	}
	title := args[0]
	body := strings.Join(args[1:], " ")
	_ = kitty.Notify(title, body) // best-effort: a failed desktop notification is not a failed command
	return nil
}

// fireNotification sends the best-effort -notify desktop notification shared
// by ask/redo/verbs. Fires only when a generation actually produced output,
// never affects exit status (the error is deliberately discarded), and -
// same reasoning as cmdNotify above - never consults kitty.Available().
func fireNotification(requested, wrote bool, body string) {
	if !requested || !wrote {
		return
	}
	_ = kitty.Notify("qh", body)
}
