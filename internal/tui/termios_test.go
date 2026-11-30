package tui

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Most of termios.go needs a real tty and so is exercised by hand. What is
// testable is the refusal path, which matters because the caller must be able
// to fall back to the non-interactive CLI rather than failing.

func TestIsTerminalFalseForRegularFile(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "notatty"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if IsTerminal(f) {
		t.Error("IsTerminal true for a regular file")
	}
}

func TestOpenRefusesNonTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "notatty"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	_, err = Open(f, f)
	if err == nil {
		t.Fatal("Open succeeded on a non-tty")
	}
	if !errors.Is(err, ErrNotATerminal) {
		t.Errorf("err = %v, want ErrNotATerminal so callers can fall back", err)
	}
}

// Close must be safe to call repeatedly: a defer, a signal handler and a panic
// recovery can all reach it, and a double restore must not error.
func TestCloseIsIdempotent(t *testing.T) {
	term := &Terminal{in: os.Stdin, out: os.Stdout}
	if err := term.Close(); err != nil {
		t.Fatalf("first Close = %v", err)
	}
	if err := term.Close(); err != nil {
		t.Errorf("second Close = %v, want the same nil", err)
	}
}

func TestRunRefusesWhenStdinIsNotATerminal(t *testing.T) {
	if IsTerminal(os.Stdin) {
		t.Skip("stdin is a tty here; the refusal path cannot be exercised")
	}
	called := false
	err := Run(func(*Terminal) error { called = true; return nil })
	if !errors.Is(err, ErrNotATerminal) {
		t.Errorf("Run = %v, want ErrNotATerminal", err)
	}
	if called {
		t.Error("Run invoked the callback despite having no terminal")
	}
}
