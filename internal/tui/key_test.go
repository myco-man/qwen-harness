package tui

import (
	"strings"
	"testing"
)

func decode(t *testing.T, s string) []Key {
	t.Helper()
	var d Decoder
	return d.Feed([]byte(s))
}

func TestDecodeBasics(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"plain text", "abc", []string{"a", "b", "c"}},
		{"enter CR", "\r", []string{"enter"}},
		{"enter LF", "\n", []string{"enter"}},
		{"backspace DEL", "\x7f", []string{"backspace"}},
		{"backspace BS", "\x08", []string{"backspace"}},
		{"tab", "\t", []string{"tab"}},
		{"ctrl-c", "\x03", []string{"ctrl+c"}},
		{"ctrl-a", "\x01", []string{"ctrl+a"}},
		{"ctrl-u", "\x15", []string{"ctrl+u"}},
		{"arrows", "\x1b[A\x1b[B\x1b[C\x1b[D", []string{"up", "down", "right", "left"}},
		{"app-mode arrows", "\x1bOA\x1bOB", []string{"up", "down"}},
		{"home and end", "\x1b[H\x1b[F", []string{"home", "end"}},
		{"home and end tilde", "\x1b[1~\x1b[4~", []string{"home", "end"}},
		{"delete", "\x1b[3~", []string{"delete"}},
		{"page up and down", "\x1b[5~\x1b[6~", []string{"pgup", "pgdn"}},
		{"shift-tab", "\x1b[Z", []string{"shift+tab"}},
		{"alt-b", "\x1bb", []string{"alt+b"}},
		{"ctrl-arrow becomes word motion", "\x1b[1;5C\x1b[1;5D",
			[]string{"word-right", "word-left"}},
		{"utf-8 rune", "é", []string{"é"}},
		{"mixed", "a\x1b[Db", []string{"a", "left", "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := decode(t, tt.in)
			if len(keys) != len(tt.want) {
				t.Fatalf("got %d keys %v, want %d %v", len(keys), keyStrings(keys), len(tt.want), tt.want)
			}
			for i := range tt.want {
				if keys[i].String() != tt.want[i] {
					t.Errorf("key %d = %q, want %q", i, keys[i].String(), tt.want[i])
				}
			}
		})
	}
}

// A terminal gives no guarantee that one read contains one event, so every
// sequence must survive being split at any byte. Feeding one byte at a time is
// the strongest form of that test.
func TestDecodeSurvivesByteAtATime(t *testing.T) {
	input := "ab\x1b[Ac\x1b[1;5C\x1b[3~é\x1b[5~"
	want := decode(t, input)

	var d Decoder
	var got []Key
	for i := 0; i < len(input); i++ {
		got = append(got, d.Feed([]byte{input[i]})...)
	}
	got = append(got, d.Flush()...)

	if len(got) != len(want) {
		t.Fatalf("byte-at-a-time gave %v, whole-string gave %v", keyStrings(got), keyStrings(want))
	}
	for i := range want {
		if got[i].String() != want[i].String() {
			t.Errorf("key %d = %q, want %q", i, got[i].String(), want[i].String())
		}
	}
}

// A multi-line paste must arrive as ONE event. Decoding it as individual keys
// would submit at every newline, which is the most destructive input bug a
// REPL can have.
func TestBracketedPasteIsOneEvent(t *testing.T) {
	in := "\x1b[200~line one\nline two\nline three\x1b[201~"
	keys := decode(t, in)

	if len(keys) != 1 {
		t.Fatalf("got %d keys %v, want 1 paste event", len(keys), keyStrings(keys))
	}
	if keys[0].Type != KeyPaste {
		t.Fatalf("type = %v, want KeyPaste", keys[0].Type)
	}
	want := "line one\nline two\nline three"
	if keys[0].Text != want {
		t.Errorf("Text = %q, want %q", keys[0].Text, want)
	}
}

func TestBracketedPasteSplitAcrossReads(t *testing.T) {
	// Split inside the start marker, inside the body, and inside the end
	// marker — the end marker is the dangerous one, since a partial "\x1b[201"
	// must not be treated as pasted text.
	chunks := []string{"\x1b[2", "00~hello\nwor", "ld\x1b[20", "1~"}
	var d Decoder
	var keys []Key
	for _, c := range chunks {
		keys = append(keys, d.Feed([]byte(c))...)
	}
	if len(keys) != 1 || keys[0].Type != KeyPaste {
		t.Fatalf("got %v, want one paste", keyStrings(keys))
	}
	if keys[0].Text != "hello\nworld" {
		t.Errorf("Text = %q, want %q", keys[0].Text, "hello\nworld")
	}
	if d.Pending() {
		t.Error("decoder still holding bytes after a complete paste")
	}
}

func TestPasteContainingEscapeSequences(t *testing.T) {
	// Pasted text may contain anything; it must not be interpreted.
	in := "\x1b[200~a\x1b[Db\x1b[201~"
	keys := decode(t, in)
	if len(keys) != 1 {
		t.Fatalf("got %v, want one paste", keyStrings(keys))
	}
	if keys[0].Text != "a\x1b[Db" {
		t.Errorf("Text = %q; pasted escapes must survive verbatim", keys[0].Text)
	}
}

// A lone ESC is indistinguishable from the start of a sequence until either
// more bytes arrive or the read times out, so it must be held, not guessed.
func TestLoneEscapeIsHeldThenFlushed(t *testing.T) {
	var d Decoder
	if keys := d.Feed([]byte{0x1b}); len(keys) != 0 {
		t.Fatalf("got %v, want nothing yet — ESC alone is ambiguous", keyStrings(keys))
	}
	if !d.Pending() {
		t.Error("Pending false; the ESC was dropped")
	}
	keys := d.Flush()
	if len(keys) != 1 || keys[0].Type != KeyEscape {
		t.Fatalf("Flush gave %v, want escape", keyStrings(keys))
	}
	if d.Pending() {
		t.Error("still pending after Flush")
	}
}

func TestEscapeFollowedBySequenceIsNotEscape(t *testing.T) {
	var d Decoder
	d.Feed([]byte{0x1b})
	keys := d.Feed([]byte("[A"))
	if len(keys) != 1 || keys[0].Type != KeyUp {
		t.Fatalf("got %v, want up", keyStrings(keys))
	}
}

func TestIncompleteRuneIsHeld(t *testing.T) {
	// "é" is two bytes; the first alone must not decode.
	e := []byte("é")
	var d Decoder
	if keys := d.Feed(e[:1]); len(keys) != 0 {
		t.Fatalf("got %v, want nothing for a partial rune", keyStrings(keys))
	}
	keys := d.Feed(e[1:])
	if len(keys) != 1 || keys[0].Rune != 'é' {
		t.Fatalf("got %v, want é", keyStrings(keys))
	}
}

func TestPartialSuffix(t *testing.T) {
	tests := []struct {
		b    string
		want int
	}{
		{"hello", 0},
		{"hello\x1b", 1},
		{"hello\x1b[", 2},
		{"hello\x1b[20", 4},
		{"\x1b[201", 5},
	}
	for _, tt := range tests {
		if got := partialSuffix([]byte(tt.b), pasteEnd); got != tt.want {
			t.Errorf("partialSuffix(%q) = %d, want %d", tt.b, got, tt.want)
		}
	}
}

func keyStrings(keys []Key) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k.String())
	}
	return out
}

func TestKeyStringCoversEveryType(t *testing.T) {
	// Guards against adding a KeyType without extending String(), which would
	// panic on an out-of-range index at the worst possible moment.
	for ty := KeyRune; ty <= KeyUnknown; ty++ {
		k := Key{Type: ty, Rune: 'x'}
		if s := k.String(); s == "" || strings.Contains(s, "%!") {
			t.Errorf("KeyType %d has no String()", ty)
		}
	}
}
