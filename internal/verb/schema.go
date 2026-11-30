package verb

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
)

// A deliberately small JSON Schema subset: the keywords that actually appear
// in extraction schemas, and nothing else.
//
// This exists so the harness can validate output ITSELF rather than trusting
// the backend's constrained decoding. That matters for two reasons: not every
// backend supports constraint, and even when one does, a model can emit
// schema-valid JSON whose required fields it filled with nonsense. Validating
// locally is also what produces the error text that drives the retry — the
// single most effective trick with a small model is telling it exactly what
// was wrong with its last attempt.
type Schema struct {
	Type        string             `json:"type"`
	Description string             `json:"description,omitempty"`
	Properties  map[string]*Schema `json:"properties,omitempty"`
	Required    []string           `json:"required,omitempty"`
	Items       *Schema            `json:"items,omitempty"`
	Enum        []any              `json:"enum,omitempty"`

	Minimum   *float64 `json:"minimum,omitempty"`
	Maximum   *float64 `json:"maximum,omitempty"`
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	MinItems  *int     `json:"minItems,omitempty"`
	MaxItems  *int     `json:"maxItems,omitempty"`

	AdditionalProperties *bool `json:"additionalProperties,omitempty"`
}

var knownTypes = map[string]bool{
	"object": true, "array": true, "string": true,
	"number": true, "integer": true, "boolean": true, "null": true,
}

// ParseSchema decodes and sanity-checks a schema, so a typo in a verb file is
// caught at load time rather than after a generation has been paid for.
func ParseSchema(raw json.RawMessage) (*Schema, error) {
	var s Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	if err := s.check("root"); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *Schema) check(path string) error {
	if s.Type != "" && !knownTypes[s.Type] {
		return fmt.Errorf("%s: unsupported type %q", path, s.Type)
	}
	if s.Type == "array" && s.Items == nil {
		return fmt.Errorf("%s: array needs an items schema", path)
	}
	for _, name := range s.Required {
		if s.Properties != nil {
			if _, ok := s.Properties[name]; !ok {
				return fmt.Errorf("%s: required property %q is not in properties", path, name)
			}
		}
	}
	for name, prop := range s.Properties {
		if err := prop.check(path + "." + name); err != nil {
			return err
		}
	}
	if s.Items != nil {
		return s.Items.check(path + "[]")
	}
	return nil
}

// Validate checks a decoded JSON value, returning every problem found rather
// than the first: a model fixes three named faults in one retry, but needs
// three round trips to fix them one at a time.
func (s *Schema) Validate(v any) []string {
	var problems []string
	s.validate(v, "", &problems)
	sort.Strings(problems)
	return problems
}

func (s *Schema) validate(v any, path string, out *[]string) {
	at := path
	if at == "" {
		at = "(root)"
	}
	add := func(format string, args ...any) {
		*out = append(*out, at+": "+fmt.Sprintf(format, args...))
	}

	if len(s.Enum) > 0 && !containsValue(s.Enum, v) {
		add("value %s is not one of %s", render(v), renderList(s.Enum))
		return
	}

	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			add("want an object, got %s", kindOf(v))
			return
		}
		for _, name := range s.Required {
			if _, present := m[name]; !present {
				add("missing required property %q", name)
			}
		}
		if s.AdditionalProperties != nil && !*s.AdditionalProperties && s.Properties != nil {
			for name := range m {
				if _, allowed := s.Properties[name]; !allowed {
					add("unexpected property %q", name)
				}
			}
		}
		for name, prop := range s.Properties {
			if child, present := m[name]; present {
				prop.validate(child, join(path, name), out)
			}
		}

	case "array":
		arr, ok := v.([]any)
		if !ok {
			add("want an array, got %s", kindOf(v))
			return
		}
		if s.MinItems != nil && len(arr) < *s.MinItems {
			add("has %d items, needs at least %d", len(arr), *s.MinItems)
		}
		if s.MaxItems != nil && len(arr) > *s.MaxItems {
			add("has %d items, allows at most %d", len(arr), *s.MaxItems)
		}
		if s.Items != nil {
			for i, item := range arr {
				s.Items.validate(item, fmt.Sprintf("%s[%d]", path, i), out)
			}
		}

	case "string":
		str, ok := v.(string)
		if !ok {
			add("want a string, got %s", kindOf(v))
			return
		}
		if s.MinLength != nil && len(str) < *s.MinLength {
			add("is %d characters, needs at least %d", len(str), *s.MinLength)
		}
		if s.MaxLength != nil && len(str) > *s.MaxLength {
			add("is %d characters, allows at most %d", len(str), *s.MaxLength)
		}

	case "number", "integer":
		n, ok := v.(float64)
		if !ok {
			add("want %s, got %s", withArticle(s.Type), kindOf(v))
			return
		}
		if s.Type == "integer" && n != math.Trunc(n) {
			add("want an integer, got the fractional value %v", n)
		}
		if s.Minimum != nil && n < *s.Minimum {
			add("is %v, minimum is %v", n, *s.Minimum)
		}
		if s.Maximum != nil && n > *s.Maximum {
			add("is %v, maximum is %v", n, *s.Maximum)
		}

	case "boolean":
		if _, ok := v.(bool); !ok {
			add("want a boolean, got %s", kindOf(v))
		}

	case "null":
		if v != nil {
			add("want null, got %s", kindOf(v))
		}
	}
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// withArticle prefixes a type name with the right article. These strings are
// fed back to the model in the retry prompt, so "want a integer" is not merely
// untidy — it is a malformed instruction.
func withArticle(typeName string) string {
	switch typeName {
	case "integer", "object", "array":
		return "an " + typeName
	case "null":
		return "null"
	default:
		return "a " + typeName
	}
}

func kindOf(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case float64:
		if t == math.Trunc(t) {
			return "an integer"
		}
		return "a number"
	case string:
		return "a string"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return "an unknown value"
}

func render(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func renderList(vs []any) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		parts = append(parts, render(v))
	}
	return strings.Join(parts, ", ")
}

func containsValue(list []any, v any) bool {
	target := render(v)
	for _, item := range list {
		if render(item) == target {
			return true
		}
	}
	return false
}

// ExtractJSON pulls the first JSON value out of a model response.
//
// Even under constrained decoding a model may wrap output in a fence or add a
// sentence, and a harness that fails on "```json\n{...}\n```" would be
// rejecting a correct answer on a formatting technicality.
func ExtractJSON(s string) (string, error) {
	s = strings.TrimSpace(s)

	// Strip a fenced block, with or without a language tag.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl != -1 {
			rest := s[nl+1:]
			if end := strings.LastIndex(rest, "```"); end != -1 {
				s = strings.TrimSpace(rest[:end])
			}
		}
	}
	if s == "" {
		return "", fmt.Errorf("response was empty")
	}

	// Find the first balanced object or array, ignoring braces inside strings.
	startIdx := strings.IndexAny(s, "{[")
	if startIdx == -1 {
		return "", fmt.Errorf("no JSON object or array in response")
	}
	open := s[startIdx]
	close := byte('}')
	if open == '[' {
		close = ']'
	}

	depth := 0
	inString := false
	escaped := false
	for i := startIdx; i < len(s); i++ {
		c := s[i]
		switch {
		case escaped:
			escaped = false
		case c == '\\' && inString:
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
			// braces inside strings do not nest
		case c == open:
			depth++
		case c == close:
			depth--
			if depth == 0 {
				return s[startIdx : i+1], nil
			}
		}
	}
	return "", fmt.Errorf("JSON value is unterminated (model output was probably cut off by max_tokens)")
}

// ValidateJSON extracts, decodes and validates a response in one step.
func (s *Schema) ValidateJSON(response string) (string, []string) {
	raw, err := ExtractJSON(response)
	if err != nil {
		return "", []string{err.Error()}
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return raw, []string{fmt.Sprintf("not valid JSON: %v", err)}
	}
	return raw, s.Validate(v)
}
