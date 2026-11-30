package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func intp(n int) *int { return &n }

func writeCase(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Wilson is what makes the suite honest, so it gets checked against values
// computed independently rather than against itself.
func TestWilson(t *testing.T) {
	tests := []struct {
		k, n           int
		wantLo, wantHi float64
	}{
		// Hand-computed from the 1927 formula at z=1.96.
		{5, 5, 0.566, 1.000},
		{4, 5, 0.376, 0.964},
		{0, 5, 0.000, 0.434},
		{30, 30, 0.886, 1.000},
		{1, 2, 0.095, 0.905},
	}
	for _, tt := range tests {
		lo, hi := Wilson(tt.k, tt.n)
		if math.Abs(lo-tt.wantLo) > 0.002 || math.Abs(hi-tt.wantHi) > 0.002 {
			t.Errorf("Wilson(%d,%d) = %.3f-%.3f, want %.3f-%.3f",
				tt.k, tt.n, lo, hi, tt.wantLo, tt.wantHi)
		}
	}
}

// A perfect score must not claim certainty, and must not produce a nonsensical
// interval. This is the specific failure of the normal approximation that
// motivated using Wilson.
func TestWilsonPerfectScoreIsNotCertain(t *testing.T) {
	lo, hi := Wilson(5, 5)
	if lo >= 1.0 {
		t.Errorf("lower bound %.3f claims certainty from 5 samples", lo)
	}
	if hi > 1.0 {
		t.Errorf("upper bound %.3f exceeds 100%%", hi)
	}
	if lo > 1.0 {
		t.Error("lower bound above the point estimate")
	}

	// And the whole point: 5/5 cannot be distinguished from 4/5.
	loLow, hiLow := Wilson(4, 5)
	if loLow > hi || hiLow < lo {
		t.Error("5/5 and 4/5 intervals do not overlap at n=5; they must, " +
			"or the suite would license claims it cannot support")
	}
}

func TestWilsonZeroTrials(t *testing.T) {
	lo, hi := Wilson(0, 0)
	if lo != 0 || hi != 1 {
		t.Errorf("Wilson(0,0) = %.2f-%.2f, want the uninformative 0-1", lo, hi)
	}
}

func TestExecuteCountsPassesAndDeduplicatesFailures(t *testing.T) {
	c := Case{
		Name:   "alt",
		Prompt: "p",
		Runs:   5,
		Assert: Assertions{MaxWords: intp(2)},
	}

	call := 0
	r := &Runner{Run: func(context.Context, Case) (Output, error) {
		call++
		if call%2 == 1 {
			return Output{Text: "ok"}, nil // 2 words or fewer: passes
		}
		return Output{Text: "this one has far too many words"}, nil
	}}

	rep, err := r.Execute(context.Background(), []Case{c})
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Results[0]
	if res.Passes != 3 || res.Runs != 5 {
		t.Errorf("passes %d/%d, want 3/5", res.Passes, res.Runs)
	}
	if len(res.Failures) != 1 {
		t.Fatalf("got %d distinct failures, want 1 (deduplicated): %v", len(res.Failures), res.Failures)
	}
	for msg, count := range res.Failures {
		if count != 2 {
			t.Errorf("failure %q counted %d times, want 2", msg, count)
		}
	}
}

// A backend error is not a quality signal. Counting it as a failure would
// blame the prompt for a network problem.
func TestExecuteSeparatesErrorsFromFailures(t *testing.T) {
	r := &Runner{Run: func(context.Context, Case) (Output, error) {
		return Output{}, errors.New("connection refused")
	}}
	rep, err := r.Execute(context.Background(), []Case{
		{Name: "down", Prompt: "p", Runs: 3, Assert: Assertions{MaxWords: intp(5)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := rep.Results[0]
	if res.Errors != 3 {
		t.Errorf("Errors = %d, want 3", res.Errors)
	}
	if len(res.Failures) != 0 {
		t.Errorf("errors leaked into assertion failures: %v", res.Failures)
	}
	if res.ErrorText == "" {
		t.Error("ErrorText empty; the user cannot tell why it errored")
	}
	// An all-errored suite has demonstrated nothing and must not pass.
	if rep.Passed() {
		t.Error("Passed() true despite every run erroring")
	}
}

func TestExecuteRecordsCost(t *testing.T) {
	r := &Runner{Run: func(context.Context, Case) (Output, error) {
		return Output{Text: "ok", CompletionTokens: 10, Latency: 100_000_000}, nil
	}}
	rep, _ := r.Execute(context.Background(), []Case{
		{Name: "c", Prompt: "p", Runs: 2, Assert: Assertions{MaxWords: intp(5)}},
	})
	res := rep.Results[0]
	if res.MeanCompletionTokens != 10 {
		t.Errorf("MeanCompletionTokens = %v, want 10", res.MeanCompletionTokens)
	}
	if res.MeanLatencyMS != 100 {
		t.Errorf("MeanLatencyMS = %v, want 100", res.MeanLatencyMS)
	}
}

func TestExecuteDefaultsRuns(t *testing.T) {
	calls := 0
	r := &Runner{Run: func(context.Context, Case) (Output, error) {
		calls++
		return Output{Text: "ok"}, nil
	}}
	if _, err := r.Execute(context.Background(), []Case{
		{Name: "c", Prompt: "p", Assert: Assertions{MaxWords: intp(5)}},
	}); err != nil {
		t.Fatal(err)
	}
	if calls != DefaultRuns {
		t.Errorf("made %d runs, want DefaultRuns=%d", calls, DefaultRuns)
	}
}

// The comparison rule is the most valuable thing here: it is what stops a
// 3/5 -> 4/5 wobble being reported as an improvement.
func TestCompareRequiresNonOverlappingIntervals(t *testing.T) {
	base := Report{Results: []CaseResult{
		{Name: "wobble", Runs: 5, Passes: 3},
		{Name: "collapse", Runs: 30, Passes: 30},
	}}
	cur := Report{Results: []CaseResult{
		{Name: "wobble", Runs: 5, Passes: 4},
		{Name: "collapse", Runs: 30, Passes: 5},
	}}

	deltas := Compare(base, cur)
	if len(deltas) != 2 {
		t.Fatalf("got %d deltas, want 2", len(deltas))
	}
	byName := map[string]Delta{}
	for _, d := range deltas {
		byName[d.Name] = d
	}

	if byName["wobble"].Meaningful {
		t.Error("3/5 -> 4/5 at n=5 reported as meaningful; it is noise")
	}
	if !byName["collapse"].Meaningful {
		t.Error("30/30 -> 5/30 not reported as meaningful; that is a real regression")
	}
	if byName["collapse"].Improvement {
		t.Error("a collapse was labelled an improvement")
	}
}

func TestCompareIgnoresNewCases(t *testing.T) {
	base := Report{Results: []CaseResult{{Name: "old", Runs: 5, Passes: 5}}}
	cur := Report{Results: []CaseResult{
		{Name: "old", Runs: 5, Passes: 5},
		{Name: "brand-new", Runs: 5, Passes: 1},
	}}
	if n := len(Compare(base, cur)); n != 1 {
		t.Errorf("got %d deltas, want 1 — a new case has no baseline to compare", n)
	}
}

func TestLoadCase(t *testing.T) {
	dir := t.TempDir()
	path := writeCase(t, dir, "ok", `---
{
  "description": "a description",
  "profile": "terse",
  "runs": 3,
  "assert": { "max_words": 50, "no_emoji": true }
}
---

The prompt body.
`)
	c, err := LoadCase(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "ok" || c.Profile != "terse" || c.Runs != 3 {
		t.Errorf("case = %+v", c)
	}
	if c.Prompt != "The prompt body." {
		t.Errorf("Prompt = %q", c.Prompt)
	}
	if c.Assert.MaxWords == nil || *c.Assert.MaxWords != 50 {
		t.Errorf("MaxWords = %v", c.Assert.MaxWords)
	}
}

func TestLoadCaseErrors(t *testing.T) {
	dir := t.TempDir()
	tests := map[string]string{
		"no frontmatter": "just a prompt\n",
		"unclosed":       "---\n{\"assert\":{\"max_words\":5}}\n\nbody\n",
		"bad json":       "---\n{not json}\n---\n\nbody\n",
		"no body":        "---\n{\"assert\":{\"max_words\":5}}\n---\n\n",
		// A case that checks nothing always passes, which is worse than no case.
		"no assertions": "---\n{\"description\":\"x\",\"assert\":{}}\n---\n\nbody\n",
		// A misspelled assertion would silently never fire.
		"unknown assertion key": "---\n{\"assert\":{\"max_wordz\":5}}\n---\n\nbody\n",
		"bad regex":             "---\n{\"assert\":{\"regex\":[\"[unclosed\"]}}\n---\n\nbody\n",
		"contradictory words":   "---\n{\"assert\":{\"min_words\":50,\"max_words\":10}}\n---\n\nbody\n",
		"sentences conflict":    "---\n{\"assert\":{\"sentences\":4,\"max_sentences\":6}}\n---\n\nbody\n",
		"bad schema":            "---\n{\"assert\":{\"json_schema\":{\"type\":\"nope\"}}}\n---\n\nbody\n",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			path := writeCase(t, dir, Slugish(name), body)
			if _, err := LoadCase(path); err == nil {
				t.Error("want error, got nil")
			}
		})
	}
}

// Slugish is a test helper for filenames.
func Slugish(s string) string { return strings.ReplaceAll(s, " ", "-") }

func TestLoadDirSortsAndRejectsBadCases(t *testing.T) {
	dir := t.TempDir()
	good := "---\n{\"assert\":{\"max_words\":5}}\n---\n\nbody\n"
	writeCase(t, dir, "zeta", good)
	writeCase(t, dir, "alpha", good)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 {
		t.Fatalf("got %d cases, want 2 (the .txt ignored)", len(cases))
	}
	if cases[0].Name != "alpha" || cases[1].Name != "zeta" {
		t.Errorf("not sorted: %v", cases)
	}

	// One bad case must fail the load rather than being skipped: a suite that
	// quietly runs five of six cases reports a misleading green.
	writeCase(t, dir, "broken", "---\n{bad}\n---\n\nbody\n")
	if _, err := LoadDir(dir); err == nil {
		t.Error("LoadDir ignored a broken case file")
	}
}

func TestReportRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "base.json")
	rep := Report{Results: []CaseResult{
		{Name: "a", Runs: 5, Passes: 4, Failures: map[string]int{"too long": 1}},
	}}
	if err := SaveReport(path, rep); err != nil {
		t.Fatal(err)
	}
	back, err := LoadReport(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Results) != 1 || back.Results[0].Passes != 4 {
		t.Errorf("round trip lost data: %+v", back.Results)
	}
}

func TestPassedRequiresEveryRun(t *testing.T) {
	if (Report{Results: []CaseResult{{Runs: 5, Passes: 5}}}).Passed() != true {
		t.Error("5/5 should pass")
	}
	if (Report{Results: []CaseResult{{Runs: 5, Passes: 4}}}).Passed() {
		t.Error("4/5 should not pass")
	}
}

// The shipped example cases must all load, or the first thing a user runs is
// a parse error.
func TestShippedExampleCasesLoad(t *testing.T) {
	dir := filepath.Join("..", "..", "examples", "evals")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("examples/evals not present")
	}
	cases, err := LoadDir(dir)
	if err != nil {
		t.Fatalf("shipped cases do not load: %v", err)
	}
	if len(cases) == 0 {
		t.Fatal("no shipped cases found")
	}
	for _, c := range cases {
		if c.Description == "" {
			t.Errorf("case %q has no description; the report cannot say what it guards", c.Name)
		}
	}
}

func TestAssertionsJSONRoundTrip(t *testing.T) {
	// Guards against a field being added to Assertions without a json tag,
	// which would make it unsettable from a case file.
	in := Assertions{MaxWords: intp(10), NoEmoji: true, Contains: []string{"x"}}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Assertions
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if out.MaxWords == nil || *out.MaxWords != 10 || !out.NoEmoji || len(out.Contains) != 1 {
		t.Errorf("round trip lost fields: %s", data)
	}
	_ = fmt.Sprint(out)
}
