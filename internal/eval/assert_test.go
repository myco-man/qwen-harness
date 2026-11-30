package eval

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAssertionChecks(t *testing.T) {
	tests := []struct {
		name string
		a    Assertions
		out  string
		want string // substring of the expected failure; "" means it should pass
	}{
		{"contains ok", Assertions{Contains: []string{"Reynolds"}}, "the Reynolds number", ""},
		{"contains is case-insensitive by default",
			Assertions{Contains: []string{"REYNOLDS"}}, "the reynolds number", ""},
		{"contains case-sensitive fails",
			Assertions{Contains: []string{"REYNOLDS"}, CaseSensitive: true},
			"the reynolds number", "missing required text"},
		{"not_contains catches padding",
			Assertions{NotContains: []string{"Great question"}},
			"Great question! The answer is...", "banned text"},
		{"not_contains ok", Assertions{NotContains: []string{"Great question"}}, "The answer is 4.", ""},

		{"max_words names the actual count",
			Assertions{MaxWords: intp(3)}, "one two three four five", "5 words, max 3"},
		{"max_words ok", Assertions{MaxWords: intp(5)}, "one two three", ""},
		{"min_words", Assertions{MinWords: intp(5)}, "too short", "2 words, min 5"},

		{"exact sentences", Assertions{Sentences: intp(4)},
			"One. Two. Three.", "3 sentences, want exactly 4"},
		{"exact sentences ok", Assertions{Sentences: intp(3)}, "One. Two. Three.", ""},
		{"max_sentences catches fragment spray", Assertions{MaxSentences: intp(4)},
			"A. B. C. D. E. F.", "6 sentences, max 4"},
		{"min_sentences", Assertions{MinSentences: intp(2)}, "Only one.", "1 sentences, min 2"},

		{"max_lines", Assertions{MaxLines: intp(2)}, "a\nb\nc", "3 lines, max 2"},
		{"max_lines ignores a trailing newline", Assertions{MaxLines: intp(2)}, "a\nb\n", ""},

		{"regex", Assertions{Regex: []string{`[0-9]+`}}, "no digits here", "does not match"},
		{"regex ok", Assertions{Regex: []string{`[0-9]+`}}, "the answer is 9", ""},
		{"not_regex", Assertions{NotRegex: []string{`[0-9]+`}}, "contains 42", "matches forbidden"},

		{"no_emoji catches one", Assertions{NoEmoji: true}, "done \U0001F680", "contains emoji"},
		{"no_emoji ok with maths", Assertions{NoEmoji: true}, "∇·u → 0", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fails := tt.a.Check(tt.out)
			if tt.want == "" {
				if len(fails) != 0 {
					t.Fatalf("want pass, got %v", fails)
				}
				return
			}
			if len(fails) == 0 {
				t.Fatalf("want a failure containing %q, got none", tt.want)
			}
			if !strings.Contains(strings.Join(fails, "\n"), tt.want) {
				t.Errorf("failures %v do not mention %q", fails, tt.want)
			}
		})
	}
}

func TestAssertionJSONSchema(t *testing.T) {
	a := Assertions{JSONSchema: json.RawMessage(
		`{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}`)}

	if fails := a.Check(`{"n": 4}`); len(fails) != 0 {
		t.Errorf("valid JSON failed: %v", fails)
	}
	// Fenced output must still be accepted; the verb layer tolerates it, so
	// the eval must not disagree with the thing it is measuring.
	if fails := a.Check("```json\n{\"n\": 4}\n```"); len(fails) != 0 {
		t.Errorf("fenced JSON failed: %v", fails)
	}
	if fails := a.Check(`{"n": "four"}`); len(fails) == 0 {
		t.Error("want a failure for a string where an integer belongs")
	}
	if fails := a.Check("not json at all"); len(fails) == 0 {
		t.Error("want a failure for non-JSON")
	}
}

// Every failure must report multiple problems at once, so one run tells you
// everything that is wrong rather than one thing per run.
func TestCheckReportsAllFailures(t *testing.T) {
	a := Assertions{
		MaxWords:    intp(2),
		NotContains: []string{"banned"},
		Regex:       []string{`[0-9]`},
	}
	fails := a.Check("this has banned words and too many of them")
	if len(fails) != 3 {
		t.Errorf("got %d failures, want 3: %v", len(fails), fails)
	}
}

func TestCountSentences(t *testing.T) {
	tests := map[string]int{
		"One. Two. Three.":        3,
		"One! Two? Three.":        3,
		"No terminator":           1,
		"Trailing prose after. X": 2,
		"":                        0,
		"   ":                     0,
		// An ellipsis is one terminator run, not three.
		"Wait... then this.": 2,
		// Known limitation, asserted so the behaviour is recorded rather than
		// discovered: a decimal counts as a sentence break.
		"Pi is 3.14 roughly.": 2,
	}
	for in, want := range tests {
		if got := CountSentences(in); got != want {
			t.Errorf("CountSentences(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestCountWords(t *testing.T) {
	tests := map[string]int{
		"one two three":     3,
		"  spaced   out  ":  2,
		"":                  0,
		"line\nbreaks\ttoo": 3,
	}
	for in, want := range tests {
		if got := CountWords(in); got != want {
			t.Errorf("CountWords(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestValidateRejectsEmptyAssertions(t *testing.T) {
	if err := (&Assertions{}).Validate(); err == nil {
		t.Error("an assertion set that checks nothing must be rejected")
	}
	if err := (&Assertions{MaxWords: intp(5)}).Validate(); err != nil {
		t.Errorf("valid assertions rejected: %v", err)
	}
}
