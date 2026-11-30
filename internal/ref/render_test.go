package ref

import (
	"strings"
	"testing"
)

// The hash in the header is what makes patch provenance usable: a model
// producing an edit can echo it as base_sha256, and internal/patch then
// refuses to apply that edit to different content. The guard existed first
// and never fired, because nothing was supplying the hash.
func TestRenderIncludesContentHash(t *testing.T) {
	res := Resolved{
		Ref:     Ref{Path: "a.ts", Start: 1, End: 2},
		Display: "a.ts",
		Content: "one\ntwo",
		Lines:   10,
		SHA256:  "087dfeb664cf1234567890abcdef1234567890abcdef1234567890abcdef1234",
	}
	got := Render(res)
	if !strings.Contains(got, "sha 087dfeb664cf") {
		t.Errorf("header has no hash:\n%s", got)
	}
	// Short enough to be quotable by a model, not the full 64 chars.
	if strings.Contains(got, res.SHA256) {
		t.Errorf("header carries the full hash; 12 chars is enough to quote:\n%s", got)
	}
	if !strings.Contains(got, "@a.ts:1-2") {
		t.Errorf("header lost the ref:\n%s", got)
	}
	if !strings.Contains(got, "lines 1-2 of 10") {
		t.Errorf("header lost the line span:\n%s", got)
	}
}

func TestRenderWithoutHashStillWellFormed(t *testing.T) {
	got := Render(Resolved{
		Ref: Ref{Path: "a.ts"}, Display: "a.ts", Content: "x", Lines: 1,
	})
	if !strings.Contains(got, "(1 lines)") {
		t.Errorf("header malformed without a hash:\n%s", got)
	}
	if strings.Contains(got, "sha") {
		t.Errorf("header mentions a hash it does not have:\n%s", got)
	}
}

func TestRenderNumbersLinesFromTheRefStart(t *testing.T) {
	got := Render(Resolved{
		Ref: Ref{Path: "a.ts", Start: 40, End: 41}, Display: "a.ts",
		Content: "forty\nforty-one", Lines: 100,
	})
	// Line numbers must be the file's, not the slice's: a model asked about
	// lines 40-41 should cite 40, not 1.
	if !strings.Contains(got, "40 | forty") {
		t.Errorf("lines not numbered from the ref start:\n%s", got)
	}
}
