package main

import "testing"

func TestParseSlash(t *testing.T) {
	tests := []struct {
		in       string
		wantName string
		wantArg  string
		wantOK   bool
	}{
		{"/help", "/help", "", true},
		{"/new my session", "/new", "my session", true},
		{"  /list  ", "/list", "", true},
		{"/pin house conventions apply", "/pin", "house conventions apply", true},

		// Not commands.
		{"what is a mutex", "", "", false},
		{"", "", "", false},
		// A bare slash is far more likely the start of a path than a mistake.
		{"/", "", "", false},
		// A path must not be mistaken for a command.
		{"/home/sa1a/notes.md", "", "", false},
		{"/usr/bin/env is where", "", "", false},
	}
	for _, tt := range tests {
		got, ok := parseSlash(tt.in)
		if ok != tt.wantOK {
			t.Errorf("parseSlash(%q) ok = %v, want %v", tt.in, ok, tt.wantOK)
			continue
		}
		if ok && (got.Name != tt.wantName || got.Arg != tt.wantArg) {
			t.Errorf("parseSlash(%q) = %q/%q, want %q/%q",
				tt.in, got.Name, got.Arg, tt.wantName, tt.wantArg)
		}
	}
}

func TestKnownSlash(t *testing.T) {
	for _, name := range []string{"/help", "/new", "/redo", "/quit", "/pin"} {
		if !knownSlash(name) {
			t.Errorf("knownSlash(%q) = false", name)
		}
	}
	for _, name := range []string{"/nope", "/hel", ""} {
		if knownSlash(name) {
			t.Errorf("knownSlash(%q) = true", name)
		}
	}
}

// Completing an ambiguous prefix must do nothing rather than guess: silently
// picking one of several commands is worse than leaving the text alone.
func TestCompleteSlash(t *testing.T) {
	tests := map[string]string{
		"/he":   "/help",
		"/q":    "/quit",
		"/pi":   "/pin",
		"/ed":   "/edit",
		"/ve":   "/verbs",
		"/nope": "",
		"":      "",
		"help":  "",
		// /redo, /refs and /resume all begin "/re".
		"/re": "",
	}
	for prefix, want := range tests {
		if got := completeSlash(prefix); got != want {
			t.Errorf("completeSlash(%q) = %q, want %q", prefix, got, want)
		}
	}
}

func TestHelpTextCoversEveryCommand(t *testing.T) {
	text := slashHelpText()
	for _, h := range slashHelp {
		if !contains(text, h[0]) {
			t.Errorf("help text omits %q", h[0])
		}
	}
	// The key bindings matter as much as the commands in a TUI.
	for _, key := range []string{"ctrl-c", "pgup", "enter"} {
		if !contains(text, key) {
			t.Errorf("help text omits the %q binding", key)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}
