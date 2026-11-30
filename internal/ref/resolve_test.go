package ref

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const fiveLines = "one\ntwo\nthree\nfour\nfive\n"

func TestResolveWholeFileAndRanges(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	r := &Resolver{Root: dir, NoGit: true}

	tests := []struct {
		name string
		ref  Ref
		want string
	}{
		{"whole file", Ref{Path: "a.txt"}, "one\ntwo\nthree\nfour\nfive"},
		{"range", Ref{Path: "a.txt", Start: 2, End: 4}, "two\nthree\nfour"},
		{"single line", Ref{Path: "a.txt", Start: 3, End: 3}, "three"},
		{"to EOF", Ref{Path: "a.txt", Start: 4}, "four\nfive"},
		{"range past EOF clamps", Ref{Path: "a.txt", Start: 4, End: 99}, "four\nfive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, errs := r.Resolve([]Ref{tt.ref})
			if len(errs) != 0 {
				t.Fatalf("errors: %v", errs)
			}
			if len(got) != 1 {
				t.Fatalf("got %d resolved, want 1", len(got))
			}
			if got[0].Content != tt.want {
				t.Errorf("content = %q, want %q", got[0].Content, tt.want)
			}
			if got[0].Lines != 5 {
				t.Errorf("Lines = %d, want 5 (total in file, not in slice)", got[0].Lines)
			}
		})
	}
}

// A start past EOF must be an error. A silently empty ref is worse than a
// message: the model would answer about nothing, just as confidently.
func TestResolveStartPastEOFIsError(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	r := &Resolver{Root: dir, NoGit: true}

	got, errs := r.Resolve([]Ref{{Path: "a.txt", Start: 99, Raw: "@a.txt:99"}})
	if len(got) != 0 {
		t.Errorf("got %d resolved, want 0", len(got))
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "past EOF") {
		t.Fatalf("errs = %v, want one 'past EOF'", errs)
	}
}

// The same file and range named twice is inlined once — the no-duplicate rule
// applied to the context window.
func TestResolveDeduplicates(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	r := &Resolver{Root: dir, NoGit: true}

	got, errs := r.Resolve([]Ref{
		{Path: "a.txt", Start: 1, End: 2},
		{Path: "a.txt", Start: 1, End: 2},
		{Path: "./a.txt", Start: 1, End: 2}, // same file, different spelling
	})
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(got) != 1 {
		t.Fatalf("got %d resolved, want 1 after dedupe", len(got))
	}
}

// Different ranges of one file are distinct refs and both survive.
func TestResolveKeepsDistinctRanges(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	r := &Resolver{Root: dir, NoGit: true}

	got, _ := r.Resolve([]Ref{
		{Path: "a.txt", Start: 1, End: 2},
		{Path: "a.txt", Start: 4, End: 5},
	})
	if len(got) != 2 {
		t.Fatalf("got %d resolved, want 2", len(got))
	}
}

func TestResolveErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	write(t, dir, "binary.bin", "text\x00more")
	write(t, dir, "big.txt", strings.Repeat("x", 2048))
	if err := os.MkdirAll(filepath.Join(dir, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		ref     Ref
		max     int64
		wantErr string
	}{
		{"missing file", Ref{Path: "nope.txt"}, 0, "no such file"},
		{"directory", Ref{Path: "adir"}, 0, "is a directory"},
		{"binary", Ref{Path: "binary.bin"}, 0, "binary"},
		{"over size cap", Ref{Path: "big.txt"}, 1024, "exceeds"},
		{"inverted range", Ref{Path: "a.txt", Start: 4, End: 2}, 0, "ends before it starts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &Resolver{Root: dir, NoGit: true, MaxBytes: tt.max}
			got, errs := r.Resolve([]Ref{tt.ref})
			if len(got) != 0 {
				t.Errorf("got %d resolved, want 0", len(got))
			}
			if len(errs) != 1 {
				t.Fatalf("got %d errors, want 1: %v", len(errs), errs)
			}
			if !strings.Contains(errs[0].Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", errs[0], tt.wantErr)
			}
		})
	}
}

// One bad ref must not sink the good ones alongside it.
func TestResolvePartialFailure(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", fiveLines)
	r := &Resolver{Root: dir, NoGit: true}

	got, errs := r.Resolve([]Ref{
		{Path: "a.txt"},
		{Path: "missing.txt"},
		{Path: "a.txt", Start: 2, End: 3},
	})
	if len(got) != 2 {
		t.Errorf("got %d resolved, want 2", len(got))
	}
	if len(errs) != 1 {
		t.Errorf("got %d errors, want 1", len(errs))
	}
}

// Content is re-read every call, so editing a file between calls changes what
// the model sees without anything being re-pasted. This is the whole point of
// refs over copies.
func TestResolveRereadsFreshContent(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "before\n")
	r := &Resolver{Root: dir, NoGit: true}

	first, _ := r.Resolve([]Ref{{Path: "a.txt"}})
	if first[0].Content != "before" {
		t.Fatalf("content = %q, want %q", first[0].Content, "before")
	}

	write(t, dir, "a.txt", "after\n")
	second, _ := r.Resolve([]Ref{{Path: "a.txt"}})
	if second[0].Content != "after" {
		t.Errorf("content = %q, want %q — resolver served stale bytes", second[0].Content, "after")
	}
	if first[0].SHA256 == second[0].SHA256 {
		t.Error("hash did not change with content")
	}
}

func TestResolveDetectsStaleness(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", "before\n")
	j := LoadJournal(filepath.Join(dir, "journal.json"))
	r := &Resolver{Root: dir, NoGit: true, Journal: j}

	first, _ := r.Resolve([]Ref{{Path: "a.txt"}})
	if first[0].Stale != nil {
		t.Error("first resolve reported staleness; nothing was recorded yet")
	}

	write(t, dir, "a.txt", "after\n")
	second, _ := r.Resolve([]Ref{{Path: "a.txt"}})
	if second[0].Stale == nil {
		t.Fatal("changed file not reported as stale")
	}
	if second[0].Stale.PrevSHA == second[0].SHA256 {
		t.Error("stale record holds the current hash, not the previous one")
	}

	// Unchanged content must not report staleness on a third look.
	third, _ := r.Resolve([]Ref{{Path: "a.txt"}})
	if third[0].Stale != nil {
		t.Error("unchanged file reported as stale")
	}
}

// The journal must hold hashes and never content. This is the constraint the
// whole design rests on, so it gets a test that reads the bytes on disk.
func TestJournalStoresNoContent(t *testing.T) {
	dir := t.TempDir()
	const secret = "SENTINEL_FILE_CONTENT_THAT_MUST_NOT_BE_PERSISTED"
	write(t, dir, "a.txt", secret+"\n")

	jpath := filepath.Join(dir, "journal.json")
	j := LoadJournal(jpath)
	r := &Resolver{Root: dir, NoGit: true, Journal: j}
	if _, errs := r.Resolve([]Ref{{Path: "a.txt"}}); len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if err := j.Save(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(jpath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("journal contains file content:\n%s", data)
	}
	if !strings.Contains(string(data), "sha256") {
		t.Errorf("journal does not record a hash:\n%s", data)
	}
}

func TestGitProvenance(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()

	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	write(t, dir, "tracked.txt", "committed content\n")
	git("add", "tracked.txt")
	git("commit", "-qm", "first")
	write(t, dir, "untracked.txt", "never committed\n")

	r := &Resolver{Root: dir}
	got, errs := r.Resolve([]Ref{{Path: "tracked.txt"}, {Path: "untracked.txt"}})
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}

	byName := map[string]Resolved{}
	for _, res := range got {
		byName[filepath.Base(res.AbsPath)] = res
	}

	tracked := byName["tracked.txt"]
	if tracked.Git == nil {
		t.Fatal("tracked file has no git provenance")
	}
	if !tracked.Git.Recoverable {
		t.Error("committed content reported as unrecoverable")
	}
	if tracked.Git.Commit == "" {
		t.Error("no commit recorded")
	}

	untracked := byName["untracked.txt"]
	if untracked.Git == nil {
		t.Fatal("untracked file has no git provenance")
	}
	if untracked.Git.Recoverable {
		t.Error("uncommitted content reported as recoverable — it is not in the object DB")
	}
}

func TestResolveDisplayIsRelativeToRoot(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "pkg/deep/a.txt", "x\n")
	r := &Resolver{Root: dir, NoGit: true}

	got, _ := r.Resolve([]Ref{{Path: "pkg/deep/a.txt"}})
	if got[0].Display != "pkg/deep/a.txt" {
		t.Errorf("Display = %q, want relative path", got[0].Display)
	}
	if !filepath.IsAbs(got[0].AbsPath) {
		t.Errorf("AbsPath = %q, want absolute", got[0].AbsPath)
	}
}

func TestJournalSurvivesCorruption(t *testing.T) {
	dir := t.TempDir()
	jpath := filepath.Join(dir, "journal.json")
	if err := os.WriteFile(jpath, []byte("{not json at all"), 0o644); err != nil {
		t.Fatal(err)
	}

	j := LoadJournal(jpath)
	if j == nil {
		t.Fatal("LoadJournal returned nil on corrupt input; it must degrade to empty")
	}
	if j.Len() != 0 {
		t.Errorf("Len = %d, want 0", j.Len())
	}

	// And it must still be usable afterwards.
	j.Record("/some/path", "abc", 3, time.Now())
	if err := j.Save(); err != nil {
		t.Errorf("Save after corruption: %v", err)
	}
	if LoadJournal(jpath).Len() != 1 {
		t.Error("journal did not persist after recovering from corruption")
	}
}

func TestJournalNilIsUsable(t *testing.T) {
	var j *Journal
	if j.Check("/x", "sha") != nil {
		t.Error("nil journal reported staleness")
	}
	j.Record("/x", "sha", 1, time.Now()) // must not panic
	if err := j.Save(); err != nil {
		t.Errorf("nil journal Save = %v", err)
	}
}
