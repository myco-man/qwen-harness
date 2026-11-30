package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/myco-man/qwen-harness/internal/assemble"
	"github.com/myco-man/qwen-harness/internal/eval"
	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/session"
	"github.com/myco-man/qwen-harness/internal/term"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// evalDir resolves where cases live, preferring the user's own over the
// shipped examples, and reports which it picked so a surprising result is not
// traced back to the wrong directory.
func evalDir(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if base, err := os.UserConfigDir(); err == nil {
		own := filepath.Join(base, "qh", "evals")
		if st, err := os.Stat(own); err == nil && st.IsDir() {
			return own, nil
		}
	}
	if st, err := os.Stat("examples/evals"); err == nil && st.IsDir() {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr,
			"qh: no evals in config dir, using ./examples/evals"))
		return "examples/evals", nil
	}
	return "", errors.New("no eval directory found (use -dir, or create ~/.config/qh/evals)")
}

func cmdEval(args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory of case files")
	runs := fs.Int("runs", 0, "override runs per case")
	only := fs.String("case", "", "run only this case")
	save := fs.String("save", "", "write results here for use as a baseline")
	baseline := fs.String("baseline", "", "compare against a saved report")
	verbose := fs.Bool("v", false, "show failing output text")
	asJSON := fs.Bool("json", false, "emit the report as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	caseDir, err := evalDir(*dir)
	if err != nil {
		return err
	}
	cases, err := eval.LoadDir(caseDir)
	if err != nil {
		return err
	}
	if *only != "" {
		var kept []eval.Case
		for _, c := range cases {
			if c.Name == *only {
				kept = append(kept, c)
			}
		}
		if len(kept) == 0 {
			return fmt.Errorf("no case named %q in %s", *only, caseDir)
		}
		cases = kept
	}
	if len(cases) == 0 {
		return fmt.Errorf("no cases in %s", caseDir)
	}
	if *runs > 0 {
		for i := range cases {
			cases[i].Runs = *runs
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runner := &eval.Runner{Run: runEvalCase}
	if !*asJSON {
		runner.Progress = func(c eval.Case, run, of int) {
			fmt.Fprintf(os.Stderr, "\r%-28s run %d/%d", c.Name, run, of)
		}
	}

	rep, err := runner.Execute(ctx, cases)
	if !*asJSON {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
	if err != nil {
		return err
	}

	if *save != "" {
		if err := eval.SaveReport(*save, rep); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, "saved baseline to "+*save))
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
	} else {
		printReport(rep, *verbose)
		if *baseline != "" {
			base, err := eval.LoadReport(*baseline)
			if err != nil {
				return err
			}
			printComparison(eval.Compare(base, rep))
		}
	}

	// Nonzero exit so this can gate a change.
	if !rep.Passed() {
		return errors.New("eval suite did not pass")
	}
	return nil
}

func printReport(rep eval.Report, verbose bool) {
	fmt.Printf("%-28s %-12s %-14s %8s %7s\n", "case", "pass", "95% CI", "ms", "tokens")
	for _, r := range rep.Results {
		lo, hi := r.Interval()
		n := r.Runs - r.Errors
		pass := fmt.Sprintf("%d/%d", r.Passes, n)
		ci := fmt.Sprintf("%.0f-%.0f%%", lo*100, hi*100)
		if n == 0 {
			pass, ci = "errored", "-"
		}
		fmt.Printf("%-28s %-12s %-14s %8.0f %7.0f\n",
			r.Name, pass, ci, r.MeanLatencyMS, r.MeanCompletionTokens)

		if r.ErrorText != "" {
			fmt.Println(term.Dim(os.Stdout, "    error: "+firstLine(r.ErrorText)))
		}
		for msg, count := range r.Failures {
			fmt.Println(term.Dim(os.Stdout, fmt.Sprintf("    %dx %s", count, msg)))
		}
		if verbose && r.Description != "" {
			fmt.Println(term.Dim(os.Stdout, "    guards: "+r.Description))
		}
	}

	// The interval width is the point, so say what it means rather than
	// letting a 5/5 be read as proof.
	if len(rep.Results) > 0 {
		n := rep.Results[0].Runs
		if n <= 10 {
			fmt.Println(term.Dim(os.Stdout, fmt.Sprintf(
				"\nn=%d per case: wide intervals. Catches large regressions only; "+
					"use -runs 30 before claiming a change is real.", n)))
		}
	}
}

func printComparison(deltas []eval.Delta) {
	fmt.Println("\nvs baseline:")
	for _, d := range deltas {
		wLo, wHi := d.Was.Interval()
		nLo, nHi := d.Now.Interval()
		verdict := "within noise"
		if d.Meaningful {
			verdict = "REGRESSION"
			if d.Improvement {
				verdict = "improvement"
			}
		}
		fmt.Printf("  %-28s %d/%d (%.0f-%.0f%%) -> %d/%d (%.0f-%.0f%%)  %s\n",
			d.Name,
			d.Was.Passes, d.Was.Runs-d.Was.Errors, wLo*100, wHi*100,
			d.Now.Passes, d.Now.Runs-d.Now.Errors, nLo*100, nHi*100,
			verdict)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i != -1 {
		return s[:i]
	}
	return s
}

// runEvalCase performs one generation for a case.
//
// Two deliberate choices. Evals never touch a session: an eval that appended
// to the active transcript would both corrupt it and make the next run's
// prompt differ from this one's. And the emoji filter is OFF, because a case
// asserting no_emoji must see what the model actually produced rather than
// what the filter cleaned up — otherwise the assertion passes by construction
// and tests nothing.
func runEvalCase(ctx context.Context, c eval.Case) (eval.Output, error) {
	profileName := c.Profile
	if profileName == "" {
		profileName = "default"
	}
	p, err := profile.Load(profileName)
	if err != nil {
		return eval.Output{}, err
	}
	if c.Temperature != nil {
		p.Temperature = *c.Temperature
	}

	prompt := c.Prompt
	system := p.System
	var schema *verb.Verb
	if c.Verb != "" {
		v, err := verb.Load(c.Verb)
		if err != nil {
			return eval.Output{}, err
		}
		applyVerbPreset(&p, v)
		system = firstNonEmpty(v.System, p.System)
		prompt = v.Render(c.Prompt)
		schema = v
	}

	prov := provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey)
	counter, saveCounts := newCounter(p, prov)
	defer saveCounts()

	built, err := assemble.Build(assemble.Input{
		SystemPrompt: system,
		Turns:        []session.Turn{{Role: provider.RoleUser, Text: prompt}},
		Count:        counter.Count,
		Budget:       assemble.DefaultBudget(p.ContextTokens, p.MaxTokens),
		Params: provider.Params{
			Temperature: p.Temperature,
			TopP:        p.TopP,
			TopK:        p.TopK,
			MinP:        p.MinP,
			MaxTokens:   p.MaxTokens,
			Seed:        p.Seed,
		},
	})
	if err != nil {
		return eval.Output{}, err
	}

	start := time.Now()

	// A schema'd verb must be evaluated through the SAME path it runs in, not
	// a lookalike. The first version of this set req.Constraint and streamed
	// once — omitting both the schema-in-prompt that runConstrained adds and
	// the validate-retry loop. Measured consequence: cases failed 0/5 with
	// "JSON value is unterminated" while the identical request through
	// `qh <verb>` succeeded, so the suite was reporting a defect in a
	// configuration nobody uses. An eval that does not exercise the real code
	// path measures the harness's imagination.
	if schema != nil && schema.Schema != nil {
		res, err := runConstrained(ctx, prov, schema, built.Request, false, true)
		// A validation failure is a legitimate result to assert on, not an
		// error: the whole point of a case like patch-no-sigil is to watch it
		// fail. Only a transport failure is an error.
		if err != nil && len(res.Problems) == 0 && res.Output == "" {
			return eval.Output{}, err
		}
		out := eval.Output{Text: res.Output, Latency: time.Since(start)}
		if res.Usage != nil {
			out.PromptTokens = res.Usage.PromptTokens
			out.CompletionTokens = res.Usage.CompletionTokens
		}
		return out, nil
	}

	got, err := streamOnce(ctx, prov, built.Request, false, false, true)
	if err != nil {
		return eval.Output{}, err
	}

	out := eval.Output{Text: got.Answer, Latency: time.Since(start)}
	if got.Usage != nil {
		out.PromptTokens = got.Usage.PromptTokens
		out.CompletionTokens = got.Usage.CompletionTokens
	}
	return out, nil
}
