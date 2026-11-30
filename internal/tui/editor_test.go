package tui

import (
	"strings"
	"testing"
)

// typeKeys feeds a string as individual rune keys, which is how all the
// editing tests build up a buffer.
func typeKeys(e *Editor, s string) {
	for _, r := range s {
		e.Handle(Key{Type: KeyRune, Rune: r})
	}
}

func ctrl(r rune) Key { return Key{Type: KeyCtrl, Rune: r} }

func TestInsertAndSubmit(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "hello")
	if e.Text() != "hello" {
		t.Errorf("Text = %q", e.Text())
	}
	if e.Empty() {
		t.Error("Empty true with content")
	}
	if a := e.Handle(Key{Type: KeyEnter}); a != ActionSubmit {
		t.Errorf("Enter gave %v, want ActionSubmit", a)
	}
}

func TestEmptyAndReset(t *testing.T) {
	e := NewEditor()
	if !e.Empty() {
		t.Error("a fresh editor should be empty")
	}
	typeKeys(e, "x")
	e.Reset()
	if !e.Empty() || e.Text() != "" {
		t.Errorf("after Reset: Text=%q Empty=%v", e.Text(), e.Empty())
	}
}

func TestCursorMovementAndEditing(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "hello")

	e.Handle(Key{Type: KeyHome})
	if _, col := e.Cursor(); col != 0 {
		t.Errorf("Home left col at %d", col)
	}
	e.Handle(Key{Type: KeyRight})
	typeKeys(e, "X")
	if e.Text() != "hXello" {
		t.Errorf("Text = %q, want hXello", e.Text())
	}

	e.Handle(Key{Type: KeyEnd})
	e.Handle(Key{Type: KeyBackspace})
	if e.Text() != "hXell" {
		t.Errorf("Text = %q, want hXell", e.Text())
	}

	e.Handle(Key{Type: KeyHome})
	e.Handle(Key{Type: KeyDelete})
	if e.Text() != "Xell" {
		t.Errorf("Text = %q, want Xell", e.Text())
	}
}

func TestCtrlShortcuts(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "one two three")

	e.Handle(ctrl('a'))
	if _, col := e.Cursor(); col != 0 {
		t.Errorf("ctrl-a left col at %d", col)
	}
	e.Handle(ctrl('e'))
	if _, col := e.Cursor(); col != 13 {
		t.Errorf("ctrl-e left col at %d, want 13", col)
	}

	// Ctrl-W cuts the previous word, Ctrl-Y pastes it back.
	e.Handle(ctrl('w'))
	if e.Text() != "one two " {
		t.Errorf("after ctrl-w: %q", e.Text())
	}
	e.Handle(ctrl('y'))
	if e.Text() != "one two three" {
		t.Errorf("after ctrl-y: %q", e.Text())
	}

	e.Handle(ctrl('u'))
	if e.Text() != "" {
		t.Errorf("ctrl-u should kill to start, got %q", e.Text())
	}
}

func TestCtrlKKillsToEnd(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "keep this")
	e.Handle(Key{Type: KeyHome})
	for i := 0; i < 5; i++ {
		e.Handle(Key{Type: KeyRight})
	}
	e.Handle(ctrl('k'))
	if e.Text() != "keep " {
		t.Errorf("Text = %q, want %q", e.Text(), "keep ")
	}
	e.Handle(ctrl('y'))
	if e.Text() != "keep this" {
		t.Errorf("yank did not restore: %q", e.Text())
	}
}

func TestCtrlCAndCtrlD(t *testing.T) {
	e := NewEditor()
	if a := e.Handle(ctrl('c')); a != ActionCancel {
		t.Errorf("ctrl-c gave %v, want ActionCancel", a)
	}
	// Ctrl-D quits only on an empty buffer; otherwise it deletes forward,
	// which is what every shell does and what muscle memory expects.
	if a := e.Handle(ctrl('d')); a != ActionQuit {
		t.Errorf("ctrl-d on empty gave %v, want ActionQuit", a)
	}
	typeKeys(e, "ab")
	e.Handle(Key{Type: KeyHome})
	if a := e.Handle(ctrl('d')); a != ActionNone {
		t.Errorf("ctrl-d with content gave %v, want ActionNone", a)
	}
	if e.Text() != "b" {
		t.Errorf("ctrl-d did not delete forward: %q", e.Text())
	}
}

func TestMultiLineViaBackslashContinuation(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "first\\")
	if a := e.Handle(Key{Type: KeyEnter}); a != ActionSubmit {
		typeKeys(e, "second")
	} else {
		t.Fatal("a trailing backslash must continue the line, not submit")
	}
	if e.Text() != "first\nsecond" {
		t.Errorf("Text = %q, want %q", e.Text(), "first\nsecond")
	}
	if a := e.Handle(Key{Type: KeyEnter}); a != ActionSubmit {
		t.Errorf("second Enter gave %v, want submit", a)
	}
}

func TestMultiLineViaCtrlJAndAltEnter(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "a")
	e.Handle(ctrl('j'))
	typeKeys(e, "b")
	e.Handle(Key{Type: KeyAlt, Rune: '\r'})
	typeKeys(e, "c")
	if e.Text() != "a\nb\nc" {
		t.Errorf("Text = %q, want a\\nb\\nc", e.Text())
	}
}

// A paste must never submit, even though it contains newlines. Submitting at
// the first newline would fire a partial prompt and strand the remainder.
func TestPasteInsertsWithoutSubmitting(t *testing.T) {
	e := NewEditor()
	a := e.Handle(Key{Type: KeyPaste, Text: "line one\nline two\nline three"})
	if a != ActionNone {
		t.Errorf("paste gave %v, want ActionNone", a)
	}
	if e.Text() != "line one\nline two\nline three" {
		t.Errorf("Text = %q", e.Text())
	}
	if row, _ := e.Cursor(); row != 2 {
		t.Errorf("cursor row = %d, want 2 (end of paste)", row)
	}
}

func TestPasteNormalisesCRLFAndTabs(t *testing.T) {
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: "a\r\nb\tc"})
	if e.Text() != "a\nb    c" {
		t.Errorf("Text = %q, want %q", e.Text(), "a\nb    c")
	}
}

func TestBackspaceJoinsLines(t *testing.T) {
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: "ab\ncd"})
	e.Handle(Key{Type: KeyHome}) // start of "cd"
	e.Handle(Key{Type: KeyBackspace})
	if e.Text() != "abcd" {
		t.Errorf("Text = %q, want abcd", e.Text())
	}
	if row, col := e.Cursor(); row != 0 || col != 2 {
		t.Errorf("cursor = %d,%d, want 0,2", row, col)
	}
}

func TestDeleteForwardJoinsLines(t *testing.T) {
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: "ab\ncd"})
	e.Handle(Key{Type: KeyUp})
	e.Handle(Key{Type: KeyEnd})
	e.Handle(Key{Type: KeyDelete})
	if e.Text() != "abcd" {
		t.Errorf("Text = %q, want abcd", e.Text())
	}
}

// Arrows move within a multi-line buffer and only reach for history on the
// first line, which is what makes editing a pasted block feel normal.
func TestArrowsMoveWithinMultiLineBeforeTouchingHistory(t *testing.T) {
	e := NewEditor()
	e.Remember("old entry")
	e.Handle(Key{Type: KeyPaste, Text: "one\ntwo"})

	e.Handle(Key{Type: KeyUp})
	if row, _ := e.Cursor(); row != 0 {
		t.Fatalf("Up from line 1 moved to row %d, want 0", row)
	}
	if e.Text() != "one\ntwo" {
		t.Fatalf("Up replaced the buffer with history: %q", e.Text())
	}

	// Now on the first line, Up does reach history.
	e.Handle(Key{Type: KeyUp})
	if e.Text() != "old entry" {
		t.Errorf("Up on line 0 did not recall history: %q", e.Text())
	}
}

func TestHistoryBrowsing(t *testing.T) {
	e := NewEditor()
	e.Remember("first")
	e.Remember("second")

	e.Handle(Key{Type: KeyUp})
	if e.Text() != "second" {
		t.Errorf("got %q, want the newest entry", e.Text())
	}
	e.Handle(Key{Type: KeyUp})
	if e.Text() != "first" {
		t.Errorf("got %q, want the older entry", e.Text())
	}
	// Past the oldest, it stays put rather than clearing.
	e.Handle(Key{Type: KeyUp})
	if e.Text() != "first" {
		t.Errorf("got %q, want to stay on the oldest", e.Text())
	}
	e.Handle(Key{Type: KeyDown})
	if e.Text() != "second" {
		t.Errorf("got %q, want second", e.Text())
	}
}

// Browsing history must not destroy a half-typed line.
func TestHistoryRestoresDraft(t *testing.T) {
	e := NewEditor()
	e.Remember("old")
	typeKeys(e, "half typed")

	e.Handle(Key{Type: KeyUp})
	if e.Text() != "old" {
		t.Fatalf("got %q, want old", e.Text())
	}
	e.Handle(Key{Type: KeyDown})
	if e.Text() != "half typed" {
		t.Errorf("draft lost: got %q, want %q", e.Text(), "half typed")
	}
}

func TestRememberSkipsBlanksAndDuplicates(t *testing.T) {
	e := NewEditor()
	e.Remember("same")
	e.Remember("same")
	e.Remember("   ")
	e.Remember("")
	e.Remember("other")
	if got := e.History(); len(got) != 2 {
		t.Errorf("history = %v, want 2 entries", got)
	}
}

func TestLoadHistory(t *testing.T) {
	e := NewEditor()
	e.LoadHistory([]string{"a", "b"})
	e.Handle(Key{Type: KeyUp})
	if e.Text() != "b" {
		t.Errorf("got %q, want the newest loaded entry", e.Text())
	}
}

func TestWordMotion(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "foo bar/baz")

	e.Handle(Key{Type: KeyWordLeft})
	if _, col := e.Cursor(); col != 8 {
		t.Errorf("word-left col = %d, want 8 (start of baz)", col)
	}
	e.Handle(Key{Type: KeyWordLeft})
	if _, col := e.Cursor(); col != 4 {
		t.Errorf("second word-left col = %d, want 4", col)
	}
	e.Handle(Key{Type: KeyWordRight})
	if _, col := e.Cursor(); col != 7 {
		t.Errorf("word-right col = %d, want 7 (end of bar)", col)
	}
}

func TestAltKeyMotion(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "alpha beta")
	e.Handle(Key{Type: KeyAlt, Rune: 'b'})
	if _, col := e.Cursor(); col != 6 {
		t.Errorf("alt-b col = %d, want 6", col)
	}
	e.Handle(Key{Type: KeyAlt, Rune: 'f'})
	if _, col := e.Cursor(); col != 10 {
		t.Errorf("alt-f col = %d, want 10", col)
	}
}

func TestPageKeysScrollRatherThanEdit(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "text")
	if a := e.Handle(Key{Type: KeyPageUp}); a != ActionScrollUp {
		t.Errorf("PageUp gave %v, want ActionScrollUp", a)
	}
	if a := e.Handle(Key{Type: KeyPageDown}); a != ActionScrollDown {
		t.Errorf("PageDown gave %v, want ActionScrollDown", a)
	}
	if e.Text() != "text" {
		t.Errorf("paging modified the buffer: %q", e.Text())
	}
}

func TestTabRequestsCompletion(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "/re")
	if a := e.Handle(Key{Type: KeyTab}); a != ActionComplete {
		t.Errorf("Tab gave %v, want ActionComplete", a)
	}
	if e.Text() != "/re" {
		t.Errorf("Tab inserted into the buffer: %q", e.Text())
	}
}

func TestCtrlLRequestsRedraw(t *testing.T) {
	e := NewEditor()
	if a := e.Handle(ctrl('l')); a != ActionRedraw {
		t.Errorf("ctrl-l gave %v, want ActionRedraw", a)
	}
}

func TestSetTextPutsCursorAtEnd(t *testing.T) {
	e := NewEditor()
	e.SetText("one\ntwo three")
	row, col := e.Cursor()
	if row != 1 || col != 9 {
		t.Errorf("cursor = %d,%d, want 1,9", row, col)
	}
}

func TestUnicodeEditing(t *testing.T) {
	e := NewEditor()
	typeKeys(e, "héllo")
	e.Handle(Key{Type: KeyHome})
	e.Handle(Key{Type: KeyRight})
	e.Handle(Key{Type: KeyDelete})
	// Deleting must remove one rune, not one byte.
	if e.Text() != "hllo" {
		t.Errorf("Text = %q, want hllo", e.Text())
	}
}

func TestLinesMatchesText(t *testing.T) {
	e := NewEditor()
	e.Handle(Key{Type: KeyPaste, Text: "a\nb\nc"})
	if got := strings.Join(e.Lines(), "\n"); got != e.Text() {
		t.Errorf("Lines() %q disagrees with Text() %q", got, e.Text())
	}
}
