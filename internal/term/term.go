// Package term emits terminal escapes when, and only when, they will be read
// by a terminal that understands them.
//
// Kitty is a capability here, never a dependency: every function degrades to
// plain text elsewhere, and to plain text whenever output is redirected.
package term

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
)

var (
	once     sync.Once
	hostname string
)

func host() string {
	once.Do(func() {
		h, err := os.Hostname()
		if err != nil {
			h = "localhost"
		}
		hostname = h
	})
	return hostname
}

// IsKitty reports whether we are running inside Kitty.
func IsKitty() bool {
	if os.Getenv("KITTY_WINDOW_ID") != "" {
		return true
	}
	return strings.Contains(os.Getenv("TERM"), "kitty")
}

// IsTTY reports whether f is a character device. Escapes must never reach a
// pipe or a file: `qh refs > notes.md` has to stay readable.
func IsTTY(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// Styled reports whether escapes should be emitted to f. NO_COLOR is honoured
// for styling; hyperlinks are checked separately since they are not colour.
func Styled(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return IsTTY(f)
}

// Hyperlinks reports whether OSC 8 should be emitted to f.
//
// Terminals that do not understand OSC 8 mostly ignore it, but some print the
// payload, so this stays conservative: Kitty, or an explicit opt-in.
func Hyperlinks(f *os.File) bool {
	if !IsTTY(f) {
		return false
	}
	if os.Getenv("QH_FORCE_HYPERLINKS") != "" {
		return true
	}
	return IsKitty()
}

// FileURI builds a file:// URI for an absolute path, with Kitty's #line
// fragment so a click can land on the right line.
func FileURI(abs string, line int) string {
	u := url.URL{Scheme: "file", Host: host(), Path: abs}
	s := u.String()
	if line > 0 {
		s += fmt.Sprintf("#%d", line)
	}
	return s
}

// Link wraps text in an OSC 8 hyperlink, or returns text unchanged when the
// destination terminal would not understand one.
func Link(f *os.File, uri, text string) string {
	if !Hyperlinks(f) {
		return text
	}
	return "\x1b]8;;" + uri + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

// FileLink renders a clickable path. The label is what the user sees, the
// absolute path is what the terminal opens.
func FileLink(f *os.File, abs, label string, line int) string {
	return Link(f, FileURI(abs, line), label)
}

// Dim wraps text in the dim attribute when styling is appropriate.
func Dim(f *os.File, text string) string {
	if !Styled(f) {
		return text
	}
	return "\x1b[2m" + text + "\x1b[0m"
}
