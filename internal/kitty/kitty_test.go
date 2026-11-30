package kitty

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestInsideKitty(t *testing.T) {
	tests := []struct {
		name     string
		windowID string
		term     string
		want     bool
	}{
		{"window id set", "1", "xterm-256color", true},
		{"term mentions kitty", "", "xterm-kitty", true},
		{"neither", "", "xterm-256color", false},
		{"dumb term, no window id", "", "dumb", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KITTY_WINDOW_ID", tt.windowID)
			t.Setenv("TERM", tt.term)
			if got := insideKitty(); got != tt.want {
				t.Errorf("insideKitty() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestKittyAtArgv(t *testing.T) {
	t.Run("no listen socket", func(t *testing.T) {
		t.Setenv("KITTY_LISTEN_ON", "")
		got := kittyAtArgv("get-text", "--extent=screen")
		want := []string{"kitty", "@", "get-text", "--extent=screen"}
		assertArgv(t, got, want)
	})

	t.Run("respects KITTY_LISTEN_ON", func(t *testing.T) {
		t.Setenv("KITTY_LISTEN_ON", "unix:/tmp/mykitty")
		got := kittyAtArgv("ls")
		want := []string{"kitty", "@", "--to", "unix:/tmp/mykitty", "ls"}
		assertArgv(t, got, want)
	})
}

func TestLaunchArgv(t *testing.T) {
	t.Setenv("KITTY_LISTEN_ON", "")

	t.Run("split with argv", func(t *testing.T) {
		got := launchArgv("--location=vsplit", []string{"vim", "notes.md"})
		want := []string{"kitty", "@", "launch", "--location=vsplit", "--cwd=current", "--", "vim", "notes.md"}
		assertArgv(t, got, want)
	})

	t.Run("overlay with argv", func(t *testing.T) {
		got := launchArgv("--type=overlay", []string{"less"})
		want := []string{"kitty", "@", "launch", "--type=overlay", "--cwd=current", "--", "less"}
		assertArgv(t, got, want)
	})

	t.Run("no argv omits separator", func(t *testing.T) {
		got := launchArgv("--location=hsplit", nil)
		want := []string{"kitty", "@", "launch", "--location=hsplit", "--cwd=current"}
		assertArgv(t, got, want)
	})
}

func TestNotifyArgv(t *testing.T) {
	t.Run("with body", func(t *testing.T) {
		got := notifyArgv("build finished", "exit code 0")
		want := []string{"kitten", "notify", "build finished", "exit code 0"}
		assertArgv(t, got, want)
	})

	// An empty body must not become an empty positional argv element -
	// `kitten notify` would receive "" as a literal argument.
	t.Run("empty body omitted", func(t *testing.T) {
		got := notifyArgv("build finished", "")
		want := []string{"kitten", "notify", "build finished"}
		assertArgv(t, got, want)
	})
}

func TestValidateMatch(t *testing.T) {
	valid := []string{"", "id:5", "recent:1", "title:foo", "pid:123",
		"cwd:/tmp", "num:0", "env:FOO=bar", "var:baz", "state:focused", "neighbor:left"}
	for _, m := range valid {
		if err := validateMatch(m); err != nil {
			t.Errorf("validateMatch(%q) = %v, want nil", m, err)
		}
	}

	invalid := []string{"bogus", "bogus:value", ":novalue", "recent", "ID:5"}
	for _, m := range invalid {
		if err := validateMatch(m); err == nil {
			t.Errorf("validateMatch(%q) = nil, want error", m)
		}
	}
}

func TestGetTextArgv(t *testing.T) {
	t.Setenv("KITTY_LISTEN_ON", "")

	t.Run("no match", func(t *testing.T) {
		got := getTextArgv("screen", "")
		want := []string{"kitty", "@", "get-text", "--extent=screen"}
		assertArgv(t, got, want)
	})

	t.Run("with match", func(t *testing.T) {
		got := getTextArgv("last_cmd_output", MatchPreviousWindow)
		want := []string{"kitty", "@", "get-text", "--extent=last_cmd_output", "--match", "recent:1"}
		assertArgv(t, got, want)
	})
}

func assertArgv(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("argv = %q, want %q", got, want)
		}
	}
}

func TestParseWindowID(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    int
		wantErr bool
	}{
		{"clean", "42", 42, false},
		{"trailing newline", "42\n", 42, false},
		{"surrounding whitespace", "  7  ", 7, false},
		{"empty", "", 0, true},
		{"not a number", "no such window", 0, true},
		{"json-ish garbage", `{"id": 5}`, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWindowID(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseWindowID(%q) = %d, nil; want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseWindowID(%q) returned error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("parseWindowID(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestSplitRejectsUnknownLocation(t *testing.T) {
	for _, loc := range []string{"vsplit", "hsplit"} {
		if !knownLocations[loc] {
			t.Errorf("knownLocations[%q] = false, want true", loc)
		}
	}
	for _, loc := range []string{"", "before", "after", "neighbor", "diagonal", "VSPLIT"} {
		if knownLocations[loc] {
			t.Errorf("knownLocations[%q] = true, want false", loc)
		}
	}

	_, err := Split("sideways", []string{"true"})
	if err == nil {
		t.Fatal("Split(\"sideways\", ...) returned nil error, want rejection")
	}
	if !strings.Contains(err.Error(), "sideways") {
		t.Errorf("error %q does not mention the bad location", err)
	}
}

// --- Available/Reason, driving detect() via the injectable runCommand ---

func TestAvailableAndReason(t *testing.T) {
	t.Run("not inside kitty", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "")
		t.Setenv("TERM", "xterm-256color")
		resetOnceForTest(t)
		if Available() {
			t.Error("Available() = true outside Kitty, want false")
		}
		if r := Reason(); r == "" {
			t.Error("Reason() is empty when Available() is false")
		} else if !strings.Contains(r, "inside Kitty") {
			t.Errorf("Reason() = %q, want it to mention running inside Kitty", r)
		}
	})

	t.Run("kitty not on PATH", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		t.Setenv("PATH", t.TempDir()) // deliberately empty of kitty
		resetOnceForTest(t)
		if Available() {
			t.Error("Available() = true with kitty missing from PATH, want false")
		}
		if r := Reason(); !strings.Contains(r, "PATH") {
			t.Errorf("Reason() = %q, want it to mention PATH", r)
		}
	})

	t.Run("remote control disabled", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		stubKittyOnPath(t)
		stubRunCommand(t, func(argv []string, stdin string) (string, error) {
			return "", fmt.Errorf("kitty @ ls: exit status 1: Remote control is disabled. Add allow_remote_control to your kitty.conf")
		})
		resetOnceForTest(t)
		if Available() {
			t.Error("Available() = true despite remote control being disabled, want false")
		}
		r := Reason()
		if !strings.Contains(r, "allow_remote_control") {
			t.Errorf("Reason() = %q, want actionable mention of allow_remote_control", r)
		}
	})

	t.Run("probe succeeds", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		stubKittyOnPath(t)
		stubRunCommand(t, func(argv []string, stdin string) (string, error) {
			return "[]", nil
		})
		resetOnceForTest(t)
		if !Available() {
			t.Errorf("Available() = false, want true; Reason() = %q", Reason())
		}
		if r := Reason(); r != "" {
			t.Errorf("Reason() = %q, want empty when Available() is true", r)
		}
	})

	t.Run("other probe failure", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		stubKittyOnPath(t)
		stubRunCommand(t, func(argv []string, stdin string) (string, error) {
			return "", fmt.Errorf("kitty @ ls: connection refused")
		})
		resetOnceForTest(t)
		if Available() {
			t.Error("Available() = true despite probe failure, want false")
		}
		if r := Reason(); r == "" {
			t.Error("Reason() is empty on probe failure")
		}
	})
}

// resetOnceForTest forces the next Available()/Reason() call to re-run
// detect() under whatever env/runCommand the calling subtest has set up, and
// restores the real sync.Once + cached fields afterward.
func resetOnceForTest(t *testing.T) {
	t.Helper()
	origOnce := detectOnce
	origAvail := available
	origReason := reason
	detectOnce = new(sync.Once)
	available = false
	reason = ""
	t.Cleanup(func() {
		detectOnce = origOnce
		available = origAvail
		reason = origReason
	})
}

// stubRunCommand replaces the package's exec layer for the duration of the
// calling (sub)test, restoring the original afterward. Must be called before
// anything that might trigger detect(), since detect()'s result is cached.
func stubRunCommand(t *testing.T, fake func(argv []string, stdin string) (string, error)) {
	t.Helper()
	orig := runCommand
	t.Cleanup(func() { runCommand = orig })
	runCommand = fake
}

// stubKittyOnPath puts a fake, executable "kitty" on PATH so exec.LookPath
// succeeds; detect() only probes it through the stubbed runCommand, so the
// fake file is never actually run.
func stubKittyOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeExecutable(t, dir, "kitty")
	t.Setenv("PATH", dir)
}

// writeExecutable creates an empty, executable file named name in dir. The
// file is never actually run in these tests (runCommand is stubbed), it only
// needs to satisfy exec.LookPath.
func writeExecutable(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// writeScript creates a real, executable shell script, for the tests that
// exercise the actual exec layer rather than a stubbed one.
func writeScript(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// An invalid match must be rejected before anything touches kitty, so this
// needs no stubbing of Available()/runCommand.
func TestLastCommandOutputAndScreenTextRejectBadMatch(t *testing.T) {
	if _, err := LastCommandOutput("bogus"); err == nil {
		t.Error("LastCommandOutput(\"bogus\") = nil error, want rejection")
	}
	if _, err := ScreenText("bogus"); err == nil {
		t.Error("ScreenText(\"bogus\") = nil error, want rejection")
	}
}

func TestRequireKitten(t *testing.T) {
	t.Run("not inside kitty", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "")
		t.Setenv("TERM", "xterm-256color")
		if err := requireKitten(); err == nil {
			t.Fatal("requireKitten() = nil outside Kitty, want error")
		}
	})

	t.Run("kitten missing from PATH", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		t.Setenv("PATH", t.TempDir())
		err := requireKitten()
		if err == nil {
			t.Fatal("requireKitten() = nil with kitten missing from PATH, want error")
		}
		if !strings.Contains(err.Error(), "kitten") {
			t.Errorf("error %q does not mention kitten", err)
		}
	})

	t.Run("satisfied", func(t *testing.T) {
		t.Setenv("KITTY_WINDOW_ID", "1")
		dir := t.TempDir()
		writeExecutable(t, dir, "kitten")
		t.Setenv("PATH", dir)
		if err := requireKitten(); err != nil {
			t.Errorf("requireKitten() = %v, want nil", err)
		}
	})
}

// TestRunCommandCapturesStderr exercises the real, non-injected exec layer:
// a failing command's stderr must surface in the returned error, since
// kitty's own diagnostics are the only thing that makes a remote-control
// failure debuggable.
func TestRunCommandCapturesStderr(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "fails", "#!/bin/sh\necho boom >&2\nexit 7\n")
	t.Setenv("PATH", dir)

	_, err := runCommand([]string{"fails"}, "")
	if err == nil {
		t.Fatal("runCommand of a failing script returned nil error")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %q does not include captured stderr", err)
	}
}

func TestRunCommandTrimsStdout(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "echoer", "#!/bin/sh\necho '  hello  '\n")
	t.Setenv("PATH", dir)

	out, err := runCommand([]string{"echoer"}, "")
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if out != "hello" {
		t.Errorf("runCommand stdout = %q, want %q", out, "hello")
	}
}

func TestRunCommandPassesStdin(t *testing.T) {
	dir := t.TempDir()
	writeScript(t, dir, "cat-stdin", "#!/bin/sh\ncat\n")
	// The script shells out to the real `cat`, unlike the sh-builtin `echo`
	// the other scripts use, so the real PATH must stay reachable.
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, err := runCommand([]string{"cat-stdin"}, "clip me")
	if err != nil {
		t.Fatalf("runCommand: %v", err)
	}
	if out != "clip me" {
		t.Errorf("runCommand stdout = %q, want %q", out, "clip me")
	}
}

// TestAvailableAgainstRealKitty exercises the real, unstubbed detection path:
// no env overrides, no fake runCommand. It can't assert a specific outcome
// (whether this machine is inside Kitty with remote control on varies), so it
// only checks the Available()/Reason() contract holds and skips rather than
// fails when kitty itself is missing, per the brief's testing guidance.
func TestAvailableAgainstRealKitty(t *testing.T) {
	if _, err := exec.LookPath("kitty"); err != nil {
		t.Skip("kitty not installed on this machine")
	}
	resetOnceForTest(t)
	got := Available()
	r := Reason()
	if got && r != "" {
		t.Errorf("Available() = true but Reason() = %q, want empty", r)
	}
	if !got && r == "" {
		t.Error("Available() = false but Reason() is empty")
	}
	t.Logf("Available: %v, Reason: %q", got, r)
}
