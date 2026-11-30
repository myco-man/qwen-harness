// Package tui is a hand-built terminal UI: raw-mode input, a diffing screen
// buffer, a line editor and pane layout, with no dependencies outside the
// standard library.
//
// The design constraint that shapes everything here is testability without a
// terminal. Input arrives as a byte stream decoded by a pure state machine,
// the screen is a cell grid that can be snapshotted and asserted on, and
// layout is a pure function from state to cells. Only termios.go touches a
// real tty, and it is deliberately thin — everything above it can be tested
// with ordinary unit tests.
package tui

import (
	"strings"
	"unicode/utf8"
)

// KeyType classifies a decoded key event.
type KeyType int

const (
	KeyRune KeyType = iota // a printable character; see Key.Rune
	KeyEnter
	KeyBackspace
	KeyDelete
	KeyTab
	KeyShiftTab
	KeyEscape
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyCtrl  // Ctrl-<letter>; Key.Rune holds the lowercase letter
	KeyAlt   // Alt-<rune>; Key.Rune holds the rune
	KeyPaste // a bracketed-paste block; Key.Text holds the pasted content
	KeyWordLeft
	KeyWordRight
	KeyUnknown
)

// Key is one input event.
type Key struct {
	Type KeyType
	Rune rune
	Text string // KeyPaste only
}

func (k Key) String() string {
	switch k.Type {
	case KeyRune:
		return string(k.Rune)
	case KeyCtrl:
		return "ctrl+" + string(k.Rune)
	case KeyAlt:
		return "alt+" + string(k.Rune)
	case KeyPaste:
		return "paste(" + k.Text + ")"
	}
	return [...]string{
		"rune", "enter", "backspace", "delete", "tab", "shift+tab", "escape",
		"up", "down", "left", "right", "home", "end", "pgup", "pgdn",
		"ctrl", "alt", "paste", "word-left", "word-right", "unknown",
	}[k.Type]
}

// Decoder turns a byte stream into key events.
//
// It is stateful because escape sequences and UTF-8 runes both arrive split
// across reads — a terminal gives no guarantee that one read contains one
// event. Anything incomplete is held and completed by the next Feed, which is
// what stops a resize mid-paste from corrupting input.
type Decoder struct {
	buf []byte
	// inPaste accumulates a bracketed-paste block. Paste must be one event:
	// decoding it as individual keys would submit every newline in pasted
	// multi-line text, which is the single most destructive input bug a REPL
	// can have.
	inPaste bool
	paste   []byte
}

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// Feed decodes as many complete events as the accumulated bytes allow.
func (d *Decoder) Feed(p []byte) []Key {
	d.buf = append(d.buf, p...)
	var keys []Key

	for len(d.buf) > 0 {
		if d.inPaste {
			if i := strings.Index(string(d.buf), pasteEnd); i >= 0 {
				d.paste = append(d.paste, d.buf[:i]...)
				d.buf = d.buf[i+len(pasteEnd):]
				d.inPaste = false
				keys = append(keys, Key{Type: KeyPaste, Text: string(d.paste)})
				d.paste = nil
				continue
			}
			// Hold back a possible partial terminator rather than treating it
			// as pasted text.
			keep := partialSuffix(d.buf, pasteEnd)
			d.paste = append(d.paste, d.buf[:len(d.buf)-keep]...)
			d.buf = d.buf[len(d.buf)-keep:]
			return keys
		}

		k, n, ok := d.decodeOne()
		if !ok {
			return keys // incomplete; wait for more bytes
		}
		d.buf = d.buf[n:]
		if k.Type != KeyUnknown || k.Rune != 0 {
			keys = append(keys, k)
		}
	}
	return keys
}

// Pending reports whether bytes are held awaiting completion, which tests use
// to assert that a split sequence was not mis-decoded.
func (d *Decoder) Pending() bool { return len(d.buf) > 0 || d.inPaste }

func (d *Decoder) decodeOne() (Key, int, bool) {
	b := d.buf
	if len(b) == 0 {
		return Key{}, 0, false
	}

	// --- escape sequences
	if b[0] == 0x1b {
		if len(b) == 1 {
			// A lone ESC is ambiguous: it may be the start of a sequence whose
			// remainder has not arrived. Callers that need bare Escape handle
			// it via Flush.
			return Key{}, 0, false
		}
		if strings.HasPrefix(string(b), pasteStart) {
			d.inPaste = true
			return Key{Type: KeyUnknown}, len(pasteStart), true
		}
		switch b[1] {
		case '[':
			return decodeCSI(b)
		case 'O':
			// Application cursor mode: ESC O A..D
			if len(b) < 3 {
				return Key{}, 0, false
			}
			if k, ok := cursorKey(b[2]); ok {
				return k, 3, true
			}
			return Key{Type: KeyUnknown}, 3, true
		default:
			r, size := utf8.DecodeRune(b[1:])
			if r == utf8.RuneError && size <= 1 {
				return Key{}, 0, false
			}
			return Key{Type: KeyAlt, Rune: r}, 1 + size, true
		}
	}

	// --- control characters
	switch b[0] {
	case '\r', '\n':
		return Key{Type: KeyEnter}, 1, true
	case 0x7f, 0x08:
		return Key{Type: KeyBackspace}, 1, true
	case '\t':
		return Key{Type: KeyTab}, 1, true
	}
	if b[0] < 0x20 {
		// Ctrl-A is 0x01, so adding 'a'-1 recovers the letter.
		return Key{Type: KeyCtrl, Rune: rune(b[0]) + 'a' - 1}, 1, true
	}

	r, size := utf8.DecodeRune(b)
	if r == utf8.RuneError && size <= 1 {
		if len(b) < utf8.UTFMax && utf8.RuneStart(b[0]) {
			return Key{}, 0, false // incomplete rune
		}
		return Key{Type: KeyUnknown}, 1, true // genuinely invalid byte
	}
	return Key{Type: KeyRune, Rune: r}, size, true
}

func decodeCSI(b []byte) (Key, int, bool) {
	// CSI is ESC [ params... final, where final is 0x40-0x7e.
	i := 2
	for i < len(b) && (b[i] >= 0x30 && b[i] <= 0x3f) {
		i++
	}
	if i >= len(b) {
		return Key{}, 0, false
	}
	params := string(b[2:i])
	final := b[i]
	n := i + 1

	if k, ok := cursorKey(final); ok {
		// Modified arrows arrive as ESC [ 1;5 C — treat ctrl/alt as word
		// motion, which is what the editor binds them to anyway.
		if strings.HasSuffix(params, ";5") || strings.HasSuffix(params, ";3") {
			switch k.Type {
			case KeyLeft:
				return Key{Type: KeyWordLeft}, n, true
			case KeyRight:
				return Key{Type: KeyWordRight}, n, true
			}
		}
		return k, n, true
	}

	switch final {
	case 'H':
		return Key{Type: KeyHome}, n, true
	case 'F':
		return Key{Type: KeyEnd}, n, true
	case 'Z':
		return Key{Type: KeyShiftTab}, n, true
	case '~':
		switch params {
		case "1", "7":
			return Key{Type: KeyHome}, n, true
		case "3":
			return Key{Type: KeyDelete}, n, true
		case "4", "8":
			return Key{Type: KeyEnd}, n, true
		case "5":
			return Key{Type: KeyPageUp}, n, true
		case "6":
			return Key{Type: KeyPageDown}, n, true
		}
	}
	return Key{Type: KeyUnknown}, n, true
}

func cursorKey(final byte) (Key, bool) {
	switch final {
	case 'A':
		return Key{Type: KeyUp}, true
	case 'B':
		return Key{Type: KeyDown}, true
	case 'C':
		return Key{Type: KeyRight}, true
	case 'D':
		return Key{Type: KeyLeft}, true
	}
	return Key{}, false
}

// Flush resolves held bytes that can no longer be completed, which is how a
// bare Escape press is distinguished from the start of a sequence: the caller
// calls Flush after a short read timeout.
func (d *Decoder) Flush() []Key {
	if d.inPaste || len(d.buf) == 0 {
		return nil
	}
	if len(d.buf) == 1 && d.buf[0] == 0x1b {
		d.buf = nil
		return []Key{{Type: KeyEscape}}
	}
	// Anything else still pending is an unrecognised partial sequence; drop it
	// rather than emitting garbage into the editor.
	d.buf = nil
	return nil
}

// partialSuffix returns how many trailing bytes of b could be the start of
// marker, so a terminator split across reads is not mistaken for content.
func partialSuffix(b []byte, marker string) int {
	max := len(marker) - 1
	if max > len(b) {
		max = len(b)
	}
	for n := max; n > 0; n-- {
		if strings.HasPrefix(marker, string(b[len(b)-n:])) {
			return n
		}
	}
	return 0
}
