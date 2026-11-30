package eval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/myco-man/qwen-harness/internal/sanitize"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// Assertions are the checks applied to one generation.
//
// Every assertion here is exactly computable from the output text. Nothing
// asks a model to judge another model's work: a stochastic grader on top of a
// stochastic generator produces a number whose movement cannot be attributed
// to either. That rules out "is this well written?" and keeps only questions
// with arithmetic answers — which is a real limit on what can be evaluated,
// and the right trade for a suite meant to detect regressions.
type Assertions struct {
	Contains    []string `json:"contains,omitempty"`
	NotContains []string `json:"not_contains,omitempty"`
	Regex       []string `json:"regex,omitempty"`
	NotRegex    []string `json:"not_regex,omitempty"`

	MinWords *int `json:"min_words,omitempty"`
	MaxWords *int `json:"max_words,omitempty"`

	MinSentences *int `json:"min_sentences,omitempty"`
	MaxSentences *int `json:"max_sentences,omitempty"`
	Sentences    *int `json:"sentences,omitempty"`

	MaxLines *int `json:"max_lines,omitempty"`

	NoEmoji bool `json:"no_emoji,omitempty"`

	// CaseSensitive makes Contains/NotContains exact. Off by default because
	// a model's capitalisation varies run to run for reasons unrelated to
	// whether it obeyed the instruction.
	CaseSensitive bool `json:"case_sensitive,omitempty"`

	JSONSchema json.RawMessage `json:"json_schema,omitempty"`
}

// Validate checks the assertion set itself, so a typo fails at load time
// rather than passing vacuously forever. A misspelled assertion that never
// fires is worse than no assertion at all: it reports green while checking
// nothing.
func (a *Assertions) Validate() error {
	if a.isEmpty() {
		return fmt.Errorf("no assertions: a case that checks nothing always passes")
	}
	for _, r := range append(append([]string{}, a.Regex...), a.NotRegex...) {
		if _, err := regexp.Compile(r); err != nil {
			return fmt.Errorf("bad regex %q: %w", r, err)
		}
	}
	if a.Sentences != nil && (a.MinSentences != nil || a.MaxSentences != nil) {
		return fmt.Errorf("sentences cannot be combined with min_sentences/max_sentences")
	}
	if a.MinWords != nil && a.MaxWords != nil && *a.MinWords > *a.MaxWords {
		return fmt.Errorf("min_words %d exceeds max_words %d", *a.MinWords, *a.MaxWords)
	}
	if a.JSONSchema != nil {
		if _, err := verb.ParseSchema(a.JSONSchema); err != nil {
			return fmt.Errorf("json_schema: %w", err)
		}
	}
	return nil
}

func (a *Assertions) isEmpty() bool {
	return len(a.Contains) == 0 && len(a.NotContains) == 0 &&
		len(a.Regex) == 0 && len(a.NotRegex) == 0 &&
		a.MinWords == nil && a.MaxWords == nil &&
		a.MinSentences == nil && a.MaxSentences == nil && a.Sentences == nil &&
		a.MaxLines == nil && !a.NoEmoji && a.JSONSchema == nil
}

// Check applies every assertion and returns one message per failure. Messages
// name the actual value, because the report is read in order to decide what to
// change, and "too long" does not tell you by how much.
func (a *Assertions) Check(out string) []string {
	var fails []string
	add := func(format string, args ...any) {
		fails = append(fails, fmt.Sprintf(format, args...))
	}

	hay := out
	if !a.CaseSensitive {
		hay = strings.ToLower(out)
	}
	for _, want := range a.Contains {
		needle := want
		if !a.CaseSensitive {
			needle = strings.ToLower(want)
		}
		if !strings.Contains(hay, needle) {
			add("missing required text %q", want)
		}
	}
	for _, banned := range a.NotContains {
		needle := banned
		if !a.CaseSensitive {
			needle = strings.ToLower(banned)
		}
		if strings.Contains(hay, needle) {
			add("contains banned text %q", banned)
		}
	}

	for _, expr := range a.Regex {
		re, err := regexp.Compile(expr)
		if err != nil {
			add("bad regex %q", expr)
			continue
		}
		if !re.MatchString(out) {
			add("does not match /%s/", expr)
		}
	}
	for _, expr := range a.NotRegex {
		re, err := regexp.Compile(expr)
		if err != nil {
			add("bad regex %q", expr)
			continue
		}
		if re.MatchString(out) {
			add("matches forbidden /%s/", expr)
		}
	}

	if words := CountWords(out); a.MinWords != nil && words < *a.MinWords {
		add("%d words, min %d", words, *a.MinWords)
	} else if a.MaxWords != nil && words > *a.MaxWords {
		add("%d words, max %d", words, *a.MaxWords)
	}

	if a.Sentences != nil || a.MinSentences != nil || a.MaxSentences != nil {
		n := CountSentences(out)
		switch {
		case a.Sentences != nil && n != *a.Sentences:
			add("%d sentences, want exactly %d", n, *a.Sentences)
		case a.MinSentences != nil && n < *a.MinSentences:
			add("%d sentences, min %d", n, *a.MinSentences)
		case a.MaxSentences != nil && n > *a.MaxSentences:
			add("%d sentences, max %d", n, *a.MaxSentences)
		}
	}

	if a.MaxLines != nil {
		if n := len(strings.Split(strings.TrimRight(out, "\n"), "\n")); n > *a.MaxLines {
			add("%d lines, max %d", n, *a.MaxLines)
		}
	}

	if a.NoEmoji {
		if stripped := sanitize.StripEmoji(out); stripped != out {
			add("contains emoji")
		}
	}

	if a.JSONSchema != nil {
		schema, err := verb.ParseSchema(a.JSONSchema)
		if err != nil {
			add("json_schema is invalid: %v", err)
		} else if _, problems := schema.ValidateJSON(out); len(problems) > 0 {
			for _, p := range problems {
				add("schema: %s", p)
			}
		}
	}

	return fails
}

// CountWords counts whitespace-separated runs.
func CountWords(s string) int { return len(strings.Fields(s)) }

// CountSentences counts terminal punctuation runs.
//
// Deliberately crude: abbreviations, decimals and ellipses all miscount. It
// exists to catch a model emitting twelve fragments when asked for four, not
// to parse English. A case relying on an exact count near a boundary is
// measuring this function as much as the model.
func CountSentences(s string) int {
	n := 0
	inRun := false
	for _, r := range s {
		switch {
		case r == '.' || r == '!' || r == '?':
			if !inRun {
				n++
				inRun = true
			}
		case unicode.IsSpace(r):
			// Whitespace neither ends nor continues a terminator run, so
			// "word. . ." does not count three times.
		default:
			inRun = false
		}
	}
	// Trailing prose with no terminator is still a sentence's worth of text.
	if trimmed := strings.TrimSpace(s); trimmed != "" {
		last := trimmed[len(trimmed)-1]
		if last != '.' && last != '!' && last != '?' {
			n++
		}
	}
	return n
}
