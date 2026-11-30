package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/sanitize"
)

type streamResult struct {
	Answer string
	Usage  *provider.Usage
	TTFT   time.Duration
	Wrote  bool
}

// streamOnce runs one request to completion, optionally echoing text to stdout
// as it arrives.
//
// echo is false for schema-constrained verbs: output that may be retried must
// not be printed, because a terminal cannot un-print a rejected attempt. Free
// verbs and plain asks echo live, since waiting on a 30 tok/s model in silence
// is worse than seeing it think.
//
// allowEmoji is the caller's resolved value (profile default OR'd with any
// -emoji flag) — every caller must pass it explicitly. The reasoning
// channel is never filtered: it goes to stderr and is discarded, never
// saved to a transcript.
func streamOnce(ctx context.Context, prov provider.Provider, req provider.Request, echo, think, allowEmoji bool) (streamResult, error) {
	var (
		res         streamResult
		answer      strings.Builder
		inReasoning bool
		filter      sanitize.Filter
		sent        = time.Now()
	)

	clean := func(text string) string {
		if allowEmoji {
			return text
		}
		return filter.Write(text)
	}

	err := prov.Stream(ctx, req, func(ev provider.Event) error {
		if res.TTFT == 0 && (ev.Text != "" || ev.Reasoning != "") {
			res.TTFT = time.Since(sent)
		}
		switch {
		case ev.Reasoning != "":
			// Reasoning goes to stderr so `qh ask ... > out.md` captures only
			// the answer. Discarded entirely unless asked for, and never
			// written to a transcript.
			if think {
				if !inReasoning {
					fmt.Fprint(os.Stderr, "\x1b[2m")
					inReasoning = true
				}
				fmt.Fprint(os.Stderr, ev.Reasoning)
			}
		case ev.Text != "":
			if inReasoning {
				fmt.Fprint(os.Stderr, "\x1b[0m\n")
				inReasoning = false
			}
			text := clean(ev.Text)
			if echo {
				fmt.Fprint(os.Stdout, text)
			}
			answer.WriteString(text)
		}
		if ev.Done && ev.Usage != nil {
			res.Usage = ev.Usage
		}
		return nil
	})

	if !allowEmoji {
		if tail := filter.Flush(); tail != "" {
			if echo {
				fmt.Fprint(os.Stdout, tail)
			}
			answer.WriteString(tail)
		}
	}

	if inReasoning {
		fmt.Fprint(os.Stderr, "\x1b[0m")
	}
	res.Answer = answer.String()
	res.Wrote = answer.Len() > 0

	// Terminate the answer line if one was printed, so a cancelled generation
	// still leaves a usable shell prompt — but a request that failed before
	// the first token must not emit a stray blank line.
	if echo && res.Wrote {
		fmt.Fprintln(os.Stdout)
	}
	return res, err
}
