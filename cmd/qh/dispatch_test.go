package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// A bare question must reach ask, while a mistyped command must not become a
// generation about its own typo.
func TestLooksLikePrompt(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"multi-word question", []string{"tell", "me", "a", "story"}, true},
		{"two words", []string{"why", "slow"}, true},
		{"quoted sentence", []string{"what is a mutex"}, true},
		{"leading flag", []string{"-timing", "what", "is", "x"}, true},
		{"flag alone", []string{"-timing"}, true},

		{"single mistyped command", []string{"lsit"}, false},
		{"single word", []string{"frobnicate"}, false},
		{"empty", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := looksLikePrompt(tt.args); got != tt.want {
				t.Errorf("looksLikePrompt(%q) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

// Both argv and a pipe must reach the model. Taking one or the other silently
// discarded the pipe, and `cat data.csv | qh 'convert this'` then produced a
// confident answer about data the model never saw.
func TestReadPromptCombinesArgsAndStdin(t *testing.T) {
	withStdin(t, "name,hp\nGoblin,7\n", func() {
		parts, err := readPrompt([]string{"convert", "to", "JSON"})
		if err != nil {
			t.Fatal(err)
		}
		got := parts.Text()
		if !strings.Contains(got, "Goblin,7") {
			t.Errorf("piped data missing from prompt:\n%s", got)
		}
		if !strings.Contains(got, "convert to JSON") {
			t.Errorf("question missing from prompt:\n%s", got)
		}
		// Material first, question last, matching the rest of the harness.
		if strings.Index(got, "Goblin") > strings.Index(got, "convert to JSON") {
			t.Errorf("question precedes the material:\n%s", got)
		}
		// Refs may only come from what the user typed.
		if strings.Contains(parts.RefSource(), "Goblin") {
			t.Errorf("RefSource includes captured material: %q", parts.RefSource())
		}
	})
}

func TestReadPromptStdinAlone(t *testing.T) {
	withStdin(t, "just the data", func() {
		parts, err := readPrompt(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := parts.Text(); got != "just the data" {
			t.Errorf("got %q, want the piped text verbatim", got)
		}
	})
}

func TestReadPromptEmptyPipeFallsBackToArgs(t *testing.T) {
	withStdin(t, "", func() {
		parts, err := readPrompt([]string{"a", "question"})
		if err != nil {
			t.Fatal(err)
		}
		if got := parts.Text(); got != "a question" {
			t.Errorf("got %q, want %q", got, "a question")
		}
	})
}

func TestReadPromptRejectsNothing(t *testing.T) {
	withStdin(t, "   \n", func() {
		if _, err := readPrompt(nil); err == nil {
			t.Error("want an error when there is neither argv nor input")
		}
	})
}

// withStdin replaces os.Stdin with a pipe carrying content, which is how the
// non-tty branch gets exercised.
func withStdin(t *testing.T, content string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = orig; r.Close() }()

	go func() {
		w.WriteString(content)
		w.Close()
	}()
	fn()
}

// "stdin is not a terminal" does not mean "stdin has data". A process started
// with an inherited pipe has a non-tty stdin that may never produce a byte,
// and reading it unconditionally hung qh forever.
func TestReadPipedInputDoesNotBlockOnAnIdlePipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = orig; w.Close(); r.Close() }()
	// w is deliberately left open and silent: a writer exists but sends
	// nothing, which is the case that hung.

	done := make(chan string, 1)
	go func() {
		got, _ := readPipedInput()
		done <- got
	}()

	select {
	case got := <-done:
		if got != "" {
			t.Errorf("got %q from an idle pipe, want empty", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readPipedInput blocked on an idle pipe")
	}
}

func TestReadPipedInputReturnsDataThatIsReady(t *testing.T) {
	withStdin(t, "piped payload", func() {
		got, err := readPipedInput()
		if err != nil {
			t.Fatal(err)
		}
		if got != "piped payload" {
			t.Errorf("got %q, want the payload", got)
		}
	})
}
