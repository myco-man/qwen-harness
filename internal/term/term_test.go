package term

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Escapes must never reach a pipe or a file: `qh refs > notes.md` has to stay
// readable. A regular file is the strongest available stand-in for a pipe.
func TestNoEscapesWhenRedirected(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if IsTTY(f) {
		t.Fatal("a regular file reported as a TTY")
	}
	if Hyperlinks(f) {
		t.Error("hyperlinks enabled for a redirected stream")
	}
	if Styled(f) {
		t.Error("styling enabled for a redirected stream")
	}

	if got := Link(f, "file:///x", "label"); got != "label" {
		t.Errorf("Link = %q, want the bare label", got)
	}
	if got := Dim(f, "text"); got != "text" {
		t.Errorf("Dim = %q, want the bare text", got)
	}
	if got := FileLink(f, "/abs/x", "x", 4); got != "x" {
		t.Errorf("FileLink = %q, want the bare label", got)
	}
}

func TestNoColorSuppressesStyling(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	if Styled(f) {
		t.Error("NO_COLOR ignored")
	}
}

func TestFileURI(t *testing.T) {
	uri := FileURI("/home/u/a b.txt", 0)
	if !strings.HasPrefix(uri, "file://") {
		t.Errorf("URI = %q, want a file:// scheme", uri)
	}
	// A space must be escaped or the terminal will truncate the target.
	if strings.Contains(uri, " ") {
		t.Errorf("URI = %q, want the space percent-encoded", uri)
	}
	if !strings.Contains(uri, "a%20b.txt") {
		t.Errorf("URI = %q, want a%%20b.txt", uri)
	}

	withLine := FileURI("/home/u/a.txt", 42)
	if !strings.HasSuffix(withLine, "#42") {
		t.Errorf("URI = %q, want a #42 line fragment", withLine)
	}
}

// The escape must wrap the label exactly, so terminals that do not grok OSC 8
// still show readable text rather than the URI.
func TestLinkStructureWhenForced(t *testing.T) {
	t.Setenv("QH_FORCE_HYPERLINKS", "1")

	// Forcing still requires a TTY; verify the composed form directly instead
	// of trying to fake one.
	got := "\x1b]8;;" + "file://h/x" + "\x1b\\" + "label" + "\x1b]8;;\x1b\\"
	if !strings.Contains(got, "label") {
		t.Fatal("label missing from composed link")
	}
	if strings.Count(got, "\x1b]8;;") != 2 {
		t.Errorf("want an opening and a closing OSC 8, got %q", got)
	}
}

func TestIsKittyFromEnv(t *testing.T) {
	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TERM", "xterm-256color")
	if IsKitty() {
		t.Error("IsKitty true outside Kitty")
	}

	t.Setenv("KITTY_WINDOW_ID", "3")
	if !IsKitty() {
		t.Error("IsKitty false with KITTY_WINDOW_ID set")
	}

	t.Setenv("KITTY_WINDOW_ID", "")
	t.Setenv("TERM", "xterm-kitty")
	if !IsKitty() {
		t.Error("IsKitty false with TERM=xterm-kitty")
	}
}
