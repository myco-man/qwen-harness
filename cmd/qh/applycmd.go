package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/myco-man/qwen-harness/internal/patch"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/term"
)

// cmdApply applies a structured patch a model produced.
//
// It prints a diff and writes nothing unless -w is given. That default is the
// whole point: a 4B's patches have been measured to be logically right and
// mechanically wrong — leaked ref sigils, wrong indentation, defensive checks
// the codebase does not use — so the review step is not optional ceremony, it
// is where the harness earns the right to touch a working tree.
//
// Batches are all-or-nothing. Every patch is planned before any is written, so
// a bad third edit cannot leave the first two applied and the tree in a state
// nobody has seen.
func cmdApply(args []string) error {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	write := fs.Bool("w", false, "actually write the changes (default: show the diff only)")
	ctxLines := fs.Int("context", 3, "diff context lines")
	root := fs.String("root", "", "directory patches are relative to (default: cwd)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	data, err := patchInput(fs.Args())
	if err != nil {
		return err
	}
	patches, err := patch.Parse(data)
	if err != nil {
		return err
	}

	base := *root
	if base == "" {
		if base, err = os.Getwd(); err != nil {
			return err
		}
	}

	// Provenance comes from the ref journal, not from the model.
	//
	// The first design asked the verb to echo the file's hash back as
	// base_sha256. Measured result: it produced "a1b2c3d4e5f6" — the *shape*
	// of a hash rather than the hash. Transcribing twelve random hex
	// characters is close to the worst thing to ask a 4B, and it is
	// bookkeeping the harness already did: internal/ref records every file's
	// hash the moment it is shown to a model. So the check reads from there,
	// needs nothing from the model, and cannot be fabricated.
	journal := ref.LoadJournal(globalJournalPath())

	// Plan everything first; a batch that cannot fully apply does not apply.
	type planned struct {
		p   patch.Patch
		res *patch.Result
	}
	plans := make([]planned, 0, len(patches))
	for i, p := range patches {
		if p.BaseSHA256 == "" {
			if sha, ok := journalHash(journal, base, p.File); ok {
				p.BaseSHA256 = sha
			}
		}
		res, err := patch.Plan(base, p)
		if err != nil {
			return fmt.Errorf("patch %d (%s): %w", i+1, p.File, err)
		}
		plans = append(plans, planned{p, res})
	}

	for _, pl := range plans {
		display, err := filepath.Rel(base, pl.res.Path)
		if err != nil {
			display = pl.res.Path
		}
		fmt.Print(patch.Diff(display, pl.res, *ctxLines))
		if pl.p.Rationale != "" {
			fmt.Println(term.Dim(os.Stdout, "  why: "+pl.p.Rationale))
		}
		for _, a := range pl.p.Assumptions {
			fmt.Println(term.Dim(os.Stdout, "  assumed: "+a))
		}
		fmt.Println()
	}

	if !*write {
		fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
			"%d patch%s planned, nothing written — re-run with -w to apply",
			len(plans), plural(len(plans)))))
		return nil
	}

	for _, pl := range plans {
		if err := patch.Apply(pl.res); err != nil {
			// A failure here is a filesystem problem after validation passed,
			// so say which files already changed rather than implying none did.
			return fmt.Errorf("writing %s: %w (earlier patches in this batch were already written)",
				pl.res.Path, err)
		}
	}
	fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
		"wrote %d file%s", len(plans), plural(len(plans)))))
	return nil
}

// patchInput reads the patch from a file argument or from stdin, so both
// `qh implement … | qh apply` and `qh apply patch.json` work.
func patchInput(args []string) ([]byte, error) {
	if len(args) > 0 {
		return os.ReadFile(args[0])
	}
	if isTerminal(os.Stdin) {
		return nil, errors.New("usage: qh apply [-w] <patch.json>, or pipe a patch into it")
	}
	text, err := readStdin()
	if err != nil {
		return nil, err
	}
	return []byte(text), nil
}

// journalHash returns the hash recorded when the file was last shown to a
// model, which is what a patch must be measured against.
//
// It is the hash at READ time, not now: that is precisely the point. If the
// file has changed since the model saw it, Plan's comparison fails and the
// patch is refused, because an edit computed against content that no longer
// exists cannot be known to land correctly.
func journalHash(j *ref.Journal, root, file string) (string, bool) {
	abs, err := patch.Resolve(root, file)
	if err != nil {
		return "", false
	}
	return j.Recorded(abs)
}
