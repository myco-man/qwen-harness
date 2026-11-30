package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myco-man/qwen-harness/internal/eval"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// The prose-assertion loop is tested with a stub because the failure it was
// built for — the model dropping the third simultaneous constraint — is a
// MULTI-TURN phenomenon, and verbs are one-shot. Measured: the identical
// collapse scenario passes 3/3 as a verb with no retries. So the mechanism
// has to be proven here rather than demonstrated in practice; see the note in
// ROADMAP.md about it being built but unexercised.
func TestAssertionsDetectAndNameTheFault(t *testing.T) {
	var a eval.Assertions
	if err := json.Unmarshal([]byte(`{"sentences":4,"max_words":140}`), &a); err != nil {
		t.Fatal(err)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}

	// Twelve fragments, which is what the measured collapse produced.
	bad := "One. Two. Three. Four. Five. Six. Seven. Eight. Nine. Ten. Soon. Gone."
	problems := a.Check(bad)
	if len(problems) == 0 {
		t.Fatal("fragment spray passed a four-sentence assertion")
	}
	joined := strings.Join(problems, " ")
	if !strings.Contains(joined, "12 sentences") || !strings.Contains(joined, "exactly 4") {
		t.Errorf("fault is not named usefully for a retry: %v", problems)
	}

	good := "One thing happened. Then another. A third followed. It ended."
	if p := a.Check(good); len(p) != 0 {
		t.Errorf("correct output rejected: %v", p)
	}
}

// The retry prompt must carry the named faults, which is the whole mechanism:
// a small model repairs a named defect far more reliably than it re-derives
// an answer.
func TestAssertRetryPromptCarriesTheFaults(t *testing.T) {
	got := assertRetryPrompt([]string{"12 sentences, want exactly 4", "180 words, max 140"})
	for _, want := range []string{"12 sentences", "180 words", "corrected text"} {
		if !strings.Contains(got, want) {
			t.Errorf("retry prompt omits %q:\n%s", want, got)
		}
	}
}

// A malformed or vacuous assert block must fail at load, not pass silently.
func TestAssertBlockIsValidated(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":         `{}`,
		"unknown key":   `{"max_wordz": 5}`,
		"bad regex":     `{"regex": ["[unclosed"]}`,
		"contradictory": `{"min_words": 50, "max_words": 10}`,
	} {
		t.Run(name, func(t *testing.T) {
			var a eval.Assertions
			dec := json.NewDecoder(strings.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&a); err != nil {
				return // rejected at decode, which is fine
			}
			if err := a.Validate(); err == nil {
				t.Errorf("accepted a bad assert block: %s", raw)
			}
		})
	}
}

// A verb may declare assert or schema, and the two paths are distinct.
func TestVerbAssertFieldParses(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)
	writeVerbFile(t, dir, "asserted", `---
{"assert": {"sentences": 4}}
---

Write about {{input}}.
`)
	v, err := verb.Load("asserted")
	if err != nil {
		t.Fatal(err)
	}
	if v.Assert == nil {
		t.Fatal("assert block not parsed")
	}
	if v.Schema != nil {
		t.Error("assert should not imply a schema; the two paths are separate")
	}
}

func writeVerbFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
