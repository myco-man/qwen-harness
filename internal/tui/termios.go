package tui

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"unsafe"
)

// This file is the only part of the package that touches a real terminal, and
// is deliberately thin because it is the only part that cannot be unit-tested.
// Everything above it — key decoding, the screen grid, the editor, layout —
// works on byte slices and cell buffers and is tested without a tty.
//
// Raw mode is entered through syscall/ioctl rather than golang.org/x/term to
// keep the binary dependency-free. syscall.Termios, TCGETS/TCSETS and
// TIOCGWINSZ are all in the standard library on Linux.

// winsize mirrors struct winsize from <termios.h>. The standard library
// exposes TIOCGWINSZ but no matching struct, so it is declared here.
type winsize struct {
	rows, cols     uint16
	xpixel, ypixel uint16
}

// Terminal owns the tty's mode for the lifetime of a UI session.
//
// The overriding requirement is that the original mode is always restored. A
// crash that leaves a terminal in raw mode with no echo looks to the user like
// their shell is broken, so Close is idempotent and is reachable from a defer,
// a signal handler and a panic recovery all at once.
type Terminal struct {
	in  *os.File
	out *os.File

	mu       sync.Mutex
	orig     syscall.Termios
	rawSet   bool
	altSet   bool
	resized  chan struct{}
	sigs     chan os.Signal
	closed   bool
	closeErr error
}

// ErrNotATerminal reports that stdin is not a tty, so the UI cannot run. The
// caller is expected to fall back to the non-interactive path rather than
// treating it as a failure.
var ErrNotATerminal = errors.New("not a terminal")

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// IsTerminal reports whether f is a tty, by asking for its mode.
func IsTerminal(f *os.File) bool {
	var t syscall.Termios
	return ioctl(f.Fd(), syscall.TCGETS, unsafe.Pointer(&t)) == nil
}

// Open puts the terminal into raw mode on the alternate screen, with
// bracketed paste enabled.
//
// Bracketed paste is not optional: without it, pasting multi-line text
// delivers each newline as a separate Enter, which in a REPL submits every
// line of the paste as its own prompt.
func Open(in, out *os.File) (*Terminal, error) {
	t := &Terminal{in: in, out: out, resized: make(chan struct{}, 1)}

	if err := ioctl(in.Fd(), syscall.TCGETS, unsafe.Pointer(&t.orig)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotATerminal, err)
	}

	raw := t.orig
	// Input: no break interrupt, no CR/NL translation, no parity checks, no
	// 8-bit strip, no XON/XOFF — the UI wants every byte exactly as typed,
	// including Ctrl-S and Ctrl-Q.
	raw.Iflag &^= syscall.BRKINT | syscall.ICRNL | syscall.INPCK |
		syscall.ISTRIP | syscall.IXON
	// Output: no post-processing, so a lone \n does not become \r\n and
	// corrupt cursor arithmetic.
	raw.Oflag &^= syscall.OPOST
	// Local: no echo (the UI draws input itself), no line buffering, no
	// signal generation (Ctrl-C must arrive as a byte so the UI can decide
	// whether it cancels a generation or exits), no extended processing.
	raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN | syscall.ISIG
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	// Block until at least one byte, with no timeout: the read loop is its own
	// goroutine, so blocking there is correct and avoids a polling spin.
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0

	if err := ioctl(in.Fd(), syscall.TCSETS, unsafe.Pointer(&raw)); err != nil {
		return nil, fmt.Errorf("setting raw mode: %v", err)
	}
	t.rawSet = true

	// Alternate screen, cursor home, bracketed paste on.
	fmt.Fprint(out, "\x1b[?1049h\x1b[H\x1b[?2004h")
	t.altSet = true

	// SIGWINCH is coalesced into a single-slot channel: ten resizes during a
	// window drag need one relayout, not ten.
	t.sigs = make(chan os.Signal, 1)
	signal.Notify(t.sigs, syscall.SIGWINCH)
	go func() {
		for range t.sigs {
			select {
			case t.resized <- struct{}{}:
			default:
			}
		}
	}()

	return t, nil
}

// Close restores the terminal. It is safe to call more than once, which is
// what lets a defer, a signal handler and a panic recovery all call it.
func (t *Terminal) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return t.closeErr
	}
	t.closed = true

	if t.sigs != nil {
		signal.Stop(t.sigs)
		close(t.sigs)
	}
	if t.altSet {
		// Bracketed paste off, leave the alternate screen, show the cursor,
		// reset attributes. Order matters: attributes must be reset before
		// leaving the alt screen or the primary screen inherits them.
		fmt.Fprint(t.out, "\x1b[?2004l\x1b[0m\x1b[?25h\x1b[?1049l")
		t.altSet = false
	}
	if t.rawSet {
		if err := ioctl(t.in.Fd(), syscall.TCSETS, unsafe.Pointer(&t.orig)); err != nil {
			t.closeErr = fmt.Errorf("restoring terminal mode: %v", err)
		}
		t.rawSet = false
	}
	return t.closeErr
}

// Suspend hands the terminal back to the shell, runs fn, then re-enters raw
// mode on the alternate screen.
//
// This is how an external program — $EDITOR, a pager — gets a sane terminal
// without the UI exiting. The order matters in both directions: leave the
// alternate screen before restoring the mode, and restore the mode before
// running fn, or the child inherits raw mode and appears to hang.
func (t *Terminal) Suspend(fn func() error) error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return errors.New("terminal is closed")
	}
	if t.altSet {
		fmt.Fprint(t.out, "\x1b[?2004l\x1b[0m\x1b[?25h\x1b[?1049l")
		t.altSet = false
	}
	if t.rawSet {
		ioctl(t.in.Fd(), syscall.TCSETS, unsafe.Pointer(&t.orig))
		t.rawSet = false
	}
	t.mu.Unlock()

	err := fn()

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return err
	}
	// Re-enter by replaying Open's setup. A failure here is reported but the
	// terminal is left in the shell's own mode, which is the safe direction to
	// fail in.
	var raw syscall.Termios
	if ioctl(t.in.Fd(), syscall.TCGETS, unsafe.Pointer(&raw)) == nil {
		raw.Iflag &^= syscall.BRKINT | syscall.ICRNL | syscall.INPCK |
			syscall.ISTRIP | syscall.IXON
		raw.Oflag &^= syscall.OPOST
		raw.Lflag &^= syscall.ECHO | syscall.ICANON | syscall.IEXTEN | syscall.ISIG
		raw.Cflag &^= syscall.CSIZE | syscall.PARENB
		raw.Cflag |= syscall.CS8
		raw.Cc[syscall.VMIN] = 1
		raw.Cc[syscall.VTIME] = 0
		if ioctl(t.in.Fd(), syscall.TCSETS, unsafe.Pointer(&raw)) == nil {
			t.rawSet = true
		}
	}
	fmt.Fprint(t.out, "\x1b[?1049h\x1b[H\x1b[?2004h")
	t.altSet = true
	return err
}

// Size reports the terminal's current dimensions in cells.
func (t *Terminal) Size() (w, h int, err error) {
	var ws winsize
	if err := ioctl(t.out.Fd(), syscall.TIOCGWINSZ, unsafe.Pointer(&ws)); err != nil {
		return 0, 0, err
	}
	// A multiplexer or a very early read can report zero; fall back to the
	// conventional default rather than dividing by it later.
	if ws.cols == 0 || ws.rows == 0 {
		return 80, 24, nil
	}
	return int(ws.cols), int(ws.rows), nil
}

// Resized delivers one value per burst of window-size changes.
func (t *Terminal) Resized() <-chan struct{} { return t.resized }

// Read reads raw input bytes.
func (t *Terminal) Read(p []byte) (int, error) { return t.in.Read(p) }

// Out is the writer the screen draws to.
func (t *Terminal) Out() *os.File { return t.out }

// Run opens the terminal, calls fn, and guarantees restoration.
//
// A panic inside fn is recovered, the terminal restored, and the panic
// re-raised — otherwise a bug in the UI would leave the user staring at a
// shell with no echo and no idea why. SIGTERM and SIGHUP are also handled,
// since in raw mode Ctrl-C arrives as a byte rather than a signal and the
// usual interrupt path does not apply.
func Run(fn func(*Terminal) error) (err error) {
	in, out := os.Stdin, os.Stdout
	if !IsTerminal(in) {
		return ErrNotATerminal
	}

	t, err := Open(in, out)
	if err != nil {
		return err
	}

	hard := make(chan os.Signal, 1)
	signal.Notify(hard, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	done := make(chan struct{})
	go func() {
		select {
		case <-hard:
			// Restore before the process dies. Exiting here rather than
			// returning is deliberate: a terminating signal should not be
			// swallowed into a normal return value.
			t.Close()
			os.Exit(130)
		case <-done:
		}
	}()

	defer func() {
		close(done)
		signal.Stop(hard)
		if r := recover(); r != nil {
			t.Close()
			panic(r)
		}
		if cerr := t.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	return fn(t)
}
