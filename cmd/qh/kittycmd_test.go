package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myco-man/qwen-harness/internal/session"
)

// The question must come last (prompt-cache tail convention, see
// internal/assemble) and the captured text must be clearly delimited so the
// model does not mistake terminal output for instructions.
func TestBuildExplainPromptQuestionIsLast(t *testing.T) {
	got := buildExplainPrompt("panic: nil pointer\ngoroutine 1 [running]:", "why did this crash?")

	capIdx := strings.Index(got, "panic: nil pointer")
	qIdx := strings.Index(got, "why did this crash?")
	if capIdx == -1 || qIdx == -1 {
		t.Fatalf("missing captured text or question: %q", got)
	}
	if qIdx < capIdx {
		t.Errorf("question appears before captured text: %q", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(got), "why did this crash?") {
		t.Errorf("question is not the tail of the prompt: %q", got)
	}
}

func TestBuildExplainPromptDelimitsCapturedText(t *testing.T) {
	got := buildExplainPrompt("some output", "what happened")
	if !strings.Contains(got, "---\nsome output\n---") {
		t.Errorf("captured text not fenced: %q", got)
	}
}

// With no question given, the command must still produce something askable
// instead of sending an empty turn.
func TestBuildExplainPromptDefaultsQuestion(t *testing.T) {
	got := buildExplainPrompt("some output", "")
	if !strings.Contains(got, explainDefaultQuestion) {
		t.Errorf("empty question did not fall back to the default: %q", got)
	}
}

func TestBuildExplainPromptTrimsTrailingNewlines(t *testing.T) {
	got := buildExplainPrompt("some output\n\n\n", "q")
	if strings.Contains(got, "output\n\n\n") {
		t.Errorf("trailing newlines from captured text leaked through: %q", got)
	}
}

// Source selection precedence: stdin piped > -clip > -screen > last output.
// stdin must win unconditionally so `make 2>&1 | qh explain` never touches
// Kitty, regardless of which other flags happen to be set.
func TestSelectExplainSourcePrecedence(t *testing.T) {
	tests := []struct {
		name                     string
		stdinPiped, clip, screen bool
		want                     explainSource
	}{
		{"default is last output", false, false, false, explainLastOutput},
		{"screen flag alone", false, false, true, explainScreen},
		{"clip flag alone", false, true, false, explainClip},
		{"clip beats screen", false, true, true, explainClip},
		{"stdin beats clip", true, true, false, explainStdin},
		{"stdin beats screen", true, false, true, explainStdin},
		{"stdin beats everything", true, true, true, explainStdin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectExplainSource(tt.stdinPiped, tt.clip, tt.screen)
			if got != tt.want {
				t.Errorf("selectExplainSource(%v, %v, %v) = %v, want %v",
					tt.stdinPiped, tt.clip, tt.screen, got, tt.want)
			}
		})
	}
}

// -cmd always wins over the default payload.
func TestPaneArgvExplicitCmd(t *testing.T) {
	got, err := paneArgv("echo hi", "nvim", "/sessions/x.md")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"sh", "-c", "echo hi"}
	if len(got) != len(want) {
		t.Fatalf("paneArgv = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("paneArgv[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// Without -cmd, the default payload is $EDITOR on the active session's
// transcript, falling back to vi when $EDITOR is unset.
func TestPaneArgvDefaultUsesEditorOnTranscript(t *testing.T) {
	got, err := paneArgv("", "nvim", "/sessions/x.md")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"nvim", "/sessions/x.md"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("paneArgv = %v, want %v", got, want)
	}
}

func TestPaneArgvDefaultEditorFallsBackToVi(t *testing.T) {
	got, err := paneArgv("", "", "/sessions/x.md")
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != "vi" {
		t.Errorf("paneArgv[0] = %q, want %q", got[0], "vi")
	}
}

// No active session and no -cmd must fail clearly rather than launching a
// pane with nothing useful to run.
func TestPaneArgvNoSessionNoCmdIsAnError(t *testing.T) {
	_, err := paneArgv("", "nvim", "")
	if err == nil {
		t.Fatal("want an error when there is no session and no -cmd")
	}
}

// -from's default (previous) matters: the overlay keybinding in
// docs/kitty.conf is the primary invocation path, and an overlay's own
// window is never the output the user meant (Finding 3).
func TestExplainFromMatch(t *testing.T) {
	tests := []struct {
		from    string
		want    string
		wantErr bool
	}{
		{"previous", "recent:1", false},
		{"focused", "", false},
		{"bogus", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.from, func(t *testing.T) {
			got, err := explainFromMatch(tt.from)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("explainFromMatch(%q) = %q, nil; want error", tt.from, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("explainFromMatch(%q) returned error: %v", tt.from, err)
			}
			if got != tt.want {
				t.Errorf("explainFromMatch(%q) = %q, want %q", tt.from, got, tt.want)
			}
		})
	}
}

// -notify must only fire when a generation actually produced output, and
// never when it was not requested.
func TestFireNotificationGating(t *testing.T) {
	// Neither requested nor wrote, and wrote-without-requested, must not
	// reach kitty.Notify at all; there is no seam to observe that directly
	// from this package, so this only pins the early-return contract: no
	// panic, regardless of a non-Kitty environment.
	fireNotification(false, false, "irrelevant")
	fireNotification(false, true, "irrelevant")
	fireNotification(true, false, "irrelevant")
}

// cmdNotify must not consult kitty.Available(): that checks remote control,
// but kitten notify works over OSC escapes even when remote control is off
// (Finding 1). This is the regression test: Available() would be false here
// because `kitty` itself is absent from PATH, while `kitten` (all Notify
// actually needs) is present and we are "inside kitty" per env — if cmdNotify
// still gated on Available(), the sentinel below would never be written.
func TestCmdNotifyDoesNotGateOnAvailable(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "fired")
	// Redirection is a shell builtin, not an external command, so PATH can
	// stay confined to this one fake directory — no real `kitty` (this
	// machine may genuinely have one) leaking in and spoiling the premise
	// that Available() is false here only because `kitty` is missing.
	script := "#!/bin/sh\n> " + sentinel + "\n"
	if err := os.WriteFile(filepath.Join(dir, "kitten"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("KITTY_WINDOW_ID", "1")

	if err := cmdNotify([]string{"title", "body"}); err != nil {
		t.Fatalf("cmdNotify returned error %v, want nil (best-effort)", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("kitten notify was never invoked — cmdNotify still gating on kitty.Available()? %v", err)
	}
}

func TestNotifyBody(t *testing.T) {
	t.Run("with session", func(t *testing.T) {
		got := notifyBody("ask", &session.Session{ID: "abc123"})
		want := "ask finished · session abc123"
		if got != want {
			t.Errorf("notifyBody = %q, want %q", got, want)
		}
	})

	t.Run("one-shot, no session", func(t *testing.T) {
		got := notifyBody("ask", nil)
		want := "ask finished"
		if got != want {
			t.Errorf("notifyBody = %q, want %q", got, want)
		}
	})
}
