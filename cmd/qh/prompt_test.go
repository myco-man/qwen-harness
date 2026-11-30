package main

import (
	"strings"
	"testing"
)

// `git diff | qh review` parsed `@@ -10,7 +10,7 @@` as a file ref, and Java
// or Python source parsed `@Override` and `@staticmethod` the same way,
// because refs were resolved against the whole rendered prompt. The visible
// symptom was noisy stderr; the dangerous one is that a captured token
// matching a real filename splices that unrelated file into the prompt.
func TestRefSourceExcludesCapturedMaterial(t *testing.T) {
	captured := []string{
		"@@ -10,7 +10,7 @@ export function f() {",
		"@Override\npublic void run() {}",
		"@staticmethod\ndef f(): pass",
		"@SuppressWarnings(\"unchecked\")",
		"@property",
	}
	for _, c := range captured {
		p := promptParts{Typed: "review this", Piped: c}
		if strings.Contains(p.RefSource(), "@") {
			t.Errorf("RefSource contains an @ from captured material: %q", p.RefSource())
		}
		// But it must still reach the model.
		if !strings.Contains(p.Text(), strings.SplitN(c, "\n", 2)[0]) {
			t.Errorf("captured material missing from the prompt:\n%s", p.Text())
		}
	}
}

// A ref the user actually typed must still work.
func TestRefSourceKeepsTypedRefs(t *testing.T) {
	p := promptParts{Typed: "explain @src/core/health.ts:1-40", Piped: "@Override"}
	if !strings.Contains(p.RefSource(), "@src/core/health.ts:1-40") {
		t.Errorf("typed ref lost: %q", p.RefSource())
	}
	if strings.Contains(p.RefSource(), "@Override") {
		t.Errorf("captured annotation leaked into RefSource: %q", p.RefSource())
	}
}

func TestPromptText(t *testing.T) {
	tests := []struct {
		name  string
		parts promptParts
		want  string
	}{
		{"typed only", promptParts{Typed: "a question"}, "a question"},
		{"piped only", promptParts{Piped: "some data"}, "some data"},
		{"neither", promptParts{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.parts.Text(); got != tt.want {
				t.Errorf("Text() = %q, want %q", got, tt.want)
			}
		})
	}

	both := promptParts{Typed: "the question", Piped: "the data"}
	got := both.Text()
	if strings.Index(got, "the data") > strings.Index(got, "the question") {
		t.Errorf("question precedes material: %q", got)
	}
}

func TestEmpty(t *testing.T) {
	if !(promptParts{}).Empty() {
		t.Error("zero value should be empty")
	}
	if !(promptParts{Typed: "  \n"}).Empty() {
		t.Error("whitespace-only should be empty")
	}
	if (promptParts{Piped: "x"}).Empty() {
		t.Error("piped content is not empty")
	}
}

// A session turn stores the combined prompt, so by the time refs are carried
// from history the captured material is embedded in it. Without stripping,
// piped Java reviewed in turn one gets its annotations ref-parsed forever.
func TestStripCaptured(t *testing.T) {
	combined := promptParts{Typed: "review this", Piped: "@Override\nclass X {}"}.Text()

	stripped := stripCaptured(combined)
	if strings.Contains(stripped, "@Override") {
		t.Errorf("stripCaptured left the captured block: %q", stripped)
	}
	if !strings.Contains(stripped, "review this") {
		t.Errorf("stripCaptured removed the typed text: %q", stripped)
	}
}

func TestStripCapturedLeavesPlainTextAlone(t *testing.T) {
	for _, s := range []string{
		"explain @src/a.ts",
		"",
		"no markers here at all",
		"Input: but not the real marker",
	} {
		if got := stripCaptured(s); got != s {
			t.Errorf("stripCaptured(%q) = %q, want it unchanged", s, got)
		}
	}
}

func TestStripCapturedHandlesMultipleAndUnterminatedBlocks(t *testing.T) {
	two := promptParts{Typed: "q1", Piped: "@A"}.Text() + "\n" +
		promptParts{Typed: "q2", Piped: "@B"}.Text()
	got := stripCaptured(two)
	for _, leak := range []string{"@A", "@B"} {
		if strings.Contains(got, leak) {
			t.Errorf("block not stripped (%s): %q", leak, got)
		}
	}

	// An unterminated block means everything after it is captured; the
	// conservative read is to drop it rather than parse it for refs.
	unterminated := "typed part " + captureHeader + "@Override and no footer"
	if strings.Contains(stripCaptured(unterminated), "@Override") {
		t.Errorf("unterminated block leaked: %q", stripCaptured(unterminated))
	}
}
