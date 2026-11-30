package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func seedTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/rules/conditions.ts", "const LADDER = [\n  'Disadvantage',\n]\nexport const MAX = 6\n")
	write("src/rules/hp.ts", "export function effectiveMaxHp() {}\n")
	write("README.md", "mentions LADDER in prose\n")
	// Both of these must be skipped, not merely ranked low.
	write("node_modules/pkg/index.js", "const LADDER = 'vendored'\n")
	write(".git/config", "LADDER\n")
	write("src/data/huge.json", strings.Repeat(`{"LADDER":1},`, 60000))
	return root
}

func TestSearchTreeFindsMatchesWithPathAndLine(t *testing.T) {
	root := seedTree(t)
	hits, scanned, err := searchTree(root, regexp.MustCompile("LADDER"), "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatal("scanned no files")
	}
	var paths []string
	for _, h := range hits {
		paths = append(paths, h.Path)
		if h.Line < 1 {
			t.Errorf("hit has no line number: %+v", h)
		}
		if h.Text == "" {
			t.Errorf("hit has no text: %+v", h)
		}
	}
	joined := strings.Join(paths, " ")
	if !strings.Contains(joined, "conditions.ts") {
		t.Errorf("missed the real match: %v", paths)
	}
}

// These directories would dominate the results and produce refs nobody can
// use, so they are skipped rather than ranked.
func TestSearchTreeSkipsVendorAndDotDirs(t *testing.T) {
	root := seedTree(t)
	hits, _, err := searchTree(root, regexp.MustCompile("LADDER"), "", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if strings.Contains(h.Path, "node_modules") {
			t.Errorf("searched node_modules: %s", h.Path)
		}
		if strings.Contains(h.Path, ".git") {
			t.Errorf("searched .git: %s", h.Path)
		}
	}
}

// A generated data file is too large to ground on; matching inside it yields
// a ref that cannot be used. This project has a 380 KB spells.json.
func TestSearchTreeSkipsOversizeFiles(t *testing.T) {
	root := seedTree(t)
	hits, _, err := searchTree(root, regexp.MustCompile("LADDER"), "", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if strings.Contains(h.Path, "huge.json") {
			t.Errorf("matched inside an oversize generated file: %s", h.Path)
		}
	}
}

func TestSearchTreeGlobFilter(t *testing.T) {
	root := seedTree(t)
	hits, _, err := searchTree(root, regexp.MustCompile("LADDER"), "*.ts", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("glob excluded everything")
	}
	for _, h := range hits {
		if !strings.HasSuffix(h.Path, ".ts") {
			t.Errorf("glob '*.ts' matched %s", h.Path)
		}
	}
}

func TestSearchTreeRespectsLimit(t *testing.T) {
	root := seedTree(t)
	hits, _, err := searchTree(root, regexp.MustCompile("."), "", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 3 {
		t.Errorf("got %d hits, want at most 3", len(hits))
	}
}

func TestSearchTreeNoMatches(t *testing.T) {
	root := seedTree(t)
	hits, scanned, err := searchTree(root, regexp.MustCompile("zzzznotpresent"), "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Errorf("got %d hits for an absent pattern", len(hits))
	}
	if scanned == 0 {
		t.Error("reported scanning nothing, which hides whether the search ran")
	}
}

// Results are ordered so the same query gives the same output twice.
func TestSearchTreeIsDeterministic(t *testing.T) {
	root := seedTree(t)
	first, _, _ := searchTree(root, regexp.MustCompile("export"), "", 20)
	second, _, _ := searchTree(root, regexp.MustCompile("export"), "", 20)
	if len(first) != len(second) {
		t.Fatalf("different hit counts across runs: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Errorf("hit %d differs across runs: %+v vs %+v", i, first[i], second[i])
		}
	}
}
