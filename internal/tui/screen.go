package tui

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// Style is the subset of SGR attributes this UI uses. Kept deliberately small:
// every attribute costs a comparison in the diff loop and a branch in the
// writer, and a terminal UI that needs more than this is usually overdrawing.
type Style struct {
	Bold    bool
	Dim     bool
	Reverse bool
	// FG is a 256-colour index, or -1 for the terminal default. Using the
	// palette rather than truecolour keeps output short and respects the
	// user's theme, which an RGB triple would override.
	FG int
}

// DefaultStyle leaves colour to the terminal's own theme.
var DefaultStyle = Style{FG: -1}

func (s Style) sgr() string {
	var parts []string
	if s.Bold {
		parts = append(parts, "1")
	}
	if s.Dim {
		parts = append(parts, "2")
	}
	if s.Reverse {
		parts = append(parts, "7")
	}
	if s.FG >= 0 {
		parts = append(parts, fmt.Sprintf("38;5;%d", s.FG))
	}
	if len(parts) == 0 {
		return "\x1b[0m"
	}
	return "\x1b[0;" + strings.Join(parts, ";") + "m"
}

// Cell is one character position.
type Cell struct {
	Rune  rune
	Style Style
	// cont marks the second column of a double-width rune, so the diff writer
	// skips it rather than emitting the rune twice.
	cont bool
}

// Screen is a double-buffered character grid.
//
// Flush writes only what changed. Full redraws are what make a hand-built TUI
// flicker and what make it unusable over ssh, so the diff is not an
// optimisation here — it is the thing that makes the approach viable at all.
type Screen struct {
	w, h int
	cur  []Cell
	prev []Cell
	out  *bufio.Writer

	cursorX, cursorY int
	cursorHidden     bool

	// forceRedraw makes the next Flush emit everything, needed after a resize
	// or when the terminal's contents may have been disturbed by something
	// else writing to it.
	forceRedraw bool
}

func NewScreen(w, h int, out io.Writer) *Screen {
	s := &Screen{out: bufio.NewWriterSize(out, 16<<10)}
	s.Resize(w, h)
	return s
}

func (s *Screen) Size() (w, h int) { return s.w, s.h }

// Resize reallocates the grid. The previous buffer is discarded rather than
// rescaled: after a resize the terminal has reflowed its own contents, so
// diffing against what we last drew would leave stale cells on screen.
func (s *Screen) Resize(w, h int) {
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w == s.w && h == s.h {
		return
	}
	s.w, s.h = w, h
	s.cur = make([]Cell, w*h)
	s.prev = make([]Cell, w*h)
	s.forceRedraw = true
	s.Clear()
	// prev is filled with zero cells, which differ from the blanked cur, so
	// the first Flush after a resize necessarily repaints.
}

// Clear blanks the working buffer. It does not emit anything; Flush does.
func (s *Screen) Clear() {
	blank := Cell{Rune: ' ', Style: DefaultStyle}
	for i := range s.cur {
		s.cur[i] = blank
	}
}

// Set writes one rune. Out-of-bounds writes are dropped rather than panicking:
// layout code computes positions from a terminal size that can change between
// the computation and the write.
func (s *Screen) Set(x, y int, r rune, st Style) {
	if x < 0 || y < 0 || x >= s.w || y >= s.h {
		return
	}
	w := RuneWidth(r)
	if w == 0 {
		return // combining mark: no cell of its own
	}
	s.cur[y*s.w+x] = Cell{Rune: r, Style: st}
	if w == 2 && x+1 < s.w {
		s.cur[y*s.w+x+1] = Cell{Rune: 0, Style: st, cont: true}
	}
}

// WriteString draws text from x and returns the column after the last cell
// written. It clips at the right edge and stops at a newline, leaving wrapping
// decisions to the caller, which knows what the text means.
func (s *Screen) WriteString(x, y int, text string, st Style) int {
	for _, r := range text {
		if r == '\n' {
			break
		}
		if x >= s.w {
			break
		}
		s.Set(x, y, r, st)
		x += RuneWidth(r)
	}
	return x
}

// Fill draws a repeated rune across a row span, used for separators.
func (s *Screen) Fill(x, y, width int, r rune, st Style) {
	for i := 0; i < width; i++ {
		s.Set(x+i, y, r, st)
	}
}

func (s *Screen) SetCursor(x, y int) { s.cursorX, s.cursorY = x, y }
func (s *Screen) HideCursor()        { s.cursorHidden = true }
func (s *Screen) ShowCursor()        { s.cursorHidden = false }

// Flush emits the minimal escape sequence to make the terminal match the
// working buffer, then swaps buffers.
func (s *Screen) Flush() error {
	// Hide the cursor for the duration of the repaint: a visible cursor being
	// dragged across the screen by the diff writer is the most obvious kind
	// of flicker.
	s.out.WriteString("\x1b[?25l")

	lastStyle := Style{FG: -2} // impossible value, forces the first SGR
	cursorKnown := false
	var cx, cy int

	for y := 0; y < s.h; y++ {
		for x := 0; x < s.w; x++ {
			i := y*s.w + x
			c := s.cur[i]
			if c.cont {
				continue // drawn with its lead rune
			}
			if !s.forceRedraw && s.prev[i] == c {
				continue
			}

			if !cursorKnown || cx != x || cy != y {
				fmt.Fprintf(s.out, "\x1b[%d;%dH", y+1, x+1)
				cx, cy, cursorKnown = x, y, true
			}
			if c.Style != lastStyle {
				s.out.WriteString(c.Style.sgr())
				lastStyle = c.Style
			}
			r := c.Rune
			if r == 0 {
				r = ' '
			}
			s.out.WriteRune(r)
			cx += RuneWidth(r)
		}
	}

	s.out.WriteString("\x1b[0m")
	fmt.Fprintf(s.out, "\x1b[%d;%dH", s.cursorY+1, s.cursorX+1)
	if !s.cursorHidden {
		s.out.WriteString("\x1b[?25h")
	}

	copy(s.prev, s.cur)
	s.forceRedraw = false
	return s.out.Flush()
}

// Snapshot renders the working buffer as text, one string per row, with
// trailing blanks trimmed. This is how layout and rendering are tested without
// a terminal — assertions read the grid rather than parsing escape sequences.
func (s *Screen) Snapshot() []string {
	rows := make([]string, s.h)
	for y := 0; y < s.h; y++ {
		var b strings.Builder
		for x := 0; x < s.w; x++ {
			c := s.cur[y*s.w+x]
			if c.cont {
				continue
			}
			if c.Rune == 0 {
				b.WriteByte(' ')
				continue
			}
			b.WriteRune(c.Rune)
		}
		rows[y] = strings.TrimRight(b.String(), " ")
	}
	return rows
}

// RuneWidth reports how many columns r occupies.
//
// A compact table rather than a full Unicode width database: the ranges below
// cover CJK, Hangul, Kana and fullwidth forms, which is what actually turns up
// in input. Emoji are double-width too but are stripped from model output
// before they reach the screen (see internal/sanitize), so they are listed for
// pasted input rather than generated text. Anything outside these ranges is
// assumed single-width, which is wrong for rarer scripts and accepted.
func RuneWidth(r rune) int {
	if r == 0 {
		return 1
	}
	// Combining marks occupy no column of their own.
	if (r >= 0x0300 && r <= 0x036f) || (r >= 0x1ab0 && r <= 0x1aff) ||
		(r >= 0x20d0 && r <= 0x20f0) || r == 0x200d || r == 0xfe0f || r == 0xfe0e {
		return 0
	}
	for _, rng := range wideRanges {
		if r >= rng[0] && r <= rng[1] {
			return 2
		}
	}
	return 1
}

var wideRanges = [][2]rune{
	{0x1100, 0x115f},   // Hangul Jamo
	{0x2e80, 0x303e},   // CJK radicals, Kangxi, CJK symbols
	{0x3041, 0x33ff},   // Hiragana, Katakana, CJK compatibility
	{0x3400, 0x4dbf},   // CJK Extension A
	{0x4e00, 0x9fff},   // CJK Unified Ideographs
	{0xa000, 0xa4cf},   // Yi
	{0xac00, 0xd7a3},   // Hangul Syllables
	{0xf900, 0xfaff},   // CJK Compatibility Ideographs
	{0xfe30, 0xfe6f},   // CJK Compatibility Forms
	{0xff00, 0xff60},   // Fullwidth Forms
	{0xffe0, 0xffe6},   // Fullwidth signs
	{0x1f300, 0x1faff}, // emoji, for pasted input
	{0x20000, 0x3fffd}, // CJK Extension B and beyond
}

// StringWidth is the column count of s.
func StringWidth(s string) int {
	w := 0
	for _, r := range s {
		w += RuneWidth(r)
	}
	return w
}

// TruncateToWidth cuts s to at most width columns, which is how long paths and
// titles are fitted into a status line without wrapping it.
func TruncateToWidth(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := 0
	for i, r := range s {
		rw := RuneWidth(r)
		if w+rw > width {
			return s[:i]
		}
		w += rw
	}
	return s
}
