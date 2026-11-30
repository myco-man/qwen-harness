package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/verb"
)

// stubProvider replays scripted responses, so the retry loop and the
// constraint ladder can be tested without hoping a real model misbehaves.
type stubProvider struct {
	replies     []string // one per call; "" means return errs[i] instead
	errs        []error
	calls       int
	constraints []provider.Constraint // what was requested on each call
	lastRequest provider.Request
}

func (s *stubProvider) Name() string { return "stub" }

func (s *stubProvider) Caps(context.Context) (provider.Caps, error) {
	return provider.Caps{}, nil
}

func (s *stubProvider) Stream(_ context.Context, req provider.Request, fn func(provider.Event) error) error {
	i := s.calls
	s.calls++
	s.constraints = append(s.constraints, req.Constraint)
	s.lastRequest = req

	if i < len(s.errs) && s.errs[i] != nil {
		return s.errs[i]
	}
	if i >= len(s.replies) {
		return fmt.Errorf("stub exhausted after %d calls", i)
	}
	return fn(provider.Event{Text: s.replies[i]})
}

func testVerb(t *testing.T, schema string, retries int) *verb.Verb {
	t.Helper()
	return &verb.Verb{
		Name:    "test",
		Body:    "do the thing",
		Schema:  json.RawMessage(schema),
		Retries: retries,
	}
}

const objSchema = `{"type":"object","additionalProperties":false,` +
	`"required":["n"],"properties":{"n":{"type":"integer"}}}`

func TestConstrainedAcceptsValidFirstTry(t *testing.T) {
	prov := &stubProvider{replies: []string{`{"n": 1}`}}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 2),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1", got.Attempts)
	}
	if got.Output != `{"n": 1}` {
		t.Errorf("Output = %q", got.Output)
	}
	if got.Constraint != provider.ConstraintSchema {
		t.Errorf("Constraint = %v, want json_schema", got.Constraint)
	}
}

// The retry must hand back the bad attempt AND the named faults: small models
// repair a named defect far more reliably than they re-derive an answer.
func TestConstrainedRetriesWithTheValidationError(t *testing.T) {
	prov := &stubProvider{replies: []string{
		`{"n": "not a number"}`, // fails: wrong type
		`{"n": 7}`,              // fixed
	}}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 2),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2", got.Attempts)
	}
	if got.Output != `{"n": 7}` {
		t.Errorf("Output = %q, want the corrected JSON", got.Output)
	}

	// Inspect what the retry actually sent.
	msgs := prov.lastRequest.Turns
	if len(msgs) != 3 {
		t.Fatalf("retry sent %d turns, want 3 (original, bad attempt, correction): %+v", len(msgs), msgs)
	}
	if msgs[1].Role != provider.RoleAssistant || !strings.Contains(msgs[1].Content, "not a number") {
		t.Errorf("retry did not include the failed attempt: %+v", msgs[1])
	}
	if !strings.Contains(msgs[2].Content, "want an integer") {
		t.Errorf("retry did not include the validation error: %q", msgs[2].Content)
	}
}

// The history must not compound across retries, or attempt three carries two
// dead attempts and the context grows for nothing.
func TestConstrainedDoesNotCompoundHistory(t *testing.T) {
	prov := &stubProvider{replies: []string{
		`{"n": "bad"}`,
		`{"n": "still bad"}`,
		`{"n": 3}`,
	}}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 3),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3", got.Attempts)
	}
	if n := len(prov.lastRequest.Turns); n != 3 {
		t.Errorf("final attempt sent %d turns, want 3 — history compounded", n)
	}
}

func TestConstrainedGivesUpAfterRetries(t *testing.T) {
	prov := &stubProvider{replies: []string{
		`{"n": "a"}`, `{"n": "b"}`, `{"n": "c"}`, `{"n": "d"}`,
	}}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 2),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err == nil {
		t.Fatal("want an error after exhausting retries")
	}
	// retries:2 means one initial attempt plus two retries.
	if got.Attempts != 3 {
		t.Errorf("Attempts = %d, want 3", got.Attempts)
	}
	if len(got.Problems) == 0 {
		t.Error("Problems empty; the user needs to know what was wrong")
	}
	// The last attempt is still surfaced rather than discarded.
	if got.Output == "" {
		t.Error("Output empty; a near-miss should still reach the user")
	}
}

// A backend that rejects json_schema must be stepped down to json_object, and
// then to no constraint, with local validation carrying correctness.
func TestConstraintLadderStepsDown(t *testing.T) {
	rejection := errors.New(`http://x returned 400 Bad Request: {"error":"response_format json_schema not supported"}`)
	prov := &stubProvider{
		errs:    []error{rejection, rejection, nil},
		replies: []string{"", "", `{"n": 5}`},
	}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 2),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.Constraint{
		provider.ConstraintSchema, provider.ConstraintJSON, provider.ConstraintNone,
	}
	if len(prov.constraints) != len(want) {
		t.Fatalf("made %d calls, want %d: %v", len(prov.constraints), len(want), prov.constraints)
	}
	for i := range want {
		if prov.constraints[i] != want[i] {
			t.Errorf("call %d used %v, want %v", i, prov.constraints[i], want[i])
		}
	}
	// Ladder steps are not model retries, so they must not consume the retry
	// budget.
	if got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1 — ladder steps should not count as retries", got.Attempts)
	}
	if got.Output != `{"n": 5}` {
		t.Errorf("Output = %q", got.Output)
	}
}

// A dead backend is not a constraint problem, and must surface immediately
// rather than being mistaken for an unsupported feature.
func TestConstraintLadderIgnoresNetworkErrors(t *testing.T) {
	netErr := errors.New("dial tcp 127.0.0.1:8080: connect: connection refused")
	prov := &stubProvider{errs: []error{netErr}, replies: []string{""}}

	_, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 2),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err == nil {
		t.Fatal("want the network error to surface")
	}
	if prov.calls != 1 {
		t.Errorf("made %d calls, want 1 — a network error must not walk the ladder", prov.calls)
	}
}

// Fenced output is accepted: rejecting ```json\n{...}\n``` would discard a
// correct answer on a formatting technicality.
func TestConstrainedAcceptsFencedJSON(t *testing.T) {
	prov := &stubProvider{replies: []string{"```json\n{\"n\": 2}\n```"}}

	got, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 1),
		provider.Request{Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1 — a fence should not force a retry", got.Attempts)
	}
	if got.Output != `{"n": 2}` {
		t.Errorf("Output = %q", got.Output)
	}
}

// The schema reaches the prompt as well as the wire field, so the bottom rung
// of the ladder still carries the contract.
func TestConstrainedStatesSchemaInPrompt(t *testing.T) {
	prov := &stubProvider{replies: []string{`{"n": 1}`}}

	_, err := runConstrained(context.Background(), prov, testVerb(t, objSchema, 1),
		provider.Request{System: "be terse", Turns: []provider.Message{{Role: provider.RoleUser, Content: "q"}}}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prov.lastRequest.System, "be terse") {
		t.Error("original system prompt lost")
	}
	if !strings.Contains(prov.lastRequest.System, `"required"`) {
		t.Errorf("schema not stated in the prompt: %q", prov.lastRequest.System)
	}
}

func TestUnsupportedDetection(t *testing.T) {
	yes := []string{
		`x returned 400 Bad Request: {"error":"response_format not supported"}`,
		`x returned 422: unknown field json_schema`,
		`x returned 400: grammar is unsupported`,
	}
	no := []string{
		"dial tcp: connection refused",
		"context canceled",
		`x returned 503 Service Unavailable: model loading`,
		`x returned 400 Bad Request: prompt is too long`,
	}
	for _, s := range yes {
		if !provider.Unsupported(errors.New(s)) {
			t.Errorf("Unsupported(%q) = false, want true", s)
		}
	}
	for _, s := range no {
		if provider.Unsupported(errors.New(s)) {
			t.Errorf("Unsupported(%q) = true, want false", s)
		}
	}
	if provider.Unsupported(nil) {
		t.Error("Unsupported(nil) = true")
	}
}
