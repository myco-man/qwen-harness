// Package kitty talks to a running Kitty terminal over its remote-control
// protocol: pane layout, clipboard, notifications, screen text.
//
// Kitty is a capability here, never a dependency. Every exported function
// degrades to a clear error instead of hanging or panicking when we are not
// inside Kitty, the kitty binary is missing, or remote control is off — the
// caller decides whether that is fatal or just means "skip this feature".
package kitty

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// execTimeout bounds every command this package runs. qh is bound to a
// keystroke, so a `kitty @` call that never returns (stale socket, kitty
// hung) must not hang the CLI with it.
const execTimeout = 3 * time.Second

// runCommand executes argv[0] with the remaining elements as arguments,
// feeding stdin when non-empty, and returns trimmed stdout. It is a
// package-level var so tests can replace it and exercise argv construction
// and output parsing without a real kitty on PATH.
var runCommand = func(argv []string, stdin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), execTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err == nil {
		return strings.TrimSpace(stdout.String()), nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%s: timed out after %s", argv[0], execTimeout)
	}
	// kitty's own error text (e.g. "Remote control is disabled...") lands on
	// stderr; without it a failure is just "exit status 1".
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return "", fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, msg)
	}
	return "", fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
}

var (
	// detectOnce is a pointer, not a value, so tests can swap it for a fresh
	// Once and force detect() to re-run under different env/runCommand
	// without copying (and thereby corrupting) a sync.Once.
	detectOnce = new(sync.Once)
	available  bool
	reason     string
)

// Available reports whether kitty remote control is usable: we are inside
// Kitty AND the kitty binary is on PATH AND remote control is permitted.
// Result is cached for process lifetime.
func Available() bool {
	detectOnce.Do(detect)
	return available
}

// Reason explains why Available() is false, for a user-facing error message.
// Returns "" when Available() is true.
func Reason() string {
	detectOnce.Do(detect)
	return reason
}

func detect() {
	if !insideKitty() {
		reason = "not running inside Kitty (no $KITTY_WINDOW_ID and TERM does not mention kitty)"
		return
	}
	if _, err := exec.LookPath("kitty"); err != nil {
		reason = "kitty is not on PATH"
		return
	}
	// allow_remote_control cannot be read from here (it lives in kitty.conf,
	// possibly on another machine over ssh), so we probe it: `kitty @ ls` is
	// the cheapest read-only remote-control call, and kitty's own refusal
	// message always mentions "remote control".
	if _, err := runCommand(kittyAtArgv("ls"), ""); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "remote control") {
			reason = "kitty remote control is disabled: add `allow_remote_control yes` to kitty.conf, or launch kitty with `kitty -o allow_remote_control=yes`"
		} else {
			reason = fmt.Sprintf("kitty remote control probe failed: %v", err)
		}
		return
	}
	available = true
}

func insideKitty() bool {
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return true
	}
	return strings.Contains(os.Getenv("TERM"), "kitty")
}

// unavailableErr builds the error every exported function returns when
// Available() is false, so the message is consistent and actionable
// everywhere rather than reinvented per call site.
func unavailableErr() error {
	return fmt.Errorf("kitty unavailable: %s", Reason())
}

// kittyAtArgv builds the argv for a `kitty @` remote-control call, honouring
// $KITTY_LISTEN_ON so a command reaches the right instance when more than
// one kitty is running (e.g. over ssh, or multiple OS windows with separate
// listen sockets).
func kittyAtArgv(args ...string) []string {
	argv := make([]string, 0, len(args)+4)
	argv = append(argv, "kitty", "@")
	if listen := os.Getenv("KITTY_LISTEN_ON"); listen != "" {
		argv = append(argv, "--to", listen)
	}
	return append(argv, args...)
}

// LastCommandOutput returns the output of the most recent command.
// match selects the window: "" means the focused window; MatchPreviousWindow
// means the one focused before it, which is what an overlay launched over a
// shell needs in order to read that shell's output rather than its own.
// Via `kitty @ get-text --extent=last_cmd_output`. Requires kitty shell
// integration.
func LastCommandOutput(match string) (string, error) {
	if err := validateMatch(match); err != nil {
		return "", err
	}
	if !Available() {
		return "", unavailableErr()
	}
	return runCommand(getTextArgv("last_cmd_output", match), "")
}

// ScreenText returns visible window text. match as above.
// Uses `kitty @ get-text --extent=screen`.
func ScreenText(match string) (string, error) {
	if err := validateMatch(match); err != nil {
		return "", err
	}
	if !Available() {
		return "", unavailableErr()
	}
	return runCommand(getTextArgv("screen", match), "")
}

// MatchPreviousWindow reads from the window focused before this one — the
// correct target when qh runs as a Kitty overlay.
const MatchPreviousWindow = "recent:1"

// validMatchPrefixes are the match-expression keys kitty's `--match`
// documents. Anything else is rejected here rather than handed to kitty to
// fail on later and less legibly.
var validMatchPrefixes = map[string]bool{
	"id": true, "recent": true, "title": true, "pid": true, "cwd": true,
	"num": true, "env": true, "var": true, "state": true, "neighbor": true,
}

// validateMatch checks a window-match expression before it reaches kitty.
// "" is valid: kitty's own default when --match is omitted is the focused
// window.
func validateMatch(match string) error {
	if match == "" {
		return nil
	}
	prefix, _, ok := strings.Cut(match, ":")
	if !ok || !validMatchPrefixes[prefix] {
		return fmt.Errorf(
			"kitty: invalid match expression %q (want \"\" or prefix:value, prefix one of id, recent, title, pid, cwd, num, env, var, state, neighbor)",
			match)
	}
	return nil
}

// getTextArgv builds `kitty @ get-text` argv, adding --match only when the
// caller wants a window other than the focused one. Its own function so
// argv construction stays unit-testable without a real kitty, matching the
// rest of this file.
func getTextArgv(extent, match string) []string {
	args := []string{"get-text", "--extent=" + extent}
	if match != "" {
		args = append(args, "--match", match)
	}
	return kittyAtArgv(args...)
}

// requireKitten checks the precondition for kitten-based commands (Notify,
// the clipboard functions): Kitty must be running and the kitten binary
// resolvable. This is deliberately lighter than Available() — kitten notify
// and kitten clipboard talk to the terminal directly over escape sequences,
// not the remote-control socket, so they work even when allow_remote_control
// is off.
func requireKitten() error {
	if !insideKitty() {
		return fmt.Errorf("kitty unavailable: not running inside Kitty (no $KITTY_WINDOW_ID and TERM does not mention kitty)")
	}
	if _, err := exec.LookPath("kitten"); err != nil {
		return fmt.Errorf("kitty unavailable: kitten is not on PATH")
	}
	return nil
}

// Notify shows a desktop notification via `kitten notify`. Best-effort:
// a failure to notify must never fail the caller's real work, so errors are
// returned but callers are expected to ignore them.
func Notify(title, body string) error {
	if err := requireKitten(); err != nil {
		return err
	}
	_, err := runCommand(notifyArgv(title, body), "")
	return err
}

func notifyArgv(title, body string) []string {
	if body == "" {
		return []string{"kitten", "notify", title}
	}
	return []string{"kitten", "notify", title, body}
}

// knownLocations are the --location values Split accepts. Kitty's launch
// command understands more (before, after, neighbor, ...) but qh only ever
// needs a two-pane layout, so anything else is rejected rather than passed
// through to kitty to fail on later and more confusingly.
var knownLocations = map[string]bool{
	"vsplit": true,
	"hsplit": true,
}

// Split opens a new Kitty window running argv, placed per location
// ("vsplit", "hsplit"). Returns the new window id.
func Split(location string, argv []string) (int, error) {
	if !knownLocations[location] {
		return 0, fmt.Errorf("kitty: unknown split location %q (want vsplit or hsplit)", location)
	}
	if !Available() {
		return 0, unavailableErr()
	}
	out, err := runCommand(launchArgv("--location="+location, argv), "")
	if err != nil {
		return 0, err
	}
	return parseWindowID(out)
}

// Overlay opens argv as an overlay window over the current one.
func Overlay(argv []string) (int, error) {
	if !Available() {
		return 0, unavailableErr()
	}
	out, err := runCommand(launchArgv("--type=overlay", argv), "")
	if err != nil {
		return 0, err
	}
	return parseWindowID(out)
}

// launchArgv builds `kitty @ launch` argv for Split and Overlay. placement is
// the one flag that differs between them ("--location=..." / "--type=overlay");
// everything else is shared.
func launchArgv(placement string, argv []string) []string {
	out := kittyAtArgv("launch", placement, "--cwd=current")
	if len(argv) > 0 {
		out = append(out, "--")
		out = append(out, argv...)
	}
	return out
}

// parseWindowID extracts the integer window id `kitty @ launch` prints on
// stdout. It is its own function because that output is the one part of
// Split/Overlay we can unit-test without a real kitty.
func parseWindowID(out string) (int, error) {
	out = strings.TrimSpace(out)
	id, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("kitty: unexpected launch output %q: %w", out, err)
	}
	return id, nil
}

// SetTitle sets the focused window's title.
func SetTitle(title string) error {
	if !Available() {
		return unavailableErr()
	}
	_, err := runCommand(kittyAtArgv("set-window-title", title), "")
	return err
}

// ReadClipboard returns the system clipboard via `kitten clipboard --get-clipboard`.
func ReadClipboard() (string, error) {
	if err := requireKitten(); err != nil {
		return "", err
	}
	return runCommand([]string{"kitten", "clipboard", "--get-clipboard"}, "")
}

// WriteClipboard puts text on the system clipboard.
func WriteClipboard(text string) error {
	if err := requireKitten(); err != nil {
		return err
	}
	_, err := runCommand([]string{"kitten", "clipboard"}, text)
	return err
}
