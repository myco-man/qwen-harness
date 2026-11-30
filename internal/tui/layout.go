package tui

import (
	"fmt"
	"strings"
)

// Role tags a transcript entry for styling.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleNotice    Role = "notice" // harness messages: warnings, slash-command output
)

// Entry is one block in the transcript pane.
type Entry struct {
	Role Role
	Text string
}

// Status is the bottom line's contents.
type Status struct {
	Session string
	Profile string
	Model   string
	Turns   int

	// ContextUsed and ContextTotal drive the budget readout. Showing it
	// continuously is the point: the budget was previously only visible
	// behind -timing, which meant nobody saw it until something broke.
	ContextUsed  int
	ContextTotal int

	// Estimated marks the budget as coming from the chars/4 fallback rather
	// than the model's tokenizer, because an approximate budget and an
	// enforced one are different promises.
	Estimated bool

	Message   string // transient notice, overrides the normal readout
	Streaming bool
}

// View is everything needed to draw a frame. It is a plain value so a test can
// construct one and assert on the resulting grid.
type View struct {
	Entries []Entry
	Editor  *Editor
	Status  Status

	// Scroll counts lines up from the tail. Zero follows the newest output,
	// which is what streaming needs.
	Scroll int
}

const (
	maxInputRows = 10 // beyond this the input pane scrolls rather than growing
	userPrefix   = "› "
	noticePrefix = "· "
)

var (
	styleUser     = Style{Bold: true, FG: -1}
	styleAssist   = DefaultStyle
	styleNotice   = Style{Dim: true, FG: -1}
	styleStatus   = Style{Reverse: true, FG: -1}
	styleRule     = Style{Dim: true, FG: -1}
	stylePrompt   = Style{Bold: true, FG: -1}
	styleScrolled = Style{Bold: true, Reverse: true, FG: -1}
)

// Render draws the whole frame and returns where the cursor belongs.
//
// It is a pure function of View plus the screen's size: no state is kept
// between frames, so a resize needs no special handling beyond redrawing, and
// a test can assert any frame from a constructed View.
func Render(s *Screen, v View) {
	w, h := s.Size()
	s.Clear()
	l := allocate(h, renderedInputHeight(v.Editor, w))

	if l.transcript > 0 {
		drawTranscript(s, TranscriptLines(v.Entries, w), 0, l.transcript, v.Scroll)
	}
	if l.rule > 0 {
		y := l.transcript
		s.Fill(0, y, w, '─', styleRule)
		if v.Scroll > 0 {
			// A scrolled-back view must say so, or streaming output looks as
			// though it has stopped.
			label := fmt.Sprintf(" scrolled back %d lines — PgDn to follow ", v.Scroll)
			s.WriteString(maxInt(0, (w-StringWidth(label))/2), y, label, styleScrolled)
		}
	}

	cx, cy := drawInput(s, v.Editor, l.transcript+l.rule, l.input, w)
	if l.status > 0 {
		drawStatus(s, v.Status, h-1, w)
	}

	// Clamp: a pane can be narrower than the cursor's notional column when the
	// terminal is tiny, and a cursor addressed off-screen makes the terminal
	// scroll, which corrupts the frame.
	s.SetCursor(minInt(cx, maxInt(0, w-1)), minInt(cy, maxInt(0, h-1)))
}

// panes is the vertical budget for one frame.
type panes struct{ transcript, rule, input, status int }

// allocate divides h rows between the panes.
//
// The priority order is deliberate and only matters on a cramped terminal:
// input first, because a pane you cannot type into makes the program unusable
// while a missing transcript merely makes it inconvenient; then the status
// line; then the separator; and the transcript takes whatever is left, which
// may be nothing.
func allocate(h, wantInput int) panes {
	if h < 1 {
		h = 1
	}
	// Reserve rows the input may not take. The status line is held back from
	// h=2 upwards: it is one row and carries the context budget, which matters
	// most precisely when space is short. From h=4 the rule and one
	// transcript row are reserved too.
	switch {
	case h >= 4:
		wantInput = minInt(wantInput, h-3)
	case h >= 2:
		wantInput = minInt(wantInput, h-1)
	}
	in := maxInt(1, minInt(wantInput, h))

	p := panes{input: in}
	left := h - in
	if left > 0 {
		p.status = 1
		left--
	}
	if left > 0 {
		p.rule = 1
		left--
	}
	p.transcript = left
	return p
}

// TranscriptLines flattens entries into wrapped display lines.
func TranscriptLines(entries []Entry, width int) []Line {
	var out []Line
	for i, e := range entries {
		if i > 0 {
			out = append(out, Line{}) // blank separator between blocks
		}
		prefix, style := "", styleAssist
		switch e.Role {
		case RoleUser:
			prefix, style = userPrefix, styleUser
		case RoleNotice:
			prefix, style = noticePrefix, styleNotice
		}

		indent := strings.Repeat(" ", StringWidth(prefix))
		for j, seg := range wrapBlock(e.Text, width-StringWidth(prefix)) {
			p := prefix
			if j > 0 {
				p = indent
			}
			out = append(out, Line{Text: p + seg, Style: style})
		}
	}
	return out
}

// Line is one display row of the transcript.
type Line struct {
	Text  string
	Style Style
}

func drawTranscript(s *Screen, lines []Line, top, rows, scroll int) {
	// Scroll counts up from the tail, so the window's end is len-scroll.
	end := len(lines) - scroll
	if end < 0 {
		end = 0
	}
	start := end - rows
	if start < 0 {
		start = 0
	}
	for i := start; i < end; i++ {
		s.WriteString(0, top+(i-start), lines[i].Text, lines[i].Style)
	}
}

// renderedInputHeight is how many rows the editor's content needs once
// wrapped, capped so a long paste cannot swallow the transcript.
func renderedInputHeight(e *Editor, width int) int {
	if e == nil {
		return 1
	}
	n := len(inputRows(e, width))
	if n < 1 {
		n = 1
	}
	if n > maxInputRows {
		n = maxInputRows
	}
	return n
}

// inputRow is a wrapped editor row plus the buffer position it starts at, so
// the cursor can be placed after wrapping.
type inputRow struct {
	text     string
	bufRow   int
	startCol int
}

func inputRows(e *Editor, width int) []inputRow {
	avail := width - StringWidth(userPrefix)
	if avail < 1 {
		avail = 1
	}
	var rows []inputRow
	for r, line := range e.Lines() {
		runes := []rune(line)
		if len(runes) == 0 {
			rows = append(rows, inputRow{bufRow: r})
			continue
		}
		// Hard wrap rather than word wrap: the cursor must map to an exact
		// column, and word wrapping makes that mapping ambiguous mid-word.
		for start := 0; start < len(runes); start += avail {
			end := start + avail
			if end > len(runes) {
				end = len(runes)
			}
			rows = append(rows, inputRow{
				text: string(runes[start:end]), bufRow: r, startCol: start,
			})
		}
	}
	if len(rows) == 0 {
		rows = []inputRow{{}}
	}
	return rows
}

func drawInput(s *Screen, e *Editor, top, rows, width int) (cx, cy int) {
	if e == nil {
		return 0, top
	}
	all := inputRows(e, width)

	// When the buffer is taller than the pane, follow the cursor rather than
	// the start: typing at the bottom of a long paste must stay visible.
	bufRow, bufCol := e.Cursor()
	cursorIdx := 0
	for i, r := range all {
		if r.bufRow == bufRow && bufCol >= r.startCol &&
			bufCol <= r.startCol+len([]rune(r.text)) {
			cursorIdx = i
		}
	}
	start := 0
	if cursorIdx >= rows {
		start = cursorIdx - rows + 1
	}

	prefixW := StringWidth(userPrefix)
	cx, cy = prefixW, top
	for i := 0; i < rows && start+i < len(all); i++ {
		r := all[start+i]
		y := top + i
		if start+i == 0 {
			s.WriteString(0, y, userPrefix, stylePrompt)
		}
		s.WriteString(prefixW, y, r.text, DefaultStyle)

		if start+i == cursorIdx {
			cy = y
			cx = prefixW + StringWidth(string([]rune(r.text)[:minInt(bufCol-r.startCol, len([]rune(r.text)))]))
		}
	}
	return cx, cy
}

func drawStatus(s *Screen, st Status, y, width int) {
	s.Fill(0, y, width, ' ', styleStatus)

	left := st.Message
	if left == "" {
		parts := []string{}
		if st.Session != "" {
			parts = append(parts, st.Session)
		} else {
			parts = append(parts, "no session")
		}
		if st.Turns > 0 {
			parts = append(parts, fmt.Sprintf("%d turns", st.Turns))
		}
		if st.Profile != "" {
			parts = append(parts, st.Profile)
		}
		left = strings.Join(parts, " · ")
	}
	if st.Streaming {
		left = "generating… (ctrl-c to stop) · " + left
	}

	right := ""
	if st.ContextTotal > 0 {
		label := "tok"
		if st.Estimated {
			label = "est"
		}
		pct := st.ContextUsed * 100 / st.ContextTotal
		right = fmt.Sprintf("%s %d/%d (%d%%)", label, st.ContextUsed, st.ContextTotal, pct)
	}

	s.WriteString(1, y, TruncateToWidth(left, maxInt(0, width-StringWidth(right)-3)), styleStatus)
	if right != "" {
		s.WriteString(width-StringWidth(right)-1, y, right, styleStatus)
	}
}

// wrapBlock word-wraps text to width, honouring existing newlines and leaving
// indented lines unwrapped so code blocks survive.
func wrapBlock(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	var out []string
	for _, para := range strings.Split(text, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		// An indented or fenced line is probably code; wrapping it would be
		// worse than letting it clip.
		if strings.HasPrefix(para, "    ") || strings.HasPrefix(para, "\t") ||
			strings.HasPrefix(para, "```") {
			out = append(out, TruncateToWidth(para, width))
			continue
		}
		out = append(out, wrapWords(para, width)...)
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func wrapWords(s string, width int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var (
		out  []string
		line strings.Builder
		w    int
	)
	for _, word := range words {
		ww := StringWidth(word)
		switch {
		case w == 0:
			// A single word longer than the line is broken rather than
			// overflowing, which keeps long paths and URLs on screen.
			for ww > width {
				chunk := TruncateToWidth(word, width)
				out = append(out, chunk)
				word = word[len(chunk):]
				ww = StringWidth(word)
			}
			line.WriteString(word)
			w = ww
		case w+1+ww <= width:
			line.WriteByte(' ')
			line.WriteString(word)
			w += 1 + ww
		default:
			out = append(out, line.String())
			line.Reset()
			line.WriteString(word)
			w = ww
		}
	}
	if line.Len() > 0 {
		out = append(out, line.String())
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
