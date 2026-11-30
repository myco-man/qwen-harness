// Package verb loads task templates from disk.
//
// A verb is a file, not code: adding one is adding markdown, and nothing
// recompiles. Each carries its own sampler preset, output schema and reasoning
// setting, because the right temperature for extraction is wrong for drafting
// and vice versa.
//
// The governing rule: if a verb's instructions need more than one paragraph,
// it is two verbs. Decomposition is the harness's job, not the model's.
package verb

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Verb is a parsed template. The file format is a JSON frontmatter block
// between --- fences, then the prompt body:
//
//	---
//	{ "temperature": 0, "schema": { ... } }
//	---
//
//	Instructions, with {{input}} where the caller's text goes.
type Verb struct {
	Name string `json:"-"`
	Path string `json:"-"`
	Body string `json:"-"`

	Description string `json:"description,omitempty"`
	System      string `json:"system,omitempty"`

	// Sampler preset. Temperature is a pointer so that 0 — the correct value
	// for extraction — is distinguishable from "unset".
	Temperature *float64 `json:"temperature,omitempty"`
	TopP        *float64 `json:"top_p,omitempty"`
	TopK        *int     `json:"top_k,omitempty"`
	MinP        *float64 `json:"min_p,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`

	// Think toggles reasoning for models that support it.
	Think *bool `json:"think,omitempty"`

	// Schema constrains output. When set, the harness asks the backend to
	// enforce it, validates the result itself, and retries with the
	// validation error on failure.
	Schema json.RawMessage `json:"schema,omitempty"`

	// Assert declares checkable properties of free-text output, validated
	// locally and retried with the named fault — the same loop a schema gets.
	// It is the harness-side fix for constraint collapse: the model drops the
	// third simultaneous instruction, so the instruction becomes a check
	// instead of a request.
	//
	// It is json.RawMessage rather than an eval.Assertions to keep this
	// package from importing internal/eval, which would invert the dependency
	// (eval runs verbs).
	Assert json.RawMessage `json:"assert,omitempty"`

	// Retries bounds the validate-and-retry loop. 0 uses DefaultRetries.
	Retries int `json:"retries,omitempty"`
}

const DefaultRetries = 2

// Dir is where verb files live.
func Dir() string {
	if d := os.Getenv("QH_VERB_DIR"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ".qh/verbs"
	}
	return filepath.Join(base, "qh", "verbs")
}

// Load reads a verb by name. Verbs are read fresh on every invocation, so
// editing one takes effect on the next run with nothing to reload.
func Load(name string) (*Verb, error) {
	path := filepath.Join(Dir(), name+".md")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no verb %q in %s", name, Dir())
		}
		return nil, err
	}
	return parse(name, path, string(data))
}

func parse(name, path, text string) (*Verb, error) {
	v := &Verb{Name: name, Path: path}

	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")

	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		end := -1
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end == -1 {
			return nil, fmt.Errorf("%s: frontmatter opened with --- but never closed", path)
		}
		front := strings.Join(lines[1:end], "\n")
		if strings.TrimSpace(front) != "" {
			if err := json.Unmarshal([]byte(front), v); err != nil {
				return nil, fmt.Errorf("%s: frontmatter is not valid JSON: %w", path, err)
			}
		}
		lines = lines[end+1:]
	}

	v.Body = strings.TrimSpace(strings.Join(lines, "\n"))
	if v.Body == "" {
		return nil, fmt.Errorf("%s: verb has no prompt body", path)
	}
	if v.Schema != nil {
		if _, err := ParseSchema(v.Schema); err != nil {
			return nil, fmt.Errorf("%s: schema: %w", path, err)
		}
	}
	return v, nil
}

// Render substitutes the caller's text into the template. When the body has no
// {{input}} placeholder the input is appended, so a verb that is pure
// instruction still works.
func (v *Verb) Render(input string) string {
	if strings.Contains(v.Body, "{{input}}") {
		return strings.ReplaceAll(v.Body, "{{input}}", input)
	}
	if input == "" {
		return v.Body
	}
	return v.Body + "\n\n" + input
}

// Info is the summary `qh verbs` prints.
type Info struct {
	Name        string
	Description string
	Constrained bool
}

// List enumerates verbs. A broken verb is listed with its error rather than
// hidden, since a silently missing verb is hard to debug.
func List() ([]Info, []error, error) {
	entries, err := os.ReadDir(Dir())
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	var out []Info
	var problems []error
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".md" {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".md")
		v, err := Load(name)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		out = append(out, Info{
			Name:        name,
			Description: v.Description,
			Constrained: v.Schema != nil,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, problems, nil
}

// Exists reports whether a verb file is present, used to decide whether an
// unknown command is a verb or a typo.
func Exists(name string) bool {
	if name == "" || strings.ContainsAny(name, `/\.`) {
		return false
	}
	_, err := os.Stat(filepath.Join(Dir(), name+".md"))
	return err == nil
}
