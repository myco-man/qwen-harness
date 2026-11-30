package tui

import "strings"

// Action is what the host should do after an Editor consumed a key.
type Action int

const (
	ActionNone     Action = iota
	ActionSubmit          // buffer is complete; read it with Text()
	ActionCancel          // Ctrl-C: abandon input, or interrupt a generation
	ActionQuit            // Ctrl-D on an empty buffer
	ActionRedraw          // Ctrl-L
	ActionScrollUp        // PageUp: the transcript scrolls, not the editor
	ActionScrollDown
	ActionComplete // Tab: the host decides what completion means
)

// Editor is a multi-line input buffer with history.
//
// It holds no terminal state and performs no drawing: it maps key events onto
// a text buffer, and Layout renders it. That split is what lets every editing
// behaviour be tested without a tty.
type Editor struct {
	lines []string // never empty; lines[0] may be ""
	row   int      // cursor line
	col   int      // cursor column, in runes within lines[row]

	history []string
	// histPos indexes history when browsing, or len(history) when editing a
	// fresh line. draft holds what was being typed before browsing started,
	// so arrowing down past the newest entry restores it rather than losing it.
	histPos int
	draft   []string

	kill string // Ctrl-K / Ctrl-U / Ctrl-W cut text; Ctrl-Y pastes it back
}

func NewEditor() *Editor {
	return &Editor{lines: []string{""}}
}

// Text returns the buffer as a single string, lines joined by newlines.
func (e *Editor) Text() string { return strings.Join(e.lines, "\n") }

// Lines returns the buffer's lines, for rendering.
func (e *Editor) Lines() []string { return e.lines }

// Cursor reports the cursor's line and column.
func (e *Editor) Cursor() (row, col int) { return e.row, e.col }

// Empty reports whether there is nothing to submit.
func (e *Editor) Empty() bool {
	return len(e.lines) == 1 && e.lines[0] == ""
}

// Reset clears the buffer, leaving history intact.
func (e *Editor) Reset() {
	e.lines = []string{""}
	e.row, e.col = 0, 0
	e.histPos = len(e.history)
	e.draft = nil
}

// SetText replaces the buffer, used when restoring a draft or filling from a
// slash-command completion.
func (e *Editor) SetText(s string) {
	e.lines = strings.Split(s, "\n")
	if len(e.lines) == 0 {
		e.lines = []string{""}
	}
	e.row = len(e.lines) - 1
	e.col = len([]rune(e.lines[e.row]))
}

// Remember adds a submitted line to history, skipping blanks and immediate
// duplicates — the two things that make history tedious to scroll through.
func (e *Editor) Remember(s string) {
	s = strings.TrimRight(s, "\n")
	if strings.TrimSpace(s) == "" {
		return
	}
	if n := len(e.history); n > 0 && e.history[n-1] == s {
		e.histPos = n
		return
	}
	e.history = append(e.history, s)
	e.histPos = len(e.history)
}

// History exposes the stored entries, for persistence across sessions.
func (e *Editor) History() []string { return e.history }

// LoadHistory restores entries from a previous session.
func (e *Editor) LoadHistory(entries []string) {
	e.history = append(e.history[:0], entries...)
	e.histPos = len(e.history)
}

// Handle applies one key event.
func (e *Editor) Handle(k Key) Action {
	switch k.Type {
	case KeyRune:
		e.insertRune(k.Rune)

	case KeyPaste:
		// Pasted text is inserted verbatim, newlines included, and never
		// submits. A paste that submitted at its first newline would fire a
		// partial prompt and strand the rest.
		e.insertText(k.Text)

	case KeyEnter:
		// A trailing backslash means "continue on the next line", which is the
		// only way to get a newline on terminals that cannot distinguish
		// Shift-Enter from Enter.
		if cur := e.lines[e.row]; strings.HasSuffix(cur, "\\") && e.col == len([]rune(cur)) {
			e.lines[e.row] = strings.TrimSuffix(cur, "\\")
			e.col = len([]rune(e.lines[e.row]))
			e.newline()
			return ActionNone
		}
		return ActionSubmit

	case KeyTab:
		return ActionComplete

	case KeyBackspace:
		e.backspace()
	case KeyDelete:
		e.deleteForward()

	case KeyLeft:
		e.moveLeft()
	case KeyRight:
		e.moveRight()
	case KeyWordLeft:
		e.col = wordLeft(e.runes(), e.col)
	case KeyWordRight:
		e.col = wordRight(e.runes(), e.col)
	case KeyHome:
		e.col = 0
	case KeyEnd:
		e.col = len(e.runes())

	case KeyUp:
		// In a multi-line buffer the arrows move within it; only on the first
		// line do they reach for history, which is what makes editing a pasted
		// block feel normal.
		if e.row > 0 {
			e.row--
			e.clampCol()
		} else {
			e.historyPrev()
		}
	case KeyDown:
		if e.row < len(e.lines)-1 {
			e.row++
			e.clampCol()
		} else {
			e.historyNext()
		}

	case KeyPageUp:
		return ActionScrollUp
	case KeyPageDown:
		return ActionScrollDown

	case KeyAlt:
		switch k.Rune {
		case '\r', '\n':
			e.newline()
		case 'b':
			e.col = wordLeft(e.runes(), e.col)
		case 'f':
			e.col = wordRight(e.runes(), e.col)
		case 0x7f:
			e.killWordBack()
		}

	case KeyCtrl:
		switch k.Rune {
		case 'a':
			e.col = 0
		case 'e':
			e.col = len(e.runes())
		case 'b':
			e.moveLeft()
		case 'f':
			e.moveRight()
		case 'c':
			return ActionCancel
		case 'd':
			if e.Empty() {
				return ActionQuit
			}
			e.deleteForward()
		case 'j':
			e.newline()
		case 'k':
			r := e.runes()
			if e.col < len(r) {
				e.kill = string(r[e.col:])
				e.setLine(string(r[:e.col]))
			}
		case 'u':
			r := e.runes()
			if e.col > 0 {
				e.kill = string(r[:e.col])
				e.setLine(string(r[e.col:]))
				e.col = 0
			}
		case 'w':
			e.killWordBack()
		case 'y':
			e.insertText(e.kill)
		case 'l':
			return ActionRedraw
		}
	}
	return ActionNone
}

func (e *Editor) runes() []rune { return []rune(e.lines[e.row]) }

func (e *Editor) setLine(s string) { e.lines[e.row] = s }

func (e *Editor) clampCol() {
	if n := len(e.runes()); e.col > n {
		e.col = n
	}
}

func (e *Editor) insertRune(r rune) {
	line := e.runes()
	line = append(line[:e.col], append([]rune{r}, line[e.col:]...)...)
	e.setLine(string(line))
	e.col++
}

func (e *Editor) insertText(s string) {
	if s == "" {
		return
	}
	parts := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, part := range parts {
		if i > 0 {
			e.newline()
		}
		for _, r := range part {
			if r == '\t' {
				// A literal tab in the buffer breaks column arithmetic, and
				// Tab is bound to completion anyway, so paste it as spaces.
				for j := 0; j < 4; j++ {
					e.insertRune(' ')
				}
				continue
			}
			e.insertRune(r)
		}
	}
}

func (e *Editor) newline() {
	line := e.runes()
	head, tail := string(line[:e.col]), string(line[e.col:])
	e.setLine(head)
	e.lines = append(e.lines, "")
	copy(e.lines[e.row+2:], e.lines[e.row+1:])
	e.lines[e.row+1] = tail
	e.row++
	e.col = 0
}

func (e *Editor) backspace() {
	if e.col > 0 {
		line := e.runes()
		e.setLine(string(append(line[:e.col-1], line[e.col:]...)))
		e.col--
		return
	}
	if e.row == 0 {
		return
	}
	// Joining with the previous line is what makes backspace at column zero
	// behave like every other editor.
	prev := []rune(e.lines[e.row-1])
	e.col = len(prev)
	e.lines[e.row-1] = string(prev) + e.lines[e.row]
	e.lines = append(e.lines[:e.row], e.lines[e.row+1:]...)
	e.row--
}

func (e *Editor) deleteForward() {
	line := e.runes()
	if e.col < len(line) {
		e.setLine(string(append(line[:e.col], line[e.col+1:]...)))
		return
	}
	if e.row < len(e.lines)-1 {
		e.lines[e.row] = e.lines[e.row] + e.lines[e.row+1]
		e.lines = append(e.lines[:e.row+1], e.lines[e.row+2:]...)
	}
}

func (e *Editor) moveLeft() {
	if e.col > 0 {
		e.col--
		return
	}
	if e.row > 0 {
		e.row--
		e.col = len(e.runes())
	}
}

func (e *Editor) moveRight() {
	if e.col < len(e.runes()) {
		e.col++
		return
	}
	if e.row < len(e.lines)-1 {
		e.row++
		e.col = 0
	}
}

func (e *Editor) killWordBack() {
	line := e.runes()
	start := wordLeft(line, e.col)
	if start == e.col {
		return
	}
	e.kill = string(line[start:e.col])
	e.setLine(string(append(line[:start], line[e.col:]...)))
	e.col = start
}

func (e *Editor) historyPrev() {
	if len(e.history) == 0 || e.histPos == 0 {
		return
	}
	if e.histPos == len(e.history) {
		e.draft = append([]string(nil), e.lines...)
	}
	e.histPos--
	e.SetText(e.history[e.histPos])
}

func (e *Editor) historyNext() {
	if e.histPos >= len(e.history) {
		return
	}
	e.histPos++
	if e.histPos == len(e.history) {
		// Past the newest entry: restore what was being typed rather than
		// clearing it, which is the behaviour that stops history browsing
		// from destroying work.
		if e.draft != nil {
			e.lines = append([]string(nil), e.draft...)
			e.draft = nil
			e.row = len(e.lines) - 1
			e.clampCol()
			e.col = len(e.runes())
		} else {
			e.Reset()
		}
		return
	}
	e.SetText(e.history[e.histPos])
}

// wordLeft returns the index of the start of the word before pos.
func wordLeft(line []rune, pos int) int {
	i := pos
	for i > 0 && isWordSep(line[i-1]) {
		i--
	}
	for i > 0 && !isWordSep(line[i-1]) {
		i--
	}
	return i
}

// wordRight returns the index just past the word after pos.
func wordRight(line []rune, pos int) int {
	i := pos
	for i < len(line) && isWordSep(line[i]) {
		i++
	}
	for i < len(line) && !isWordSep(line[i]) {
		i++
	}
	return i
}

func isWordSep(r rune) bool {
	switch r {
	case ' ', '\t', '/', '.', ',', ':', ';', '(', ')', '[', ']', '{', '}',
		'"', '\'', '`', '=', '-', '_', '@':
		return true
	}
	return false
}
