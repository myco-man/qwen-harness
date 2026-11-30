package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"encoding/json"

	"github.com/myco-man/qwen-harness/internal/assemble"
	"github.com/myco-man/qwen-harness/internal/eval"
	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/session"
	"github.com/myco-man/qwen-harness/internal/term"
	"github.com/myco-man/qwen-harness/internal/verb"
)

func cmdVerbs() error {
	list, problems, err := verb.List()
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Fprintf(os.Stderr, "qh: %v\n", p)
	}
	if len(list) == 0 {
		fmt.Printf("no verbs in %s\n", verb.Dir())
		return nil
	}
	for _, info := range list {
		tag := ""
		if info.Constrained {
			tag = " [schema]"
		}
		fmt.Printf("%-14s %s%s\n", info.Name, info.Description, tag)
	}
	return nil
}

// cmdVerb runs a verb. Verbs are one-shot transformations rather than
// conversation: `qh summarize @file` should not append to whatever session
// happens to be active.
func cmdVerb(name string, args []string) error {
	v, err := verb.Load(name)
	if err != nil {
		return err
	}

	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	profileName := fs.String("profile", "default", "profile name")
	timing := fs.Bool("timing", false, "report timing on stderr")
	think := fs.Bool("think", false, "show reasoning tokens")
	raw := fs.Bool("raw", false, "skip schema validation and print whatever arrives")
	notify := fs.Bool("notify", false, "desktop notification when generation finishes (needs kitty; opt-in)")
	emoji := fs.Bool("emoji", false, "allow emoji through (stripped by default)")
	rf := addRefFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	// Verbs are pipe-friendly: `git diff | qh review`. Arguments alongside a
	// pipe narrow the task rather than replacing the input —
	// `git diff | qh review focus on the error handling` must see the diff.
	// Dropping one silently would hand the model an instruction with no
	// material, which it answers from memory rather than refusing.
	parts := promptParts{Typed: strings.TrimSpace(strings.Join(fs.Args(), " "))}
	if !isTerminal(os.Stdin) {
		read := readStdin
		if parts.Typed != "" {
			// Arguments narrow the task; the pipe is optional and must not
			// block. See readPipedInput.
			read = readPipedInput
		}
		piped, err := read()
		if err != nil {
			return err
		}
		parts.Piped = piped
	}
	input := parts.Text()

	p, err := profile.Load(*profileName)
	if err != nil {
		return err
	}
	applyVerbPreset(&p, v)
	if v.Think != nil {
		*think = *v.Think
	}

	prompt := v.Render(input)

	refStart := time.Now()
	resolved, journal, _ := resolveRefs(v.Render(parts.RefSource()), globalJournalPath(), rf)
	refDur := time.Since(refStart)
	if journal != nil {
		defer saveJournal(journal)
	}

	prov := provider.NewOpenAI(p.BaseURL, p.Model, p.APIKey)
	counter, saveCounts := newCounter(p, prov)
	defer saveCounts()

	built, err := assemble.Build(assemble.Input{
		SystemPrompt: firstNonEmpty(v.System, p.System),
		Turns:        []session.Turn{{Role: provider.RoleUser, Text: prompt}},
		Refs:         resolved,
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
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	allowEmoji := p.AllowEmoji || *emoji

	// A verb with prose assertions goes through the retry loop, which means
	// giving up live echo: streamOnce cannot un-print a rejected attempt, so
	// an answer that might be retried must be buffered. That is a real
	// interactivity cost, which is why it applies only to verbs that opt in by
	// declaring `assert` rather than to every free-text verb.
	if v.Schema == nil && v.Assert != nil && !*raw {
		return runAsserted(ctx, prov, v, built, resolved, refStart, refDur,
			*timing, *think, allowEmoji, *notify, name)
	}

	if v.Schema == nil || *raw {
		sent := time.Now()
		got, err := streamOnce(ctx, prov, built.Request, true, *think, allowEmoji)
		fireNotification(*notify, got.Wrote, name+" finished")
		if *timing && got.Wrote {
			reportTiming(timings{
				ready: refStart, sent: sent, ttft: got.TTFT, refDur: refDur,
				nrefs: len(resolved), usage: got.Usage, built: built,
			})
		}
		if err != nil && ctx.Err() != nil {
			return context.Canceled
		}
		return err
	}
	got, err := runConstrained(ctx, prov, v, built.Request, *think, allowEmoji)

	// Print whatever arrived even on failure: a near-miss the user can fix by
	// hand beats discarding a paid-for generation.
	if got.Output != "" {
		fmt.Println(got.Output)
	}
	fireNotification(*notify, got.Output != "", name+" finished")
	if err != nil {
		return err
	}
	if *timing {
		reportTiming(timings{
			ready: refStart, sent: got.Sent, ttft: got.TTFT, refDur: refDur,
			nrefs: len(resolved), usage: got.Usage, built: built,
			attempts: got.Attempts, constraint: got.Constraint.String(),
		})
	}
	return nil
}

// constrainedResult is what the validate-retry loop produces. Returning it
// rather than printing keeps the loop testable with a stub provider.
type constrainedResult struct {
	Output     string // validated JSON, or the last attempt when giving up
	Attempts   int
	Constraint provider.Constraint
	Usage      *provider.Usage
	TTFT       time.Duration
	Sent       time.Time
	Problems   []string // non-empty only alongside an error
}

// runConstrained walks the constraint ladder and the validate-retry loop.
//
// Two independent mechanisms, deliberately: the ladder asks the BACKEND to
// enforce the schema, and local validation checks what actually arrived. A
// backend that silently ignores response_format, or enforces it loosely, is
// caught by the second. Correctness never depends on which rung was accepted.
func runConstrained(
	ctx context.Context,
	prov provider.Provider,
	v *verb.Verb,
	base provider.Request,
	think bool,
	allowEmoji bool,
) (constrainedResult, error) {
	res := constrainedResult{Sent: time.Now(), Constraint: provider.ConstraintSchema}

	schema, err := verb.ParseSchema(v.Schema)
	if err != nil {
		return res, err
	}

	retries := v.Retries
	if retries == 0 {
		retries = verb.DefaultRetries
	}

	req := base
	req.Schema = v.Schema
	req.SchemaName = v.Name
	req.Constraint = provider.ConstraintSchema

	// The schema is also stated in the prompt. Under json_schema the backend
	// enforces shape but says nothing about meaning, and on the bottom rung
	// the prompt is the only thing carrying the contract at all.
	req.System = withSchemaNote(req.System, v.Schema)

	for attempt := 0; ; attempt++ {
		got, err := streamOnce(ctx, prov, req, false, think, allowEmoji)
		res.Attempts++
		res.Usage, res.TTFT = got.Usage, got.TTFT
		res.Constraint = req.Constraint

		if err != nil {
			if ctx.Err() != nil {
				return res, context.Canceled
			}
			// Step down the ladder only for a rejection of the constraint
			// itself; a dead backend is not a constraint problem.
			if provider.Unsupported(err) && req.Constraint != provider.ConstraintNone {
				next := provider.ConstraintJSON
				if req.Constraint == provider.ConstraintJSON {
					next = provider.ConstraintNone
				}
				fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
					"qh: backend rejected %s, falling back to %s", req.Constraint, next)))
				req.Constraint = next
				if next == provider.ConstraintNone {
					req.Schema = nil
				}
				res.Attempts-- // a ladder step is not a retry of the model
				attempt--
				continue
			}
			return res, err
		}

		jsonText, problems := schema.ValidateJSON(got.Answer)
		if len(problems) == 0 {
			res.Output = jsonText
			return res, nil
		}

		if attempt >= retries {
			res.Output = strings.TrimSpace(got.Answer)
			res.Problems = problems
			fmt.Fprintf(os.Stderr, "qh: output failed validation after %d attempt%s:\n",
				res.Attempts, plural(res.Attempts))
			for _, p := range problems {
				fmt.Fprintf(os.Stderr, "  - %s\n", p)
			}
			return res, errors.New("schema validation failed")
		}

		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: attempt %d failed validation (%d problem%s), retrying",
			res.Attempts, len(problems), plural(len(problems)))))

		// Hand back the bad attempt plus the exact faults. Small models are
		// markedly better at repairing a named defect than at re-deriving a
		// correct answer from scratch.
		req.Turns = append(append([]provider.Message{}, base.Turns...),
			provider.Message{Role: provider.RoleAssistant, Content: got.Answer},
			provider.Message{Role: provider.RoleUser, Content: retryPrompt(problems)},
		)
	}
}

func retryPrompt(problems []string) string {
	var b strings.Builder
	b.WriteString("That response did not satisfy the schema. Problems:\n")
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	b.WriteString("\nReturn the corrected JSON only. No prose, no code fence.")
	return b.String()
}

func withSchemaNote(system string, schema []byte) string {
	note := "Respond with JSON only — no prose, no code fence — matching this schema:\n" +
		string(schema)
	if system == "" {
		return note
	}
	return system + "\n\n" + note
}

func applyVerbPreset(p *profile.Profile, v *verb.Verb) {
	if v.Temperature != nil {
		p.Temperature = *v.Temperature
	}
	if v.TopP != nil {
		p.TopP = *v.TopP
	}
	if v.TopK != nil {
		p.TopK = *v.TopK
	}
	if v.MinP != nil {
		p.MinP = v.MinP
	}
	if v.MaxTokens != nil {
		p.MaxTokens = *v.MaxTokens
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// runAsserted is the validate-retry loop for free-text output.
//
// It is the same mechanism the schema path uses, pointed at prose properties
// instead of JSON shape, and it exists because of a measured failure: the
// model silently drops the third simultaneous instruction. Asking for four
// sentences does not reliably produce four; counting them and saying "that
// was twelve, not four" does. The instruction becomes a check rather than a
// request, which is the harness's job and not the model's.
func runAsserted(
	ctx context.Context,
	prov provider.Provider,
	v *verb.Verb,
	built *assemble.Result,
	resolved []ref.Resolved,
	refStart time.Time,
	refDur time.Duration,
	timing, think, allowEmoji, notify bool,
	name string,
) error {
	var a eval.Assertions
	if err := json.Unmarshal(v.Assert, &a); err != nil {
		return fmt.Errorf("%s: assert: %w", v.Path, err)
	}
	if err := a.Validate(); err != nil {
		return fmt.Errorf("%s: assert: %w", v.Path, err)
	}

	retries := v.Retries
	if retries == 0 {
		retries = verb.DefaultRetries
	}

	req := built.Request
	sent := time.Now()
	var last streamResult
	attempts := 0

	for attempt := 0; ; attempt++ {
		got, err := streamOnce(ctx, prov, req, false, think, allowEmoji)
		attempts++
		last = got
		if err != nil {
			if ctx.Err() != nil {
				return context.Canceled
			}
			return err
		}

		problems := a.Check(got.Answer)
		if len(problems) == 0 {
			fmt.Println(strings.TrimSpace(got.Answer))
			fireNotification(notify, true, name+" finished")
			if timing {
				reportTiming(timings{
					ready: refStart, sent: sent, ttft: got.TTFT, refDur: refDur,
					nrefs: len(resolved), usage: got.Usage, built: built,
					attempts: attempts, constraint: "assert",
				})
			}
			return nil
		}

		if attempt >= retries {
			// Print it anyway: a near-miss is usually still worth reading, and
			// discarding a paid-for generation is worse than showing one that
			// missed a count.
			fmt.Println(strings.TrimSpace(last.Answer))
			fmt.Fprintf(os.Stderr, "qh: output failed its assertions after %d attempt%s:\n",
				attempts, plural(attempts))
			for _, p := range problems {
				fmt.Fprintf(os.Stderr, "  - %s\n", p)
			}
			fireNotification(notify, true, name+" finished")
			return errors.New("assertions failed")
		}

		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"qh: attempt %d missed %d assertion%s, retrying",
			attempts, len(problems), plural(len(problems)))))

		// Hand back the attempt and the named faults, exactly as the schema
		// path does — repairing a named defect is markedly more reliable for a
		// small model than re-deriving the answer.
		req.Turns = append(append([]provider.Message{}, built.Request.Turns...),
			provider.Message{Role: provider.RoleAssistant, Content: got.Answer},
			provider.Message{Role: provider.RoleUser, Content: assertRetryPrompt(problems)},
		)
	}
}

func assertRetryPrompt(problems []string) string {
	var b strings.Builder
	b.WriteString("That response did not meet the requirements. Problems:\n")
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	b.WriteString("\nRewrite it to fix exactly these. Output only the corrected text.")
	return b.String()
}
