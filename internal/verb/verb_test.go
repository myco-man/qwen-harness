package verb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeVerb(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadWithFrontmatter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)
	writeVerb(t, dir, "extract", `---
{
  "description": "pull out fields",
  "temperature": 0,
  "max_tokens": 300,
  "think": false,
  "schema": {"type": "object", "required": ["a"], "properties": {"a": {"type": "string"}}}
}
---

Extract fields from {{input}}.
`)

	v, err := Load("extract")
	if err != nil {
		t.Fatal(err)
	}
	if v.Description != "pull out fields" {
		t.Errorf("Description = %q", v.Description)
	}
	// Temperature is a pointer precisely so 0 is distinguishable from unset,
	// and 0 is the right value for extraction.
	if v.Temperature == nil || *v.Temperature != 0 {
		t.Errorf("Temperature = %v, want a set 0", v.Temperature)
	}
	if v.MaxTokens == nil || *v.MaxTokens != 300 {
		t.Errorf("MaxTokens = %v", v.MaxTokens)
	}
	if v.Think == nil || *v.Think {
		t.Errorf("Think = %v, want a set false", v.Think)
	}
	if v.Schema == nil {
		t.Error("Schema not parsed")
	}
	if !strings.Contains(v.Body, "{{input}}") {
		t.Errorf("Body = %q", v.Body)
	}
}

func TestLoadWithoutFrontmatter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)
	writeVerb(t, dir, "plain", "Just do the thing.\n")

	v, err := Load("plain")
	if err != nil {
		t.Fatal(err)
	}
	if v.Body != "Just do the thing." {
		t.Errorf("Body = %q", v.Body)
	}
	if v.Temperature != nil {
		t.Error("Temperature set without frontmatter")
	}
}

func TestLoadErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)

	writeVerb(t, dir, "badjson", "---\n{not json}\n---\n\nbody\n")
	writeVerb(t, dir, "unclosed", "---\n{\"temperature\":0}\n\nbody\n")
	writeVerb(t, dir, "nobody", "---\n{\"temperature\":0}\n---\n\n")
	writeVerb(t, dir, "badschema", "---\n{\"schema\":{\"type\":\"nope\"}}\n---\n\nbody\n")

	for _, name := range []string{"badjson", "unclosed", "nobody", "badschema"} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(name); err == nil {
				t.Error("want error, got nil")
			}
		})
	}

	t.Run("missing", func(t *testing.T) {
		_, err := Load("nope")
		if err == nil {
			t.Fatal("want error")
		}
		// The message must name the directory, or a missing verb is a
		// guessing game.
		if !strings.Contains(err.Error(), dir) {
			t.Errorf("error %q does not name the verb directory", err)
		}
	})
}

func TestRender(t *testing.T) {
	withPlaceholder := &Verb{Body: "Summarise: {{input}} — briefly."}
	if got := withPlaceholder.Render("TEXT"); got != "Summarise: TEXT — briefly." {
		t.Errorf("Render = %q", got)
	}

	// A verb that is pure instruction still has to work, so input is appended.
	without := &Verb{Body: "Summarise the following."}
	got := without.Render("TEXT")
	if !strings.HasPrefix(got, "Summarise the following.") || !strings.HasSuffix(got, "TEXT") {
		t.Errorf("Render = %q", got)
	}

	if got := without.Render(""); got != "Summarise the following." {
		t.Errorf("Render with empty input = %q", got)
	}
}

func TestListSortsAndReportsProblems(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)
	writeVerb(t, dir, "zeta", "body")
	writeVerb(t, dir, "alpha", "---\n{\"schema\":{\"type\":\"object\"}}\n---\n\nbody")
	writeVerb(t, dir, "broken", "---\n{nope}\n---\n\nbody")
	// A non-markdown file must be ignored rather than treated as a verb.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, problems, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d verbs, want 2: %+v", len(list), list)
	}
	if list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Errorf("not sorted: %+v", list)
	}
	if !list[0].Constrained {
		t.Error("alpha has a schema but is not marked constrained")
	}
	if list[1].Constrained {
		t.Error("zeta has no schema but is marked constrained")
	}
	// A broken verb is surfaced, not hidden: silently missing is hard to debug.
	if len(problems) != 1 {
		t.Errorf("got %d problems, want 1: %v", len(problems), problems)
	}
}

func TestListMissingDirIsNotAnError(t *testing.T) {
	t.Setenv("QH_VERB_DIR", filepath.Join(t.TempDir(), "absent"))
	list, problems, err := List()
	if err != nil {
		t.Fatalf("missing verb dir should not error: %v", err)
	}
	if len(list) != 0 || len(problems) != 0 {
		t.Errorf("got %v / %v, want empty", list, problems)
	}
}

func TestExists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("QH_VERB_DIR", dir)
	writeVerb(t, dir, "real", "body")

	if !Exists("real") {
		t.Error("Exists(real) = false")
	}
	if Exists("imaginary") {
		t.Error("Exists(imaginary) = true")
	}
	// Dispatch calls Exists on arbitrary argv; path separators and dots must
	// never be allowed to escape the verb directory.
	for _, bad := range []string{"", "../../etc/passwd", "a/b", "a.b", `a\b`} {
		if Exists(bad) {
			t.Errorf("Exists(%q) = true; path traversal must be refused", bad)
		}
	}
}
