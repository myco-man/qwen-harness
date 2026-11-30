package patch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func intp(n int) *int { return &n }

func seed(t *testing.T, dir, name, content string) string {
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

const threeLines = "one\ntwo\nthree\n"

// A real delegation run returned "file": "@src/rules/conditions.ts", leaking
// the ref sigil. Anything applying that verbatim writes to a file named "@src".
func TestCleanPathStripsTheRefSigil(t *testing.T) {
	tests := map[string]string{
		"@src/rules/conditions.ts": "src/rules/conditions.ts",
		"src/rules/conditions.ts":  "src/rules/conditions.ts",
		`"@src/a.ts"`:              "src/a.ts",
		"@src/a.ts:40":             "src/a.ts",
		"@src/a.ts:40-90":          "src/a.ts:40-90",
		"./src/a.ts":               "src/a.ts",
		"  @src/a.ts  ":            "src/a.ts",
	}
	for in, want := range tests {
		if got := CleanPath(in); got != want {
			t.Errorf("CleanPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// A model that invents ../../etc/hosts must not be able to reach it.
func TestResolveRefusesEscapes(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{
		"../outside.txt",
		"../../etc/hosts",
		"src/../../escape.txt",
		"/etc/hosts",
		"",
		".",
	} {
		if _, err := Resolve(root, bad); err == nil {
			t.Errorf("Resolve(%q) succeeded; it must be refused", bad)
		}
	}

	// And a legitimate nested path is allowed.
	got, err := Resolve(root, "src/rules/a.ts")
	if err != nil {
		t.Fatalf("Resolve of a contained path failed: %v", err)
	}
	if !strings.HasPrefix(got, root) {
		t.Errorf("Resolve = %q, want it under %q", got, root)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		p    Patch
		want string
	}{
		{"insert ok", Patch{File: "a.ts", Code: "x", InsertAfterLine: intp(2)}, ""},
		{"replace ok", Patch{File: "a.ts", Code: "x", ReplaceLines: &Range{2, 3}}, ""},
		{"no file", Patch{Code: "x", InsertAfterLine: intp(1)}, "no file"},
		{"no code", Patch{File: "a.ts", InsertAfterLine: intp(1)}, "no code"},
		{"neither op", Patch{File: "a.ts", Code: "x"}, "neither"},
		{"both ops", Patch{File: "a.ts", Code: "x",
			InsertAfterLine: intp(1), ReplaceLines: &Range{1, 2}}, "ambiguous"},
		{"negative insert", Patch{File: "a.ts", Code: "x", InsertAfterLine: intp(-1)}, "negative"},
		{"zero-based replace", Patch{File: "a.ts", Code: "x", ReplaceLines: &Range{0, 1}}, "1-based"},
		{"inverted replace", Patch{File: "a.ts", Code: "x", ReplaceLines: &Range{5, 2}}, "ends before"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.p.Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want an error mentioning %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestPlanInsert(t *testing.T) {
	root := t.TempDir()
	seed(t, root, "a.txt", threeLines)

	res, err := Plan(root, Patch{File: "a.txt", Code: "inserted", InsertAfterLine: intp(2)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"one", "two", "inserted", "three"}
	if strings.Join(res.After, "|") != strings.Join(want, "|") {
		t.Errorf("After = %v, want %v", res.After, want)
	}
	if res.Added != 1 || res.Removed != 0 {
		t.Errorf("Added/Removed = %d/%d, want 1/0", res.Added, res.Removed)
	}
}

func TestPlanInsertAtTopAndBottom(t *testing.T) {
	root := t.TempDir()
	seed(t, root, "a.txt", threeLines)

	top, err := Plan(root, Patch{File: "a.txt", Code: "first", InsertAfterLine: intp(0)})
	if err != nil {
		t.Fatal(err)
	}
	if top.After[0] != "first" {
		t.Errorf("insert at 0 gave %v", top.After)
	}

	bottom, err := Plan(root, Patch{File: "a.txt", Code: "last", InsertAfterLine: intp(3)})
	if err != nil {
		t.Fatal(err)
	}
	if bottom.After[len(bottom.After)-1] != "last" {
		t.Errorf("insert at EOF gave %v", bottom.After)
	}
}

func TestPlanReplace(t *testing.T) {
	root := t.TempDir()
	seed(t, root, "a.txt", threeLines)

	res, err := Plan(root, Patch{File: "a.txt", Code: "X\nY", ReplaceLines: &Range{2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"one", "X", "Y"}
	if strings.Join(res.After, "|") != strings.Join(want, "|") {
		t.Errorf("After = %v, want %v", res.After, want)
	}
	if res.Removed != 2 || res.Added != 2 {
		t.Errorf("Added/Removed = %d/%d, want 2/2", res.Added, res.Removed)
	}
}

func TestPlanRefusesOutOfRangeLines(t *testing.T) {
	root := t.TempDir()
	seed(t, root, "a.txt", threeLines)

	if _, err := Plan(root, Patch{File: "a.txt", Code: "x", InsertAfterLine: intp(99)}); err == nil {
		t.Error("insert past EOF was accepted")
	}
	if _, err := Plan(root, Patch{File: "a.txt", Code: "x", ReplaceLines: &Range{99, 100}}); err == nil {
		t.Error("replace past EOF was accepted")
	}
	// A range whose end overshoots is clamped rather than refused: the start
	// is what locates the edit.
	if _, err := Plan(root, Patch{File: "a.txt", Code: "x", ReplaceLines: &Range{2, 99}}); err != nil {
		t.Errorf("replace with an overshooting end should clamp, got %v", err)
	}
}

// A patch is only meaningful relative to what the model was shown. Applying
// one to different content is how a correct edit lands in the wrong place.
func TestPlanRefusesOnChangedFile(t *testing.T) {
	root := t.TempDir()
	path := seed(t, root, "a.txt", threeLines)

	sha, err := HashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := Patch{File: "a.txt", Code: "x", InsertAfterLine: intp(1), BaseSHA256: sha}

	if _, err := Plan(root, p); err != nil {
		t.Fatalf("matching hash was refused: %v", err)
	}

	seed(t, root, "a.txt", "one\ntwo\nthree\nfour\n") // something else wrote
	_, err = Plan(root, p)
	if err == nil {
		t.Fatal("stale patch was accepted against changed content")
	}
	if !strings.Contains(err.Error(), "changed since") {
		t.Errorf("error %q does not explain the mismatch", err)
	}
}

func TestApplyWritesAtomically(t *testing.T) {
	root := t.TempDir()
	path := seed(t, root, "a.txt", threeLines)

	res, err := Plan(root, Patch{File: "a.txt", Code: "inserted", InsertAfterLine: intp(1)})
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(res); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "one\ninserted\ntwo\nthree\n" {
		t.Errorf("file = %q", got)
	}
	// No temp file left behind.
	if _, err := os.Stat(path + ".qh-tmp"); err == nil {
		t.Error("temp file survived the write")
	}
}

func TestParseSingleAndBatch(t *testing.T) {
	one, err := Parse([]byte(`{"file":"a.ts","code":"x","insert_after_line":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(one) != 1 || one[0].File != "a.ts" {
		t.Errorf("single parse = %+v", one)
	}

	many, err := Parse([]byte(`{"patches":[
		{"file":"a.ts","code":"x","insert_after_line":1},
		{"file":"b.ts","code":"y","replace_lines":{"start":2,"end":3}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(many) != 2 {
		t.Fatalf("batch parse gave %d patches", len(many))
	}
	if many[1].ReplaceLines == nil || many[1].ReplaceLines.Start != 2 {
		t.Errorf("batch patch 2 = %+v", many[1])
	}
}

func TestParseErrors(t *testing.T) {
	for name, in := range map[string]string{
		"empty":       "",
		"whitespace":  "   \n",
		"not json":    "this is prose",
		"no file":     `{"code":"x","insert_after_line":1}`,
		"empty batch": `{"patches":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(in)); err == nil {
				t.Errorf("Parse(%q) succeeded", in)
			}
		})
	}
}

func TestDiffShowsRemovedAndAdded(t *testing.T) {
	root := t.TempDir()
	seed(t, root, "a.txt", "one\ntwo\nthree\nfour\nfive\n")

	res, err := Plan(root, Patch{File: "a.txt", Code: "NEW", ReplaceLines: &Range{3, 3}})
	if err != nil {
		t.Fatal(err)
	}
	d := Diff("a.txt", res, 1)

	if !strings.Contains(d, "-three") {
		t.Errorf("diff does not show the removal:\n%s", d)
	}
	if !strings.Contains(d, "+NEW") {
		t.Errorf("diff does not show the addition:\n%s", d)
	}
	if !strings.Contains(d, " two") || !strings.Contains(d, " four") {
		t.Errorf("diff is missing context lines:\n%s", d)
	}
}

func TestSplitLinesDropsOnlyTheTrailingNewline(t *testing.T) {
	if got := splitLines("a\nb\n"); len(got) != 2 {
		t.Errorf("splitLines(\"a\\nb\\n\") = %v, want 2 lines", got)
	}
	if got := splitLines("a\nb"); len(got) != 2 {
		t.Errorf("splitLines(\"a\\nb\") = %v, want 2 lines", got)
	}
	// A deliberate blank final line is preserved.
	if got := splitLines("a\n\n"); len(got) != 2 {
		t.Errorf("splitLines(\"a\\n\\n\") = %v, want 2 lines", got)
	}
}
