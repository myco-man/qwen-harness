// Package eval measures output quality so a prompt change can be judged
// instead of guessed at.
//
// The governing constraint is that the thing under test is stochastic. A 4B at
// temperature 0.7 gives different answers to the same prompt, so a suite that
// reported pass/fail from one sample per case would license confident claims
// about changes that are really coin flips. Every case therefore runs N times
// and reports a pass RATE with a confidence interval, and a comparison against
// a baseline only calls a difference real when the intervals do not overlap.
//
// That makes the suite honest at the cost of making it slow, and honest about
// being underpowered: at N=5 the interval on 5/5 runs from 57% to 100%, which
// cannot be distinguished from 4/5. Small N catches catastrophic regressions
// and nothing subtler. See Wilson.
package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultRuns is a smoke-test sample size, not a measurement one. Raising it
// is the only way to resolve moderate differences; see the package comment.
const DefaultRuns = 5

// Case is one eval, loaded from a markdown file with JSON frontmatter — the
// same shape as a verb, so there is one file format to learn.
type Case struct {
	Name string `json:"-"`
	Path string `json:"-"`
	// Prompt is the file body.
	Prompt string `json:"-"`

	Description string     `json:"description,omitempty"`
	Profile     string     `json:"profile,omitempty"`
	Verb        string     `json:"verb,omitempty"`
	Runs        int        `json:"runs,omitempty"`
	Temperature *float64   `json:"temperature,omitempty"`
	Assert      Assertions `json:"assert"`
}

// Output is one generation. Cost is recorded because a prompt change that
// improves quality while doubling latency is a trade, not a win, and a suite
// that reports only correctness hides half the decision.
type Output struct {
	Text             string
	PromptTokens     int
	CompletionTokens int
	Latency          time.Duration
}

// CaseResult aggregates the runs of one case.
type CaseResult struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Runs        int            `json:"runs"`
	Passes      int            `json:"passes"`
	Errors      int            `json:"errors"`
	Failures    map[string]int `json:"failures,omitempty"` // message -> times seen
	ErrorText   string         `json:"error_text,omitempty"`

	MeanLatencyMS        float64 `json:"mean_latency_ms"`
	MeanCompletionTokens float64 `json:"mean_completion_tokens"`
}

// Rate is the observed pass rate over non-errored runs.
func (r CaseResult) Rate() float64 {
	n := r.Runs - r.Errors
	if n <= 0 {
		return 0
	}
	return float64(r.Passes) / float64(n)
}

// Interval is the Wilson score interval for the pass rate.
func (r CaseResult) Interval() (lo, hi float64) {
	return Wilson(r.Passes, r.Runs-r.Errors)
}

// Report is a whole suite run, serialisable so it can act as a baseline.
type Report struct {
	When    time.Time    `json:"when"`
	Results []CaseResult `json:"results"`
}

// Passed reports whether every case passed every non-errored run. Errors count
// as not passing: a suite that cannot reach the backend has not demonstrated
// anything.
func (rep Report) Passed() bool {
	for _, r := range rep.Results {
		if r.Errors > 0 || r.Passes != r.Runs {
			return false
		}
	}
	return true
}

// Wilson returns the 95% Wilson score interval for k successes in n trials.
//
// Wilson rather than the normal approximation because the normal interval is
// badly wrong at the extremes — it gives zero width for 5/5, which is exactly
// the case a small eval suite hits most often and exactly where an honest
// width matters most. Formula: Wilson, E.B. (1927), JASA 22(158), 209-212.
func Wilson(k, n int) (lo, hi float64) {
	if n <= 0 {
		return 0, 1
	}
	const z = 1.96
	p := float64(k) / float64(n)
	fn := float64(n)
	denom := 1 + z*z/fn
	centre := p + z*z/(2*fn)
	margin := z * math.Sqrt(p*(1-p)/fn+z*z/(4*fn*fn))

	lo = (centre - margin) / denom
	hi = (centre + margin) / denom
	return math.Max(0, lo), math.Min(1, hi)
}

// Runner executes cases. Run is injected so the package is testable with a
// stub and carries no dependency on cmd/ or on a live backend.
type Runner struct {
	Run func(ctx context.Context, c Case) (Output, error)
	// Progress, if set, is called before each run. A ten-case suite against a
	// 27 tok/s model takes minutes, and a silent tool looks hung.
	Progress func(c Case, run, of int)
}

// Execute runs every case and aggregates the results.
func (r *Runner) Execute(ctx context.Context, cases []Case) (Report, error) {
	rep := Report{When: time.Now()}

	for _, c := range cases {
		runs := c.Runs
		if runs <= 0 {
			runs = DefaultRuns
		}

		res := CaseResult{
			Name:        c.Name,
			Description: c.Description,
			Runs:        runs,
			Failures:    map[string]int{},
		}
		var totalLatency time.Duration
		var totalCompletion int

		for i := 0; i < runs; i++ {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			if r.Progress != nil {
				r.Progress(c, i+1, runs)
			}

			out, err := r.Run(ctx, c)
			if err != nil {
				// An unreachable backend is not a quality signal. Counting it
				// as a failure would blame the prompt for a network problem.
				res.Errors++
				if res.ErrorText == "" {
					res.ErrorText = err.Error()
				}
				continue
			}

			totalLatency += out.Latency
			totalCompletion += out.CompletionTokens

			if fails := c.Assert.Check(out.Text); len(fails) == 0 {
				res.Passes++
			} else {
				for _, f := range fails {
					res.Failures[f]++
				}
			}
		}

		if ok := runs - res.Errors; ok > 0 {
			res.MeanLatencyMS = float64(totalLatency.Milliseconds()) / float64(ok)
			res.MeanCompletionTokens = float64(totalCompletion) / float64(ok)
		}
		rep.Results = append(rep.Results, res)
	}
	return rep, nil
}

// ---------------------------------------------------------------- loading

// LoadDir reads every .md case in dir, sorted by name.
func LoadDir(dir string) ([]Case, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".md" {
			continue
		}
		c, err := LoadCase(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		cases = append(cases, c)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	return cases, nil
}

// LoadCase parses one case file: JSON frontmatter between --- fences, then the
// prompt body.
func LoadCase(path string) (Case, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Case{}, err
	}
	name := strings.TrimSuffix(filepath.Base(path), ".md")
	c := Case{Name: name, Path: path}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return Case{}, fmt.Errorf("%s: missing --- frontmatter block", path)
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end == -1 {
		return Case{}, fmt.Errorf("%s: frontmatter opened with --- but never closed", path)
	}

	// DisallowUnknownFields so a misspelled assertion is an error rather than
	// a check that silently never runs.
	dec := json.NewDecoder(strings.NewReader(strings.Join(lines[1:end], "\n")))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Case{}, fmt.Errorf("%s: frontmatter: %w", path, err)
	}

	c.Prompt = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	if c.Prompt == "" {
		return Case{}, fmt.Errorf("%s: case has no prompt body", path)
	}
	if err := c.Assert.Validate(); err != nil {
		return Case{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ---------------------------------------------------------------- comparison

// Delta is one case's movement against a baseline.
type Delta struct {
	Name        string
	Was, Now    CaseResult
	Meaningful  bool // intervals do not overlap
	Improvement bool
}

// Compare diffs a report against a baseline.
//
// A difference is reported as meaningful only when the two Wilson intervals do
// not overlap. This is the whole point of the package: without it, "my new
// prompt scores 4/5 instead of 3/5" is indistinguishable from noise, and the
// suite would hand out false confidence with a number attached to make it
// persuasive.
func Compare(baseline, current Report) []Delta {
	was := map[string]CaseResult{}
	for _, r := range baseline.Results {
		was[r.Name] = r
	}

	var out []Delta
	for _, now := range current.Results {
		prev, ok := was[now.Name]
		if !ok {
			continue // new case; nothing to compare against
		}
		wLo, wHi := prev.Interval()
		nLo, nHi := now.Interval()

		d := Delta{Name: now.Name, Was: prev, Now: now}
		d.Meaningful = nLo > wHi || nHi < wLo
		d.Improvement = now.Rate() > prev.Rate()
		out = append(out, d)
	}
	return out
}

// SaveReport writes a report for later use as a baseline.
func SaveReport(path string, rep Report) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// LoadReport reads a saved baseline.
func LoadReport(path string) (Report, error) {
	var rep Report
	data, err := os.ReadFile(path)
	if err != nil {
		return rep, err
	}
	err = json.Unmarshal(data, &rep)
	return rep, err
}
