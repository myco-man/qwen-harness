package verb

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustSchema(t *testing.T, src string) *Schema {
	t.Helper()
	s, err := ParseSchema(json.RawMessage(src))
	if err != nil {
		t.Fatalf("ParseSchema: %v", err)
	}
	return s
}

func TestValidateObject(t *testing.T) {
	s := mustSchema(t, `{
		"type": "object",
		"additionalProperties": false,
		"required": ["name", "count"],
		"properties": {
			"name":  {"type": "string", "minLength": 1},
			"count": {"type": "integer", "minimum": 0},
			"tag":   {"type": "string", "enum": ["a", "b"]}
		}
	}`)

	tests := []struct {
		name string
		in   string
		want string // substring of the expected problem; "" means valid
	}{
		{"valid", `{"name":"x","count":2}`, ""},
		{"valid with enum", `{"name":"x","count":2,"tag":"b"}`, ""},
		{"missing required", `{"name":"x"}`, `missing required property "count"`},
		{"wrong type", `{"name":5,"count":2}`, "want a string"},
		{"non-integer", `{"name":"x","count":1.5}`, "want an integer"},
		{"below minimum", `{"name":"x","count":-1}`, "minimum is 0"},
		{"too short", `{"name":"","count":1}`, "needs at least 1"},
		{"bad enum", `{"name":"x","count":1,"tag":"z"}`, "is not one of"},
		{"extra property", `{"name":"x","count":1,"nope":true}`, `unexpected property "nope"`},
		{"not an object", `[1,2]`, "want an object"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v any
			if err := json.Unmarshal([]byte(tt.in), &v); err != nil {
				t.Fatal(err)
			}
			problems := s.Validate(v)
			if tt.want == "" {
				if len(problems) != 0 {
					t.Fatalf("want valid, got %v", problems)
				}
				return
			}
			if len(problems) == 0 {
				t.Fatalf("want a problem containing %q, got none", tt.want)
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %v do not mention %q", problems, tt.want)
			}
		})
	}
}

func TestValidateArray(t *testing.T) {
	s := mustSchema(t, `{
		"type": "array",
		"minItems": 1,
		"maxItems": 2,
		"items": {"type": "object", "required": ["n"], "properties": {"n": {"type": "integer"}}}
	}`)

	tests := []struct {
		name string
		in   string
		want string
	}{
		{"valid", `[{"n":1}]`, ""},
		{"too few", `[]`, "at least 1"},
		{"too many", `[{"n":1},{"n":2},{"n":3}]`, "at most 2"},
		{"bad item", `[{"n":"x"}]`, "want an integer"},
		{"item path is reported", `[{"n":1},{"n":"x"}]`, "[1].n"},
		{"not an array", `{"n":1}`, "want an array"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v any
			if err := json.Unmarshal([]byte(tt.in), &v); err != nil {
				t.Fatal(err)
			}
			problems := s.Validate(v)
			if tt.want == "" {
				if len(problems) != 0 {
					t.Fatalf("want valid, got %v", problems)
				}
				return
			}
			if !strings.Contains(strings.Join(problems, "\n"), tt.want) {
				t.Errorf("problems %v do not mention %q", problems, tt.want)
			}
		})
	}
}

// Every problem is reported, not just the first: a model fixes three named
// faults in one retry but needs three round trips to fix them singly.
func TestValidateReportsAllProblems(t *testing.T) {
	s := mustSchema(t, `{
		"type": "object",
		"required": ["a", "b", "c"],
		"properties": {"a": {"type": "string"}, "b": {"type": "string"}, "c": {"type": "string"}}
	}`)
	var v any
	if err := json.Unmarshal([]byte(`{}`), &v); err != nil {
		t.Fatal(err)
	}
	if problems := s.Validate(v); len(problems) != 3 {
		t.Errorf("got %d problems, want 3: %v", len(problems), problems)
	}
}

// A schema typo must fail at load time, before a generation is paid for.
func TestParseSchemaRejectsBadSchemas(t *testing.T) {
	tests := map[string]string{
		"unknown type":        `{"type": "sttring"}`,
		"array without items": `{"type": "array"}`,
		"required not in properties": `{"type":"object","required":["x"],
		                                "properties":{"y":{"type":"string"}}}`,
	}
	for name, src := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseSchema(json.RawMessage(src)); err == nil {
				t.Error("want error, got nil")
			}
		})
	}
}

func TestExtractJSON(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"bare object", `{"a":1}`, `{"a":1}`},
		{"bare array", `[1,2]`, `[1,2]`},
		{"fenced with lang", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"fenced without lang", "```\n{\"a\":1}\n```", `{"a":1}`},
		{"leading prose", `Here you go: {"a":1}`, `{"a":1}`},
		{"trailing prose", `{"a":1} Hope that helps!`, `{"a":1}`},
		{"nested braces", `{"a":{"b":{"c":1}}}`, `{"a":{"b":{"c":1}}}`},
		// A brace inside a string must not be counted, or the scan ends early.
		{"brace in string", `{"a":"}"}`, `{"a":"}"}`},
		{"escaped quote in string", `{"a":"x\"}"}`, `{"a":"x\"}"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExtractJSON(tt.in)
			if err != nil {
				t.Fatalf("ExtractJSON(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractJSONErrors(t *testing.T) {
	tests := map[string]string{
		"empty":        "",
		"prose only":   "I cannot help with that.",
		"unterminated": `{"a":1`,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := ExtractJSON(in); err == nil {
				t.Errorf("want error for %q", in)
			}
		})
	}
}

// A truncated response should say so, since the cause is almost always
// max_tokens rather than a confused model.
func TestExtractJSONNamesTruncation(t *testing.T) {
	_, err := ExtractJSON(`{"a": [1, 2, 3`)
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "max_tokens") {
		t.Errorf("error %q does not point at the likely cause", err)
	}
}

func TestValidateJSONEndToEnd(t *testing.T) {
	s := mustSchema(t, `{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}`)

	raw, problems := s.ValidateJSON("```json\n{\"n\": 4}\n```")
	if len(problems) != 0 {
		t.Fatalf("want valid, got %v", problems)
	}
	if raw != `{"n": 4}` {
		t.Errorf("raw = %q", raw)
	}

	if _, problems := s.ValidateJSON(`{"n": "four"}`); len(problems) == 0 {
		t.Error("want a problem for a string where an integer belongs")
	}
	if _, problems := s.ValidateJSON(`not json at all`); len(problems) == 0 {
		t.Error("want a problem for non-JSON")
	}
}
