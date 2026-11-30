// Package patch applies structured edits a model produced.
//
// The division of labour is deliberate and matches the rest of the harness:
// the model emits a described change, and the harness decides whether it is
// safe and performs the write. The model never touches the filesystem. That is
// not timidity — it is what makes the edit reviewable, refusable and
// reversible, and it is the only reason a 4B's output can be let near a
// working tree at all.
//
// Three guards, each from an observed failure rather than imagination:
//
//   - **Path sanitising.** A real delegation run returned
//     `"file": "@src/rules/conditions.ts"`, leaking the ref sigil into the
//     output. Anything applying that verbatim writes to a file named "@src".
//   - **Containment.** A path escaping the working directory is refused. A
//     model that invents `../../etc/hosts` must not be able to reach it.
//   - **Provenance.** A patch records the hash of the file it was computed
//     against; applying it to different content is refused. A patch is only
//     meaningful relative to what the model was shown.
package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Patch is one edit to one file. Exactly one of InsertAfterLine or
// ReplaceLines must be set: an edit that could be either is ambiguous, and
// guessing is how a patch lands in the wrong place.
type Patch struct {
	File string `json:"file"`
	Code string `json:"code"`

	// InsertAfterLine places Code after the given 1-based line. 0 means the
	// top of the file.
	InsertAfterLine *int `json:"insert_after_line,omitempty"`
	// ReplaceLines swaps out an inclusive 1-based range.
	ReplaceLines *Range `json:"replace_lines,omitempty"`

	// BaseSHA256 is the hash of the whole file the patch was computed
	// against. When present, Apply refuses on a mismatch.
	BaseSHA256 string `json:"base_sha256,omitempty"`

	Rationale   string   `json:"rationale,omitempty"`
	Assumptions []string `json:"assumptions,omitempty"`
}

type Range struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Set is a batch. A model asked for several edits returns this shape, and a
// batch is applied all-or-nothing: half-applied edits are worse than none,
// because the tree is then in a state neither the model nor the user has seen.
type Set struct {
	Patches []Patch `json:"patches"`
}

// Parse reads either a single patch or a {"patches":[...]} batch.
func Parse(data []byte) ([]Patch, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, fmt.Errorf("no patch given")
	}

	var set Set
	if err := json.Unmarshal([]byte(trimmed), &set); err == nil && len(set.Patches) > 0 {
		return set.Patches, nil
	}
	var one Patch
	if err := json.Unmarshal([]byte(trimmed), &one); err != nil {
		return nil, fmt.Errorf("not a patch or a patch set: %w", err)
	}
	if one.File == "" {
		return nil, fmt.Errorf("patch has no file")
	}
	return []Patch{one}, nil
}

// CleanPath strips the ref sigil and normalises, without checking the result
// is contained — Resolve does that.
//
// The sigil strip exists because models echo the `@path` form they were shown.
func CleanPath(p string) string {
	p = strings.TrimSpace(p)
	// Quotes come off first: a model that echoes @"path" puts the sigil
	// inside them, so stripping in the other order leaves it attached.
	p = strings.Trim(p, `"'`)
	p = strings.TrimPrefix(p, "@")
	p = strings.Trim(p, `"'`)
	// A range suffix is meaningful in a ref and meaningless in a target path.
	if i := strings.LastIndex(p, ":"); i > 0 {
		if rest := p[i+1:]; rest != "" && strings.IndexFunc(rest, func(r rune) bool {
			return r < '0' || r > '9'
		}) == -1 {
			p = p[:i]
		}
	}
	return filepath.Clean(p)
}

// Resolve turns a patch's file into an absolute path inside root, refusing
// anything that escapes it.
func Resolve(root, file string) (string, error) {
	clean := CleanPath(file)
	if clean == "" || clean == "." {
		return "", fmt.Errorf("empty target path")
	}

	abs := clean
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, clean)
	}
	abs = filepath.Clean(abs)

	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(rootAbs, abs)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the working directory", clean)
	}
	return abs, nil
}

// Validate checks a patch's shape without touching the filesystem.
func (p Patch) Validate() error {
	if strings.TrimSpace(p.File) == "" {
		return fmt.Errorf("no file")
	}
	if p.Code == "" {
		return fmt.Errorf("no code")
	}
	hasInsert, hasReplace := p.InsertAfterLine != nil, p.ReplaceLines != nil
	switch {
	case hasInsert && hasReplace:
		return fmt.Errorf("both insert_after_line and replace_lines set; an edit that could be either is ambiguous")
	case !hasInsert && !hasReplace:
		return fmt.Errorf("neither insert_after_line nor replace_lines set")
	}
	if hasInsert && *p.InsertAfterLine < 0 {
		return fmt.Errorf("insert_after_line %d is negative", *p.InsertAfterLine)
	}
	if hasReplace {
		r := *p.ReplaceLines
		if r.Start < 1 {
			return fmt.Errorf("replace_lines.start %d is not a 1-based line", r.Start)
		}
		if r.End < r.Start {
			return fmt.Errorf("replace_lines %d-%d ends before it starts", r.Start, r.End)
		}
	}
	return nil
}

// Result is the outcome of planning a patch: the file's new content, plus
// enough context to show a diff.
type Result struct {
	Path     string
	Before   []string
	After    []string
	FirstHit int // 1-based line where the change starts
	Removed  int
	Added    int
}

// Plan computes the new file content without writing it. Every refusal happens
// here, so Apply is a write and nothing else.
func Plan(root string, p Patch) (*Result, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	path, err := Resolve(root, p.File)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if p.BaseSHA256 != "" {
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != p.BaseSHA256 {
			return nil, fmt.Errorf(
				"%s has changed since the patch was computed (want %s, have %s); re-run the task against the current file",
				p.File, p.BaseSHA256[:12], got[:12])
		}
	}

	before := splitLines(string(data))
	code := splitLines(strings.TrimRight(p.Code, "\n"))

	var after []string
	res := &Result{Path: path, Before: before, Added: len(code)}

	switch {
	case p.InsertAfterLine != nil:
		at := *p.InsertAfterLine
		if at > len(before) {
			return nil, fmt.Errorf("insert_after_line %d is past the end of %s (%d lines)",
				at, p.File, len(before))
		}
		after = append(after, before[:at]...)
		after = append(after, code...)
		after = append(after, before[at:]...)
		res.FirstHit = at + 1

	case p.ReplaceLines != nil:
		r := *p.ReplaceLines
		if r.Start > len(before) {
			return nil, fmt.Errorf("replace_lines starts at %d, past the end of %s (%d lines)",
				r.Start, p.File, len(before))
		}
		end := r.End
		if end > len(before) {
			end = len(before)
		}
		after = append(after, before[:r.Start-1]...)
		after = append(after, code...)
		after = append(after, before[end:]...)
		res.FirstHit = r.Start
		res.Removed = end - r.Start + 1
	}

	res.After = after
	return res, nil
}

// Apply writes a planned change atomically.
func Apply(res *Result) error {
	content := strings.Join(res.After, "\n") + "\n"
	tmp := res.Path + ".qh-tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, res.Path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Diff renders the change with context lines, for review before writing.
//
// A real diff algorithm is unnecessary here: the change is described rather
// than inferred, so exactly which lines moved is already known.
func Diff(display string, res *Result, context int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", display, display)

	start := res.FirstHit - 1 - context
	if start < 0 {
		start = 0
	}
	for i := start; i < res.FirstHit-1; i++ {
		fmt.Fprintf(&b, " %s\n", res.Before[i])
	}
	for i := 0; i < res.Removed; i++ {
		if idx := res.FirstHit - 1 + i; idx < len(res.Before) {
			fmt.Fprintf(&b, "-%s\n", res.Before[idx])
		}
	}
	addedFrom := res.FirstHit - 1
	for i := 0; i < res.Added && addedFrom+i < len(res.After); i++ {
		fmt.Fprintf(&b, "+%s\n", res.After[addedFrom+i])
	}
	tailFrom := res.FirstHit - 1 + res.Removed
	for i := 0; i < context && tailFrom+i < len(res.Before); i++ {
		fmt.Fprintf(&b, " %s\n", res.Before[tailFrom+i])
	}
	return b.String()
}

// HashFile returns a file's sha256, so a caller can stamp provenance onto a
// patch before handing the task to a model.
func HashFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	// A trailing newline yields a final empty element that is not a line.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}
