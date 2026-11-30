package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/myco-man/qwen-harness/internal/provider"
)

// Transcript shape:
//
//	---
//	profile: terse
//	created: 2026-11-24T10:00:00Z
//	---
//
//	# Title
//
//	## pinned
//	Always-sent prose. May contain @refs.
//
//	## user
//	question
//
//	## assistant
//	answer
//
// Section headings are recognised only at column 0 and only OUTSIDE fenced
// code blocks — a model that prints "## user" inside ``` must not be able to
// forge a turn boundary.

const (
	secUser      = "user"
	secAssistant = "assistant"
	secSystem    = "system"
	secPinned    = "pinned"
)

// Parse reads a transcript. Unknown sections are preserved as prose inside the
// preceding section rather than discarded, so a hand-edit cannot lose text.
func Parse(path string) (*Session, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	s := &Session{
		ID:   strings.TrimSuffix(filepath.Base(path), ".md"),
		Path: path,
	}
	// Recorded so Save can tell whether another process wrote this file
	// since we read it. Stat rather than reuse ReadFile's byte count, so
	// this reflects what the filesystem reports (and what a later Save's
	// own os.Stat will compare against) rather than what we happened to
	// read into memory.
	if st, err := os.Stat(path); err == nil {
		s.loadedModTime = st.ModTime()
		s.loadedSize = st.Size()
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	lines = s.parseFrontmatter(lines)

	var (
		section string
		buf     []string
		inFence bool
		fence   string
	)

	flush := func() {
		text := strings.TrimSpace(strings.Join(buf, "\n"))
		buf = buf[:0]
		if text == "" {
			return
		}
		switch section {
		case secUser:
			s.Turns = append(s.Turns, Turn{Role: provider.RoleUser, Text: text})
		case secAssistant:
			s.Turns = append(s.Turns, Turn{Role: provider.RoleAssistant, Text: text})
		case secSystem:
			s.System = text
		case secPinned:
			s.Pinned = text
		}
	}

	for _, line := range lines {
		// Fence tracking must come first: everything inside a fence is content.
		if marker := fenceMarker(line); marker != "" {
			if !inFence {
				inFence, fence = true, marker
			} else if strings.HasPrefix(marker, fence) {
				inFence, fence = false, ""
			}
			buf = append(buf, line)
			continue
		}

		if !inFence {
			if name, ok := sectionHeading(line); ok {
				flush()
				section = name
				continue
			}
			if section == "" && strings.HasPrefix(line, "# ") {
				s.Title = strings.TrimSpace(strings.TrimPrefix(line, "# "))
				continue
			}
		}
		// A backslash-escaped heading is always content, fenced or not: Render
		// escapes unconditionally (see escapeBody), so Parse must unescape
		// unconditionally too, rather than only outside fences.
		if core, n := stripLeadingBackslashes(line); n >= 1 {
			if _, ok := sectionHeading(core); ok {
				line = line[1:]
			}
		}
		buf = append(buf, line)
	}
	flush()

	return s, nil
}

// stripLeadingBackslashes returns line with its leading '\' run removed,
// along with how many were removed.
func stripLeadingBackslashes(line string) (string, int) {
	n := 0
	for n < len(line) && line[n] == '\\' {
		n++
	}
	return line[n:], n
}

// wouldParseAsHeading reports whether line, once any leading backslashes are
// stripped, reads as a section delimiter. It is the single predicate shared
// by Render (what needs escaping) and Parse (what needs unescaping), which is
// what keeps the two transforms exact inverses of each other.
func wouldParseAsHeading(line string) bool {
	core, _ := stripLeadingBackslashes(line)
	_, ok := sectionHeading(core)
	return ok
}

// escapeBody prefixes every line that would otherwise parse as a section
// delimiter with one more backslash than it already has, so "## user"
// becomes "\## user" and a pre-existing "\## user" becomes "\\## user". That
// shift-by-one is what Parse's "strip exactly one backslash" reverses.
//
// This runs unconditionally, including on lines a model places inside a
// fenced code block. Parse already ignores fenced headings, but Render has
// no way to know whether a later hand-edit (e.g. deleting the opening ```)
// or a parser change will leave that fence unbalanced; escaping regardless
// of fence state makes correctness independent of fence balance instead of
// relying on fences staying intact forever.
func escapeBody(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if wouldParseAsHeading(line) {
			lines[i] = "\\" + line
		}
	}
	return strings.Join(lines, "\n")
}

// Problems reports structural faults in a parsed session: things that
// indicate the transcript no longer means what it appears to mean.
// Returns nil for a healthy session.
func (s *Session) Problems() []string {
	var problems []string
	if len(s.Turns) > 0 && s.Turns[0].Role == provider.RoleAssistant {
		problems = append(problems, "turn 0 is an assistant turn with no question before it — likely a botched edit")
	}
	for i := 1; i < len(s.Turns); i++ {
		if s.Turns[i].Role == s.Turns[i-1].Role {
			problems = append(problems, fmt.Sprintf(
				"turns %d and %d are both %q — likely a forged or hand-edited turn boundary",
				i-1, i, s.Turns[i].Role))
		}
	}
	return problems
}

// fenceMarker returns the backtick or tilde run that opens or closes a fence,
// or "" when the line is not a fence delimiter.
func fenceMarker(line string) string {
	t := strings.TrimLeft(line, " ")
	for _, ch := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, ch) {
			n := 0
			for n < len(t) && t[n] == ch[0] {
				n++
			}
			return t[:n]
		}
	}
	return ""
}

// sectionHeading recognises "## user" and friends, case-insensitively, at
// column 0 only.
func sectionHeading(line string) (string, bool) {
	if !strings.HasPrefix(line, "## ") {
		return "", false
	}
	name := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "## ")))
	switch name {
	case secUser, secAssistant, secSystem, secPinned:
		return name, true
	}
	return "", false
}

// parseFrontmatter consumes a leading --- block and returns the rest.
//
// It is a deliberately tiny key: value reader rather than YAML: the keys are
// few and fixed, and a dependency here would cost the single-static-binary
// property for no gain.
func (s *Session) parseFrontmatter(lines []string) []string {
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return lines
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return lines[i+1:]
		}
		key, val, ok := strings.Cut(lines[i], ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(strings.ToLower(key))
		val = strings.TrimSpace(val)
		switch key {
		case "profile":
			s.Profile = val
		case "title":
			s.Title = val
		case "created":
			if t, err := time.Parse(time.RFC3339, val); err == nil {
				s.Created = t
			}
		}
	}
	return nil // unterminated frontmatter: treat the whole file as metadata
}

// Render writes the transcript back out. Round-tripping Parse(Render(s)) must
// preserve turns exactly, which is what lets qh rewrite a file the user edits.
func (s *Session) Render() string {
	var b strings.Builder

	b.WriteString("---\n")
	if s.Profile != "" {
		fmt.Fprintf(&b, "profile: %s\n", s.Profile)
	}
	if !s.Created.IsZero() {
		fmt.Fprintf(&b, "created: %s\n", s.Created.Format(time.RFC3339))
	}
	b.WriteString("---\n\n")

	if s.Title != "" {
		fmt.Fprintf(&b, "# %s\n\n", s.Title)
	}
	if s.System != "" {
		fmt.Fprintf(&b, "## system\n\n%s\n\n", escapeBody(s.System))
	}
	if s.Pinned != "" {
		fmt.Fprintf(&b, "## pinned\n\n%s\n\n", escapeBody(s.Pinned))
	}
	for _, t := range s.Turns {
		fmt.Fprintf(&b, "## %s\n\n%s\n\n", t.Role, escapeBody(t.Text))
	}
	return b.String()
}

// Save writes the transcript atomically, so an interrupted write cannot leave
// a half-truncated session — this file is the only copy of the conversation.
//
// It first checks the file against the ModTime/size Parse recorded at load
// time. A session built in memory (no load, e.g. New or a test helper) has a
// zero loadedModTime and skips the check entirely — there is nothing to be
// stale against.
func (s *Session) Save() error {
	return s.save(false)
}

// SaveForce writes the transcript unconditionally, skipping the concurrent-
// write check. For a caller that has decided — after showing the user what
// changed, or because the answer must not be lost — to overwrite anyway.
func (s *Session) SaveForce() error {
	return s.save(true)
}

func (s *Session) save(force bool) error {
	// Checked on size as well as ModTime: filesystem mtime granularity can be
	// coarse enough that two writes a moment apart land on the same tick, and
	// a sleep to dodge that would only make the common case slower to make
	// the rare case correct. A same-tick external write to a differently
	// sized transcript is still caught; one of exactly the same size landing
	// in the same tick is the residual gap, and vanishingly unlikely for a
	// transcript (turn text varies in length).
	if !force && !s.loadedModTime.IsZero() {
		if st, err := os.Stat(s.Path); err == nil {
			if !st.ModTime().Equal(s.loadedModTime) || st.Size() != s.loadedSize {
				return ErrConcurrentWrite
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, []byte(s.Render()), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		os.Remove(tmp)
		return err
	}

	// Record what we just wrote, so a second Save on this same Session (no
	// intervening Parse) checks against our own write rather than tripping
	// on it.
	if st, err := os.Stat(s.Path); err == nil {
		s.loadedModTime = st.ModTime()
		s.loadedSize = st.Size()
	}
	return nil
}
