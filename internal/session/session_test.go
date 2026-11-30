package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myco-man/qwen-harness/internal/provider"
)

func writeTranscript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseSections(t *testing.T) {
	path := writeTranscript(t, `---
profile: terse
created: 2026-11-24T10:00:00Z
---

# My Title

## system

be terse

## pinned

house conventions apply. See @docs/decisions.md

## user

first question

## assistant

first answer

## user

second question
`)

	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "My Title" {
		t.Errorf("Title = %q", s.Title)
	}
	if s.Profile != "terse" {
		t.Errorf("Profile = %q", s.Profile)
	}
	if s.Created.IsZero() {
		t.Error("Created not parsed")
	}
	if s.System != "be terse" {
		t.Errorf("System = %q", s.System)
	}
	if !strings.Contains(s.Pinned, "@docs/decisions.md") {
		t.Errorf("Pinned = %q", s.Pinned)
	}
	if len(s.Turns) != 3 {
		t.Fatalf("got %d turns, want 3: %+v", len(s.Turns), s.Turns)
	}
	want := []Turn{
		{provider.RoleUser, "first question"},
		{provider.RoleAssistant, "first answer"},
		{provider.RoleUser, "second question"},
	}
	for i := range want {
		if s.Turns[i] != want[i] {
			t.Errorf("turn %d = %+v, want %+v", i, s.Turns[i], want[i])
		}
	}
}

// A model that prints "## user" inside a fenced block must not be able to
// forge a turn boundary. Without fence tracking this splits into extra turns
// and silently corrupts the conversation.
func TestParseIgnoresHeadingsInsideFences(t *testing.T) {
	path := writeTranscript(t, `## user

how do I write a transcript?

## assistant

Like this:

`+"```"+`markdown
## user

injected question

## assistant

injected answer
`+"```"+`

That is the format.
`)

	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("got %d turns, want 2 — fenced headings forged a boundary:\n%+v", len(s.Turns), s.Turns)
	}
	if !strings.Contains(s.Turns[1].Text, "injected question") {
		t.Error("fenced content was lost from the assistant turn")
	}
	if !strings.HasSuffix(s.Turns[1].Text, "That is the format.") {
		t.Errorf("assistant turn truncated at the fence:\n%s", s.Turns[1].Text)
	}
}

func TestParseHandlesTildeFences(t *testing.T) {
	path := writeTranscript(t, `## user

q

## assistant

~~~
## user
not a turn
~~~
`)
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("got %d turns, want 2: %+v", len(s.Turns), s.Turns)
	}
}

// Headings must be recognised at column 0 only, so indented prose that
// happens to read like a heading stays prose.
func TestParseRequiresColumnZeroHeading(t *testing.T) {
	path := writeTranscript(t, "## user\n\nq\n\n## assistant\n\n  ## user\n\nstill the answer\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("got %d turns, want 2: %+v", len(s.Turns), s.Turns)
	}
}

// Round-tripping is what makes saving safe: qh rewrites a file the user edits,
// so Render must produce something Parse reads back identically.
func TestRoundTrip(t *testing.T) {
	original := &Session{
		ID:      "test",
		Title:   "Round Trip",
		Profile: "terse",
		Created: time.Now().Truncate(time.Second),
		System:  "be terse",
		Pinned:  "pinned note with @a/b.ts:1-10",
		Turns: []Turn{
			{provider.RoleUser, "one"},
			{provider.RoleAssistant, "two\n\nwith a blank line"},
			{provider.RoleUser, "three"},
		},
	}
	original.Path = filepath.Join(t.TempDir(), "rt.md")
	if err := original.Save(); err != nil {
		t.Fatal(err)
	}

	back, err := Parse(original.Path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Title != original.Title {
		t.Errorf("Title %q != %q", back.Title, original.Title)
	}
	if back.Profile != original.Profile {
		t.Errorf("Profile %q != %q", back.Profile, original.Profile)
	}
	if back.System != original.System {
		t.Errorf("System %q != %q", back.System, original.System)
	}
	if back.Pinned != original.Pinned {
		t.Errorf("Pinned %q != %q", back.Pinned, original.Pinned)
	}
	if len(back.Turns) != len(original.Turns) {
		t.Fatalf("got %d turns, want %d", len(back.Turns), len(original.Turns))
	}
	for i := range original.Turns {
		if back.Turns[i] != original.Turns[i] {
			t.Errorf("turn %d = %+v, want %+v", i, back.Turns[i], original.Turns[i])
		}
	}
}

// A transcript whose content contains a fence must survive a round trip too,
// since model answers are full of code blocks.
func TestRoundTripWithFencedContent(t *testing.T) {
	s := &Session{
		Path: filepath.Join(t.TempDir(), "f.md"),
		Turns: []Turn{
			{provider.RoleUser, "show me"},
			{provider.RoleAssistant, "here:\n\n```go\nfunc main() {}\n```\n\ndone"},
		},
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	back, err := Parse(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Turns) != 2 {
		t.Fatalf("got %d turns, want 2: %+v", len(back.Turns), back.Turns)
	}
	if back.Turns[1].Text != s.Turns[1].Text {
		t.Errorf("fenced turn changed:\n got %q\nwant %q", back.Turns[1].Text, s.Turns[1].Text)
	}
}

func TestTranscriptHoldsNoFileContent(t *testing.T) {
	s := &Session{
		Path:  filepath.Join(t.TempDir(), "n.md"),
		Turns: []Turn{{provider.RoleUser, "explain @src/core/derive.ts:1-60"}},
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "@src/core/derive.ts:1-60") {
		t.Error("ref pointer missing from transcript")
	}
	// The whole design rests on this: pointers, not bytes.
	if len(data) > 400 {
		t.Errorf("transcript is %d bytes for one short turn; content may be inlined", len(data))
	}
}

func TestTruncateForRedo(t *testing.T) {
	tests := []struct {
		name        string
		turns       []Turn
		wantDropped int
		wantLast    provider.Role
	}{
		{
			name: "drops one trailing assistant",
			turns: []Turn{
				{provider.RoleUser, "q"},
				{provider.RoleAssistant, "a"},
			},
			wantDropped: 1,
			wantLast:    provider.RoleUser,
		},
		{
			name: "drops consecutive trailing assistants",
			turns: []Turn{
				{provider.RoleUser, "q"},
				{provider.RoleAssistant, "a1"},
				{provider.RoleAssistant, "a2"},
			},
			wantDropped: 2,
			wantLast:    provider.RoleUser,
		},
		{
			name:        "nothing to drop when user is last",
			turns:       []Turn{{provider.RoleUser, "q"}},
			wantDropped: 0,
			wantLast:    provider.RoleUser,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &Session{Turns: tt.turns}
			if got := s.TruncateForRedo(); got != tt.wantDropped {
				t.Errorf("dropped %d, want %d", got, tt.wantDropped)
			}
			if len(s.Turns) == 0 {
				t.Fatal("all turns dropped")
			}
			if last := s.Turns[len(s.Turns)-1].Role; last != tt.wantLast {
				t.Errorf("last role = %q, want %q", last, tt.wantLast)
			}
		})
	}
}

func TestLastUser(t *testing.T) {
	s := &Session{Turns: []Turn{
		{provider.RoleUser, "first"},
		{provider.RoleAssistant, "answer"},
		{provider.RoleUser, "second"},
	}}
	got, ok := s.LastUser()
	if !ok {
		t.Fatal("LastUser not found")
	}
	if got.Text != "second" {
		t.Errorf("LastUser = %q, want %q", got.Text, "second")
	}

	empty := &Session{Turns: []Turn{{provider.RoleAssistant, "a"}}}
	if _, ok := empty.LastUser(); ok {
		t.Error("LastUser found a user turn where there is none")
	}
}

func TestNewAndListAndCurrent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_SESSION_DIR", filepath.Join(dir, "sessions"))
	t.Setenv("QH_SESSION", "")

	a, err := New("First Session", "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.Path); err != nil {
		t.Fatalf("transcript not written: %v", err)
	}
	if !strings.Contains(a.ID, "first-session") {
		t.Errorf("ID = %q, want a slug of the title", a.ID)
	}

	// A second session with the same title must not collide.
	b, err := New("First Session", "default")
	if err != nil {
		t.Fatal(err)
	}
	if b.ID == a.ID {
		t.Fatalf("duplicate ID %q", b.ID)
	}

	list, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d sessions, want 2", len(list))
	}

	if err := SetCurrent(b.ID); err != nil {
		t.Fatal(err)
	}
	if got := Current(); got != b.ID {
		t.Errorf("Current = %q, want %q", got, b.ID)
	}
	latest, err := Latest()
	if err != nil {
		t.Fatal(err)
	}
	if latest == "" {
		t.Error("Latest returned empty")
	}
	if err := ClearCurrent(); err != nil {
		t.Fatal(err)
	}
	if got := Current(); got != "" {
		t.Errorf("Current = %q after ClearCurrent, want empty", got)
	}
	// Clearing twice must not fail.
	if err := ClearCurrent(); err != nil {
		t.Errorf("second ClearCurrent: %v", err)
	}
}

func TestQHSessionEnvOverridesCurrent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_SESSION_DIR", filepath.Join(dir, "sessions"))
	if err := SetCurrent("stored-id"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QH_SESSION", "env-id")
	if got := Current(); got != "env-id" {
		t.Errorf("Current = %q, want the env override", got)
	}
}

func TestSidecarPath(t *testing.T) {
	s := &Session{Path: "/x/y/2026-01-01-foo.md"}
	if got := s.SidecarPath(); got != "/x/y/2026-01-01-foo.refs.json" {
		t.Errorf("SidecarPath = %q", got)
	}
}

func TestSlug(t *testing.T) {
	tests := map[string]string{
		"Hello World":           "hello-world",
		"  spaces  ":            "spaces",
		"Mixed/Chars!@#":        "mixed-chars",
		"":                      "",
		"---":                   "",
		strings.Repeat("a", 60): strings.Repeat("a", 40),
	}
	for in, want := range tests {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseUnterminatedFrontmatter(t *testing.T) {
	// Must not panic or produce garbage turns.
	path := writeTranscript(t, "---\nprofile: x\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Profile != "x" {
		t.Errorf("Profile = %q", s.Profile)
	}
	if len(s.Turns) != 0 {
		t.Errorf("got %d turns, want 0", len(s.Turns))
	}
}

func TestParseCRLF(t *testing.T) {
	path := writeTranscript(t, "## user\r\n\r\nquestion\r\n\r\n## assistant\r\n\r\nanswer\r\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("got %d turns, want 2: %+v", len(s.Turns), s.Turns)
	}
	if strings.Contains(s.Turns[0].Text, "\r") {
		t.Error("carriage returns survived into turn text")
	}
}

func TestParseNoFrontmatter(t *testing.T) {
	path := writeTranscript(t, "## user\n\njust a question\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 1 || s.Turns[0].Text != "just a question" {
		t.Errorf("turns = %+v", s.Turns)
	}
}

func TestParseMissingFile(t *testing.T) {
	if _, err := Parse(filepath.Join(t.TempDir(), "nope.md")); err == nil {
		t.Error("want error for missing transcript")
	}
}

// Empty sections must not become empty turns, since hand-editing leaves them
// behind routinely.
func TestParseSkipsEmptySections(t *testing.T) {
	path := writeTranscript(t, "## user\n\nq\n\n## assistant\n\n\n## user\n\nq2\n")
	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Turns) != 2 {
		t.Fatalf("got %d turns, want 2 (the empty assistant dropped): %+v", len(s.Turns), s.Turns)
	}
}

// roundTrip saves s, re-parses it, and returns the result. It is the shape
// every escaping test below reduces to: Parse(Render(s)).
func roundTrip(t *testing.T, s *Session) *Session {
	t.Helper()
	s.Path = filepath.Join(t.TempDir(), "rt.md")
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	back, err := Parse(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	return back
}

// A turn body containing an unescaped delimiter-looking line must not forge a
// turn boundary. This is the corruption bug: a model asked to demonstrate the
// transcript format emits "## User" / "## Assistant" unfenced, and without
// escaping that shreds one answer into many fake turns.
func TestRoundTripEscapesHeadingLookingContent(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{"user", "## User"},
		{"assistant", "## assistant"},
		{"system", "## System"},
		{"pinned", "## Pinned"},
		{"mixed case", "## UsEr"},
		{"trailing spaces", "## User  "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := "before\n\n" + tt.line + "\n\nafter"
			s := &Session{Turns: []Turn{
				{provider.RoleUser, "q"},
				{provider.RoleAssistant, text},
			}}
			back := roundTrip(t, s)
			if len(back.Turns) != 2 {
				t.Fatalf("got %d turns, want 2 — heading-looking content forged a boundary:\n%+v", len(back.Turns), back.Turns)
			}
			if back.Turns[1].Text != text {
				t.Errorf("turn text = %q, want %q", back.Turns[1].Text, text)
			}
		})
	}
}

// A line that is already escaped on the way in (e.g. a hand-edit, or a prior
// Render) must still round-trip to exactly itself, not accumulate backslashes.
func TestRoundTripPreEscapedContent(t *testing.T) {
	text := "before\n\n\\## user\n\nafter"
	s := &Session{Turns: []Turn{
		{provider.RoleUser, "q"},
		{provider.RoleAssistant, text},
	}}
	back := roundTrip(t, s)
	if len(back.Turns) != 2 {
		t.Fatalf("got %d turns, want 2: %+v", len(back.Turns), back.Turns)
	}
	if back.Turns[1].Text != text {
		t.Errorf("turn text = %q, want %q", back.Turns[1].Text, text)
	}
}

// Escaping must be a fixed point in effect: rendering and reparsing an
// already-escaped file must not add a second layer of backslashes.
func TestDoubleRoundTripIsIdempotent(t *testing.T) {
	s := &Session{Turns: []Turn{
		{provider.RoleUser, "q"},
		{provider.RoleAssistant, "before\n\n## User\n\n\\## user\n\nafter"},
	}}
	once := roundTrip(t, s)
	twice := roundTrip(t, once)
	if len(once.Turns) != len(twice.Turns) {
		t.Fatalf("turn count changed on second round trip: %d vs %d", len(once.Turns), len(twice.Turns))
	}
	for i := range once.Turns {
		if once.Turns[i] != twice.Turns[i] {
			t.Errorf("turn %d changed on second round trip: %+v vs %+v", i, once.Turns[i], twice.Turns[i])
		}
	}
}

// The actual content that corrupted a live session: a model, asked to
// demonstrate the transcript format, printed a multi-speaker dialogue using
// unfenced "## User" / "## Assistant" headings inside its own answer. That
// single answer must stay one assistant turn.
func TestRoundTripRegressionForgedDialogue(t *testing.T) {
	forged := `## User
Hi Professor! Can you explain turbulence?

## Assistant
Absolutely! Turbulence is chaotic, irregular flow.

## User
So is it just about speed?

## Assistant
Not just speed — the Reynolds number matters too.`

	s := &Session{Turns: []Turn{
		{provider.RoleUser, `Write a short dialogue formatted with "## User" and "## Assistant" headings.`},
		{provider.RoleAssistant, forged},
	}}
	back := roundTrip(t, s)
	if len(back.Turns) != 2 {
		t.Fatalf("got %d turns, want 2 — the model's own text was parsed as real turn boundaries:\n%+v", len(back.Turns), back.Turns)
	}
	if back.Turns[1].Role != provider.RoleAssistant {
		t.Errorf("second turn role = %q, want assistant", back.Turns[1].Role)
	}
	if back.Turns[1].Text != forged {
		t.Errorf("assistant turn text changed:\ngot  %q\nwant %q", back.Turns[1].Text, forged)
	}
}

func TestProblemsDetectsConsecutiveSameRole(t *testing.T) {
	s := &Session{Turns: []Turn{
		{provider.RoleUser, "q1"},
		{provider.RoleUser, "q2"},
		{provider.RoleAssistant, "a1"},
		{provider.RoleAssistant, "a2"},
	}}
	problems := s.Problems()
	if len(problems) != 2 {
		t.Fatalf("got %d problems, want 2: %v", len(problems), problems)
	}
}

func TestProblemsHealthySessionIsNil(t *testing.T) {
	s := &Session{Turns: []Turn{
		{provider.RoleUser, "q"},
		{provider.RoleAssistant, "a"},
		{provider.RoleUser, "q2"},
	}}
	if problems := s.Problems(); problems != nil {
		t.Errorf("Problems() = %v, want nil for a healthy session", problems)
	}
}

// A botched hand-edit can leave an answer with no question before it, which is
// the other signature of a damaged transcript besides a forged boundary.
func TestProblemsDetectsLeadingAssistantTurn(t *testing.T) {
	s := &Session{Turns: []Turn{
		{provider.RoleAssistant, "an answer to nothing"},
		{provider.RoleUser, "q"},
	}}
	probs := s.Problems()
	if len(probs) != 1 {
		t.Fatalf("got %d problems, want 1: %v", len(probs), probs)
	}
	if !strings.Contains(probs[0], "turn 0") {
		t.Errorf("problem does not name the turn: %q", probs[0])
	}
}

// Two qh processes on one session both load N turns, both append, both write
// N+1 — and the second silently discards the first's turn. Atomic rename stops
// corruption but not loss, so Save must refuse rather than clobber.
func TestSaveRefusesAfterExternalModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.md")
	seed := &Session{Path: path, Turns: []Turn{{provider.RoleUser, "first"}}}
	if err := seed.Save(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}

	// Another process writes in the meantime. The content differs in length as
	// well as mtime, because filesystem timestamp granularity can be coarse
	// enough for two quick writes to share a tick.
	other := &Session{Path: path, Turns: []Turn{
		{provider.RoleUser, "first"},
		{provider.RoleAssistant, "an answer written by the other process"},
	}}
	if err := other.SaveForce(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	loaded.Append(provider.RoleAssistant, "our answer")
	err = loaded.Save()
	if !errors.Is(err, ErrConcurrentWrite) {
		t.Fatalf("Save err = %v, want ErrConcurrentWrite", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("Save clobbered the other process's turns despite returning an error")
	}
	if strings.Contains(string(after), "our answer") {
		t.Error("our turn reached the file; the refusal did not hold")
	}
}

func TestSaveForceOverwritesDeliberately(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.md")
	seed := &Session{Path: path, Turns: []Turn{{provider.RoleUser, "first"}}}
	if err := seed.Save(); err != nil {
		t.Fatal(err)
	}
	loaded, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}

	other := &Session{Path: path, Turns: []Turn{{provider.RoleUser, "theirs"}}}
	if err := other.SaveForce(); err != nil {
		t.Fatal(err)
	}

	loaded.Append(provider.RoleAssistant, "ours")
	if err := loaded.SaveForce(); err != nil {
		t.Fatalf("SaveForce = %v, want nil", err)
	}
	back, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Turns) != 2 {
		t.Fatalf("got %d turns, want 2", len(back.Turns))
	}
}

// The check must not fire when nothing else wrote: a false positive would make
// every ordinary second turn fail.
func TestSaveSucceedsWithoutExternalModification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.md")
	s := &Session{Path: path, Turns: []Turn{{provider.RoleUser, "first"}}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	// Load, append, save — the ordinary flow, repeated, which also proves Save
	// refreshes its own snapshot rather than going stale against itself.
	for i := 0; i < 3; i++ {
		loaded, err := Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		loaded.Append(provider.RoleUser, fmt.Sprintf("turn %d", i))
		if err := loaded.Save(); err != nil {
			t.Fatalf("iteration %d: Save = %v, want nil", i, err)
		}
	}
	back, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Turns) != 4 {
		t.Errorf("got %d turns, want 4", len(back.Turns))
	}
}

// A Session built in memory has no recorded mtime, so the check must be
// skipped rather than treating "no snapshot" as "stale".
func TestInMemorySessionSavesWithoutSnapshot(t *testing.T) {
	s := &Session{
		Path:  filepath.Join(t.TempDir(), "new.md"),
		Turns: []Turn{{provider.RoleUser, "q"}},
	}
	if err := s.Save(); err != nil {
		t.Fatalf("Save on a fresh in-memory session = %v, want nil", err)
	}
	// And a second save of the same object must still work: the first one
	// recorded a snapshot, and nothing else has touched the file.
	s.Append(provider.RoleAssistant, "a")
	if err := s.Save(); err != nil {
		t.Fatalf("second Save = %v, want nil", err)
	}
}
