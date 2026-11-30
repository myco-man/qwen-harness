package main

import (
	"strings"
	"testing"

	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/sanitize"
	"github.com/myco-man/qwen-harness/internal/tui"
)

// Drive the REPL's delta handling with a scripted stream and check nothing is
// lost. This is the one path `qh ask` does not share.
func TestHandleDeltaKeepsWholeAnswer(t *testing.T) {
	long := strings.Repeat("Captain, the sea hums with a low steady rhythm. ", 12)

	a := &app{
		prof:    profile.Profile{},
		emoji:   &sanitize.Filter{},
		entries: []tui.Entry{{Role: tui.RoleUser, Text: "q"}, {Role: tui.RoleAssistant}},
	}
	a.streamIdx = 1 // as startGeneration sets it
	a.streaming = true

	// Feed it in small chunks, as SSE does.
	for i := 0; i < len(long); i += 7 {
		end := i + 7
		if end > len(long) {
			end = len(long)
		}
		a.handleDelta(delta{text: long[i:end]})
	}
	a.handleDelta(delta{done: true})

	got := a.entries[a.streamIdx].Text
	if got != strings.TrimSpace(long) {
		t.Errorf("lost text.\n got %d chars ending %q\nwant %d chars ending %q",
			len(got), got[max(0, len(got)-30):],
			len(strings.TrimSpace(long)), strings.TrimSpace(long)[len(strings.TrimSpace(long))-30:])
	}
}

// A notice arriving mid-stream must not steal the assistant entry that
// streaming text is being written into.
func TestNoticeDuringStreamingDoesNotTruncateTheAnswer(t *testing.T) {
	a := &app{
		prof:    profile.Profile{},
		emoji:   &sanitize.Filter{},
		entries: []tui.Entry{{Role: tui.RoleUser, Text: "q"}, {Role: tui.RoleAssistant}},
	}
	a.streamIdx = 1
	a.streaming = true

	a.handleDelta(delta{text: "first half "})
	a.say("a harness notice arrived mid-stream")
	a.handleDelta(delta{text: "second half"})
	a.handleDelta(delta{done: true})

	var answer string
	for _, e := range a.entries {
		if e.Role == tui.RoleAssistant {
			answer = e.Text
		}
	}
	if !strings.Contains(answer, "second half") {
		t.Errorf("answer lost text after a notice: %q", answer)
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
