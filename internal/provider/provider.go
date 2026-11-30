// Package provider defines the backend-agnostic surface the rest of the harness
// talks to. Adapters live alongside this file, one per wire protocol.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type Message struct {
	Role    Role
	Content string
}

// Request keeps the cacheable prefix explicit and ordered: System is stable
// across a session, Turns grow at the tail. Adapters must preserve this order
// so the backend's prompt-prefix cache actually engages. Do not flatten these
// into one slice — phase 2's assembler adds pinned and resolved-ref slots
// between them, and each needs its own token budget.
type Request struct {
	System string
	// Refs holds pre-rendered file blocks, already resolved by internal/ref.
	// They are strings rather than structs so this package stays ignorant of
	// how a ref is read or formatted.
	//
	// Adapters must render them at the HEAD of the first user turn, not as
	// their own message: that keeps them inside the stable prefix (so asking
	// three questions about one file reuses the cache) and avoids emitting two
	// consecutive user messages, which some chat templates reject.
	Refs   []string
	Turns  []Message
	Params Params

	// Schema is a JSON Schema the output must satisfy. Constraint tells the
	// adapter how hard to ask the backend to enforce it.
	Schema     json.RawMessage
	SchemaName string
	Constraint Constraint
}

// Constraint is the rung of the constrained-decoding ladder to attempt.
//
// Backends disagree about this more than about anything else, so the caller
// walks the ladder downwards on rejection:
//
//	ConstraintSchema  → response_format json_schema (llama.cpp, vLLM, OpenAI)
//	ConstraintJSON    → response_format json_object (valid JSON, shape unenforced)
//	ConstraintNone    → nothing; the schema goes in the prompt instead
//
// The harness validates locally at every rung, so correctness never depends on
// which one the backend accepted.
type Constraint int

const (
	ConstraintNone Constraint = iota
	ConstraintSchema
	ConstraintJSON
)

func (c Constraint) String() string {
	switch c {
	case ConstraintSchema:
		return "json_schema"
	case ConstraintJSON:
		return "json_object"
	default:
		return "none"
	}
}

// Unsupported reports whether err looks like the backend rejecting the
// requested constraint, as opposed to a network or model failure. Only then is
// stepping down the ladder the right response.
func Unsupported(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if !strings.Contains(s, "400") && !strings.Contains(s, "422") &&
		!strings.Contains(s, "500") && !strings.Contains(s, "501") {
		return false
	}
	for _, hint := range []string{
		"response_format", "json_schema", "schema", "grammar",
		"not supported", "unsupported", "unknown field", "unrecognized",
	} {
		if strings.Contains(s, hint) {
			return true
		}
	}
	return false
}

type Params struct {
	Temperature float64
	TopP        float64
	// TopK caps the candidate set. Qwen3's own published tuning for the
	// non-thinking variants is temp 0.7 / top_p 0.8 / top_k 20 / min_p 0;
	// leaving these unset let llama-server's looser defaults (top_k 40,
	// top_p 0.95) apply instead.
	TopK int
	// MinP is a pointer because 0 is a meaningful value, not an absence.
	// Qwen3's recommended tuning is min_p 0 precisely so top_p/top_k do the
	// pruning; with a plain float64 that was indistinguishable from "unset"
	// and the 0.05 default silently won. Ignored by backends that lack it.
	MinP      *float64
	MaxTokens int
	Stop      []string
	Seed      *int
}

// Caps is what a backend can actually do. Probed once and cached in the
// profile (phase 5); Stream must not depend on it in phase 0.
type Caps struct {
	Grammar     bool // GBNF
	JSONSchema  bool
	Reasoning   bool // separate reasoning-token channel
	PromptCache bool
	Tokenizer   bool // exact token counting; see the Tokenizer interface
}

// Tokenizer is an optional provider capability: exact token counting with the
// model's own tokenizer. Backends that cannot do this simply do not implement
// it, and callers fall back to estimation.
type Tokenizer interface {
	CountTokens(ctx context.Context, text string) (int, error)
}

// ErrNoTokenizer reports that the backend has no token-counting endpoint, so
// the caller should fall back to estimation permanently rather than retrying.
var ErrNoTokenizer = errors.New("backend has no tokenize endpoint")

// Event is one streamed delta. Exactly one of Text/Reasoning is set unless
// Done is true, in which case Usage may be present.
type Event struct {
	Text      string
	Reasoning string
	Done      bool
	Usage     *Usage
}

type Usage struct {
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int // prompt tokens served from cache, if reported
}

type Provider interface {
	Name() string
	Caps(ctx context.Context) (Caps, error)
	// Stream invokes fn for each event in order. A non-nil error from fn
	// aborts the stream and is returned.
	Stream(ctx context.Context, req Request, fn func(Event) error) error
}
