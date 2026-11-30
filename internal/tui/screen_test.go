package tui

import (
	"bytes"
	"strings"
	"testing"
)

func TestWriteAndSnapshot(t *testing.T) {
	s := NewScreen(10, 3, &bytes.Buffer{})
	s.WriteString(0, 0, "hello", DefaultStyle)
	s.WriteString(2, 1, "world", DefaultStyle)

	got := s.Snapshot()
	want := []string{"hello", "  world", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// Layout computes positions from a terminal size that can change underneath
// it, so an out-of-bounds write must be dropped rather than panic.
func TestOutOfBoundsWritesAreDropped(t *testing.T) {
	s := NewScreen(5, 2, &bytes.Buffer{})
	s.Set(-1, 0, 'x', DefaultStyle)
	s.Set(0, -1, 'x', DefaultStyle)
	s.Set(99, 0, 'x', DefaultStyle)
	s.Set(0, 99, 'x', DefaultStyle)
	for i, row := range s.Snapshot() {
		if row != "" {
			t.Errorf("row %d = %q, want empty", i, row)
		}
	}
}

func TestWriteStringClipsAtRightEdge(t *testing.T) {
	s := NewScreen(5, 1, &bytes.Buffer{})
	s.WriteString(0, 0, "abcdefghij", DefaultStyle)
	if got := s.Snapshot()[0]; got != "abcde" {
		t.Errorf("got %q, want %q", got, "abcde")
	}
}

func TestWriteStringStopsAtNewline(t *testing.T) {
	s := NewScreen(10, 2, &bytes.Buffer{})
	s.WriteString(0, 0, "one\ntwo", DefaultStyle)
	if got := s.Snapshot()[0]; got != "one" {
		t.Errorf("got %q, want %q", got, "one")
	}
	if got := s.Snapshot()[1]; got != "" {
		t.Errorf("row 1 = %q; WriteString must not wrap on its own", got)
	}
}

// The diff is what makes this approach viable rather than an optimisation, so
// it gets a direct test: an unchanged screen must emit no cell writes.
func TestFlushEmitsNothingWhenUnchanged(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(20, 3, &buf)
	s.WriteString(0, 0, "stable", DefaultStyle)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	first := buf.Len()
	if first == 0 {
		t.Fatal("first flush wrote nothing")
	}

	buf.Reset()
	s.Clear()
	s.WriteString(0, 0, "stable", DefaultStyle)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Only cursor positioning and show/hide remain; no text should be redrawn.
	if strings.Contains(buf.String(), "stable") {
		t.Errorf("redrew unchanged text: %q", buf.String())
	}
}

func TestFlushRedrawsOnlyChangedCells(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(20, 1, &buf)
	s.WriteString(0, 0, "aaaaa", DefaultStyle)
	s.Flush()

	buf.Reset()
	s.Clear()
	s.WriteString(0, 0, "aaXaa", DefaultStyle)
	s.Flush()

	out := buf.String()
	if !strings.Contains(out, "X") {
		t.Fatalf("changed cell not written: %q", out)
	}
	// The unchanged 'a's must not be re-emitted.
	if strings.Count(out, "a") != 0 {
		t.Errorf("rewrote unchanged cells: %q", out)
	}
}

// After a resize the terminal has reflowed its own contents, so diffing
// against what we last drew would leave stale cells behind.
func TestResizeForcesFullRedraw(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(20, 2, &buf)
	s.WriteString(0, 0, "content", DefaultStyle)
	s.Flush()

	buf.Reset()
	s.Resize(30, 3)
	s.WriteString(0, 0, "content", DefaultStyle)
	s.Flush()

	if !strings.Contains(buf.String(), "content") {
		t.Error("resize did not force a repaint of identical content")
	}
	if w, h := s.Size(); w != 30 || h != 3 {
		t.Errorf("size = %dx%d, want 30x3", w, h)
	}
}

func TestResizeClampsToAtLeastOne(t *testing.T) {
	s := NewScreen(10, 10, &bytes.Buffer{})
	s.Resize(0, -5)
	if w, h := s.Size(); w < 1 || h < 1 {
		t.Errorf("size = %dx%d, want both at least 1", w, h)
	}
	// And it must still be usable rather than panicking on the next write.
	s.Set(0, 0, 'x', DefaultStyle)
	s.Flush()
}

func TestStyleChangesEmitSGROnce(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(20, 1, &buf)
	dim := Style{Dim: true, FG: -1}
	s.WriteString(0, 0, "aaaa", dim)
	s.Flush()

	// Four cells share one style, so there should be one SGR for them, not
	// four; redundant attribute writes are most of the bulk in a naive TUI.
	if n := strings.Count(buf.String(), "\x1b[0;2m"); n != 1 {
		t.Errorf("emitted %d SGR sequences for one style run, want 1: %q", n, buf.String())
	}
}

func TestCursorPositionedAfterFlush(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(20, 5, &buf)
	s.SetCursor(3, 2)
	s.Flush()
	// Rows and columns are 1-based in CUP.
	if !strings.Contains(buf.String(), "\x1b[3;4H") {
		t.Errorf("cursor not placed at 3,2: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "\x1b[?25h") {
		t.Error("cursor not re-shown")
	}
}

func TestHiddenCursorStaysHidden(t *testing.T) {
	var buf bytes.Buffer
	s := NewScreen(10, 2, &buf)
	s.HideCursor()
	s.Flush()
	if strings.Contains(buf.String(), "\x1b[?25h") {
		t.Error("cursor re-shown despite HideCursor")
	}
}

func TestRuneWidth(t *testing.T) {
	tests := map[rune]int{
		'a':     1,
		' ':     1,
		'é':     1,
		'→':     1,
		'∇':     1,
		'日':     2,
		'한':     2,
		'ア':     2,
		'１':     2, // fullwidth digit
		0x0301:  0, // combining acute
		0x200d:  0, // ZWJ
		0xfe0f:  0, // variation selector
		0x1f680: 2, // rocket, for pasted input
		'一':     2,
	}
	for r, want := range tests {
		if got := RuneWidth(r); got != want {
			t.Errorf("RuneWidth(%q / U+%04X) = %d, want %d", r, r, got, want)
		}
	}
}

// A double-width rune occupies two cells, and the second must not re-emit the
// rune or the line drifts right by one column per wide character.
func TestWideRuneOccupiesTwoCells(t *testing.T) {
	s := NewScreen(10, 1, &bytes.Buffer{})
	s.WriteString(0, 0, "日本", DefaultStyle)
	if got := s.Snapshot()[0]; got != "日本" {
		t.Errorf("snapshot = %q, want %q", got, "日本")
	}
	// Four columns consumed by two runes.
	s.Clear()
	end := s.WriteString(0, 0, "日本", DefaultStyle)
	if end != 4 {
		t.Errorf("end column = %d, want 4", end)
	}
}

func TestStringWidth(t *testing.T) {
	tests := map[string]int{
		"abc": 3,
		"日本":  4,
		"a日b": 4,
		"":    0,
		"é":  1, // e + combining acute
	}
	for s, want := range tests {
		if got := StringWidth(s); got != want {
			t.Errorf("StringWidth(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestTruncateToWidth(t *testing.T) {
	tests := []struct {
		in    string
		width int
		want  string
	}{
		{"hello", 10, "hello"},
		{"hello", 3, "hel"},
		{"hello", 0, ""},
		{"hello", -1, ""},
		// A wide rune must not be split across the boundary.
		{"日本語", 4, "日本"},
		{"日本語", 3, "日"},
		{"a日", 2, "a"},
	}
	for _, tt := range tests {
		if got := TruncateToWidth(tt.in, tt.width); got != tt.want {
			t.Errorf("TruncateToWidth(%q, %d) = %q, want %q", tt.in, tt.width, got, tt.want)
		}
	}
}

func TestFill(t *testing.T) {
	s := NewScreen(10, 1, &bytes.Buffer{})
	s.Fill(2, 0, 5, '-', DefaultStyle)
	if got := s.Snapshot()[0]; got != "  -----" {
		t.Errorf("got %q", got)
	}
}
