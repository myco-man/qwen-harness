package main

import "strings"

// Captured material — piped stdin, a terminal grab — is wrapped in these
// markers so it is visibly separate from the user's own words, both to the
// model and to the ref resolver.
const (
	captureHeader = "Input:\n---\n"
	captureFooter = "\n---\n"
)

// promptParts separates what the user typed from material captured on their
// behalf.
//
// The distinction is load-bearing, not cosmetic. Refs resolve against the
// TYPED part only: an `@` inside captured material is content, not a request
// to read a file. Without that split, `git diff | qh review` parsed `@@ -10,7
// +10,7 @@` hunk headers as refs, and Java or Python source parsed
// `@Override` and `@staticmethod` the same way. The visible symptom was noisy
// stderr; the dangerous one was that a captured token matching a real
// filename would splice that unrelated file into the prompt.
type promptParts struct {
	Typed string // from argv
	Piped string // from stdin or a terminal capture
}

// Text is what gets sent: material first, question last, so the stable part
// of the prompt stays at the head for the backend's prefix cache.
func (p promptParts) Text() string {
	switch {
	case p.Piped != "" && p.Typed != "":
		return captureHeader + p.Piped + captureFooter + "\n" + p.Typed
	case p.Piped != "":
		return p.Piped
	default:
		return p.Typed
	}
}

// RefSource is the text refs may be parsed out of.
func (p promptParts) RefSource() string { return p.Typed }

// Empty reports whether there is nothing to send.
func (p promptParts) Empty() bool {
	return strings.TrimSpace(p.Typed) == "" && strings.TrimSpace(p.Piped) == ""
}

// stripCaptured removes captured blocks from text.
//
// Needed because a session turn stores the *combined* prompt, so by the time
// refs are carried forward from history the captured material is embedded in
// it. Without this, piped Java code reviewed in turn one would have its
// annotations parsed as refs on every later turn.
func stripCaptured(text string) string {
	var b strings.Builder
	rest := text
	for {
		i := strings.Index(rest, captureHeader)
		if i < 0 {
			b.WriteString(rest)
			return b.String()
		}
		b.WriteString(rest[:i])
		after := rest[i+len(captureHeader):]
		j := strings.Index(after, captureFooter)
		if j < 0 {
			// An unterminated block means everything after it is captured.
			return b.String()
		}
		rest = after[j+len(captureFooter):]
	}
}
