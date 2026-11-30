package tui

import (
	"bytes"
	"strings"
	"testing"
)

func newTestScreen(w, h int) *Screen { return NewScreen(w, h, &bytes.Buffer{}) }

// Snapshot assertions are the whole reason the screen is a cell grid: layout
// can be verified without a terminal.
func TestRenderBasicFrame(t *testing.T) {
	s := newTestScreen(40, 10)
	e := NewEditor()
	typeKeys(e, "what is viscosity")

	Render(s, View{
		Entries: []Entry{
			{Role: RoleUser, Text: "hello"},
			{Role: RoleAssistant, Text: "Hi there."},
		},
		Editor: e,
		Status: Status{Session: "2026-11-24-test", Turns: 2, Profile: "default",
			ContextUsed: 120, ContextTotal: 8192},
	})

	rows := s.Snapshot()
	joined := strings.Join(rows, "\n")

	if !strings.Contains(joined, "› hello") {
		t.Errorf("user entry missing or unprefixed:\n%s", joined)
	}
	if !strings.Contains(joined, "Hi there.") {
		t.Errorf("assistant entry missing:\n%s", joined)
	}
	if !strings.Contains(joined, "what is viscosity") {
		t.Errorf("input not drawn:\n%s", joined)
	}
	if !strings.Contains(rows[len(rows)-1], "2026-11-24-test") {
		t.Errorf("status line = %q", rows[len(rows)-1])
	}
	if !strings.Contains(rows[len(rows)-1], "8192") {
		t.Errorf("context budget not shown: %q", rows[len(rows)-1])
	}
	// There must be a separator rule between transcript and input.
	if !strings.Contains(joined, "─") {
		t.Error("no separator rule drawn")
	}
}

func TestRenderPlacesCursorAfterPrompt(t *testing.T) {
	s := newTestScreen(40, 8)
	e := NewEditor()
	typeKeys(e, "abc")
	Render(s, View{Editor: e})

	// The prompt is two columns wide, so a 3-rune buffer puts the cursor at 5.
	if s.cursorX != 5 {
		t.Errorf("cursorX = %d, want 5 (prompt width 2 + 3 runes)", s.cursorX)
	}
}

func TestRenderCursorTracksWideRunes(t *testing.T) {
	s := newTestScreen(40, 8)
	e := NewEditor()
	typeKeys(e, "日本")
	Render(s, View{Editor: e})
	// Two double-width runes advance four columns.
	if s.cursorX != 2+4 {
		t.Errorf("cursorX = %d, want 6", s.cursorX)
	}
}

func TestRenderMultiLineInputGrowsPane(t *testing.T) {
	s := newTestScreen(40, 12)
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: "one\ntwo\nthree"})
	Render(s, View{Editor: e})

	rows := s.Snapshot()
	joined := strings.Join(rows, "\n")
	for _, want := range []string{"one", "two", "three"} {
		if !strings.Contains(joined, want) {
			t.Errorf("input line %q not drawn:\n%s", want, joined)
		}
	}
	// The cursor sits on the final line of the buffer.
	if s.cursorY != len(rows)-2 {
		t.Errorf("cursorY = %d, want %d (last input row)", s.cursorY, len(rows)-2)
	}
}

// A long paste must not swallow the transcript entirely.
func TestInputPaneIsCapped(t *testing.T) {
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: strings.Repeat("line\n", 50)})
	if got := renderedInputHeight(e, 40); got > maxInputRows {
		t.Errorf("input height = %d, want at most %d", got, maxInputRows)
	}
}

// Typing at the bottom of a buffer taller than the pane must stay visible.
func TestInputFollowsCursorWhenTallerThanPane(t *testing.T) {
	s := newTestScreen(40, 16)
	e := NewEditor()
	var b strings.Builder
	for i := 0; i < 20; i++ {
		b.WriteString("row\n")
	}
	b.WriteString("LAST")
	e.Handle(Key{Type: KeyPaste, Text: b.String()})

	Render(s, View{Editor: e})
	if !strings.Contains(strings.Join(s.Snapshot(), "\n"), "LAST") {
		t.Error("the cursor's line is not visible in an over-tall buffer")
	}
}

func TestScrollbackShowsOlderLinesAndAnIndicator(t *testing.T) {
	s := newTestScreen(40, 10)
	var entries []Entry
	for i := 0; i < 30; i++ {
		entries = append(entries, Entry{Role: RoleAssistant, Text: "entry " + string(rune('a'+i%26))})
	}

	// Following the tail: the newest entry is visible.
	Render(s, View{Entries: entries, Editor: NewEditor()})
	tail := strings.Join(s.Snapshot(), "\n")
	if !strings.Contains(tail, "entry d") { // 30th entry, index 29 -> 'd'
		t.Errorf("tail view missing the newest entry:\n%s", tail)
	}
	if strings.Contains(tail, "scrolled back") {
		t.Error("indicator shown while following the tail")
	}

	// Scrolled back: older content, and a visible warning that output is not
	// being followed.
	Render(s, View{Entries: entries, Editor: NewEditor(), Scroll: 20})
	back := strings.Join(s.Snapshot(), "\n")
	if !strings.Contains(back, "scrolled back") {
		t.Errorf("no scrollback indicator:\n%s", back)
	}
}

func TestScrollClampsBeyondBounds(t *testing.T) {
	s := newTestScreen(40, 10)
	entries := []Entry{{Role: RoleAssistant, Text: "only"}}
	// Scrolling far past the start must not panic or render garbage.
	Render(s, View{Entries: entries, Editor: NewEditor(), Scroll: 9999})
	if len(s.Snapshot()) != 10 {
		t.Error("frame height changed")
	}
}

func TestStatusShowsEstimatedVsExact(t *testing.T) {
	s := newTestScreen(60, 6)
	Render(s, View{Editor: NewEditor(), Status: Status{
		ContextUsed: 100, ContextTotal: 1000, Estimated: true,
	}})
	if !strings.Contains(s.Snapshot()[5], "est 100/1000") {
		t.Errorf("status = %q, want an 'est' label", s.Snapshot()[5])
	}

	Render(s, View{Editor: NewEditor(), Status: Status{
		ContextUsed: 100, ContextTotal: 1000,
	}})
	if !strings.Contains(s.Snapshot()[5], "tok 100/1000") {
		t.Errorf("status = %q, want a 'tok' label", s.Snapshot()[5])
	}
}

func TestStatusMessageOverridesReadout(t *testing.T) {
	s := newTestScreen(60, 6)
	Render(s, View{Editor: NewEditor(), Status: Status{
		Session: "some-session", Message: "transcript was modified elsewhere",
	}})
	row := s.Snapshot()[5]
	if !strings.Contains(row, "modified elsewhere") {
		t.Errorf("status = %q, want the message", row)
	}
	if strings.Contains(row, "some-session") {
		t.Errorf("status = %q; a message should replace the normal readout", row)
	}
}

func TestStatusShowsStreaming(t *testing.T) {
	s := newTestScreen(60, 6)
	Render(s, View{Editor: NewEditor(), Status: Status{Streaming: true}})
	if !strings.Contains(s.Snapshot()[5], "ctrl-c to stop") {
		t.Errorf("status = %q, want the interrupt hint while streaming", s.Snapshot()[5])
	}
}

// A terminal can be made absurdly small; the frame must stay drawable.
func TestRenderSurvivesTinyTerminal(t *testing.T) {
	for _, dims := range [][2]int{{1, 1}, {2, 2}, {1, 3}, {5, 3}, {80, 2}} {
		s := newTestScreen(dims[0], dims[1])
		e := NewEditor()
		typeKeys(e, "hello")
		Render(s, View{
			Entries: []Entry{{Role: RoleUser, Text: "a longer entry than fits"}},
			Editor:  e,
			Status:  Status{Session: "s", ContextUsed: 1, ContextTotal: 2},
		})
		if got := len(s.Snapshot()); got != dims[1] {
			t.Errorf("%dx%d: snapshot has %d rows", dims[0], dims[1], got)
		}
		w, h := s.Size()
		if s.cursorX >= w+1 || s.cursorY >= h {
			t.Errorf("%dx%d: cursor at %d,%d is off-screen", dims[0], dims[1], s.cursorX, s.cursorY)
		}
	}
}

func TestWrapWords(t *testing.T) {
	tests := []struct {
		in    string
		width int
		want  []string
	}{
		{"one two three", 20, []string{"one two three"}},
		{"one two three", 7, []string{"one two", "three"}},
		{"", 10, []string{""}},
		// A word longer than the line is broken, not allowed to overflow.
		{"supercalifragilistic", 10, []string{"supercalif", "ragilistic"}},
	}
	for _, tt := range tests {
		got := wrapWords(tt.in, tt.width)
		if len(got) != len(tt.want) {
			t.Fatalf("wrapWords(%q, %d) = %v, want %v", tt.in, tt.width, got, tt.want)
		}
		for i := range tt.want {
			if got[i] != tt.want[i] {
				t.Errorf("wrapWords(%q, %d)[%d] = %q, want %q", tt.in, tt.width, i, got[i], tt.want[i])
			}
		}
	}
}

func TestWrapBlockHonoursNewlinesAndLeavesCodeAlone(t *testing.T) {
	got := wrapBlock("prose line\n\n    indented code that is quite long indeed", 20)
	if got[0] != "prose line" {
		t.Errorf("line 0 = %q", got[0])
	}
	if got[1] != "" {
		t.Errorf("blank line not preserved: %q", got[1])
	}
	// Indented text is clipped rather than reflowed, so code survives.
	if strings.HasPrefix(got[2], "    indented") == false {
		t.Errorf("code line reflowed: %q", got[2])
	}
	if len(got) != 3 {
		t.Errorf("got %d lines, want 3: %v", len(got), got)
	}
}

func TestTranscriptLinesIndentsWrappedContinuations(t *testing.T) {
	lines := TranscriptLines([]Entry{
		{Role: RoleUser, Text: "a question long enough to wrap across lines"},
	}, 20)
	if !strings.HasPrefix(lines[0].Text, userPrefix) {
		t.Errorf("first line = %q, want the prompt prefix", lines[0].Text)
	}
	if len(lines) < 2 {
		t.Fatal("expected the text to wrap")
	}
	// Continuations align under the text, not under the prefix.
	if !strings.HasPrefix(lines[1].Text, "  ") {
		t.Errorf("continuation = %q, want it indented", lines[1].Text)
	}
}

func TestTranscriptLinesSeparatesEntries(t *testing.T) {
	lines := TranscriptLines([]Entry{
		{Role: RoleUser, Text: "q"},
		{Role: RoleAssistant, Text: "a"},
	}, 40)
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3 (q, blank, a): %v", len(lines), lines)
	}
	if lines[1].Text != "" {
		t.Errorf("no blank line between entries: %q", lines[1].Text)
	}
}

func TestNoticeEntriesAreMarkedAndDimmed(t *testing.T) {
	lines := TranscriptLines([]Entry{{Role: RoleNotice, Text: "session was modified"}}, 40)
	if !strings.HasPrefix(lines[0].Text, noticePrefix) {
		t.Errorf("notice = %q, want a marker prefix", lines[0].Text)
	}
	if !lines[0].Style.Dim {
		t.Error("notice not dimmed")
	}
}

// Pane allocation is the arithmetic that broke first, so it gets checked
// directly across every awkward height rather than only through Render.
func TestAllocate(t *testing.T) {
	tests := []struct {
		h, wantInput int
		want         panes
	}{
		// Input wins when there is room for nothing else: a pane you cannot
		// type into makes the program unusable.
		{1, 1, panes{input: 1}},
		{2, 1, panes{input: 1, status: 1}},
		{3, 1, panes{input: 1, status: 1, rule: 1}},
		// A tall buffer may take the rule's row but never the status line.
		{3, 50, panes{input: 2, status: 1}},
		{4, 1, panes{input: 1, status: 1, rule: 1, transcript: 1}},
		{10, 1, panes{input: 1, status: 1, rule: 1, transcript: 7}},
		{10, 3, panes{input: 3, status: 1, rule: 1, transcript: 5}},
		// A tall input is capped so the transcript keeps at least one row.
		{10, 50, panes{input: 7, status: 1, rule: 1, transcript: 1}},
		{5, 50, panes{input: 2, status: 1, rule: 1, transcript: 1}},
		// Degenerate heights must still produce a usable input row.
		{0, 1, panes{input: 1}},
		{2, 50, panes{input: 1, status: 1}},
	}
	for _, tt := range tests {
		got := allocate(tt.h, tt.wantInput)
		if got != tt.want {
			t.Errorf("allocate(%d, %d) = %+v, want %+v", tt.h, tt.wantInput, got, tt.want)
		}
		total := got.transcript + got.rule + got.input + got.status
		if h := maxInt(tt.h, 1); total != h {
			t.Errorf("allocate(%d, %d) totals %d rows, want exactly %d",
				tt.h, tt.wantInput, total, h)
		}
		if got.input < 1 {
			t.Errorf("allocate(%d, %d) left no input row", tt.h, tt.wantInput)
		}
	}
}
