// Package assemble turns session state into a provider.Request under a hard
// token budget.
//
// Slots, in prompt order:
//
//	system | pinned | resolved refs | recent turns
//
// That order is not cosmetic. Everything to the left is stable across sends,
// so it stays in the backend's prompt-prefix cache; the volatile question sits
// at the tail. Phase 1 measured 729 of 739 tokens served from cache with this
// layout — reordering it forfeits that.
//
// Budgets are enforced with Input.Count, which the caller wires to the
// backend's real tokenizer when one is available (internal/tokcount) and to
// ref.EstimateTokens otherwise. The chars/4 estimate is deliberately
// pessimistic — it exists to warn, not to budget precisely — because an
// overflow gets silently truncated by the backend from the wrong end.
package assemble

import (
	"fmt"
	"strings"

	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/session"
)

// Budget caps each slot in tokens. Zero means unlimited.
type Budget struct {
	Total  int // context window available for the prompt
	System int
	Refs   int
	Turns  int
}

// DefaultBudget splits a context window into slots, reserving room for the
// answer. The reserve matters: a prompt that fills the window leaves the model
// nowhere to reply, and llama.cpp will happily accept it and then emit two
// tokens.
func DefaultBudget(contextTokens, reserveForAnswer int) Budget {
	avail := contextTokens - reserveForAnswer
	if avail < 256 {
		avail = 256
	}
	return Budget{
		Total:  avail,
		System: avail / 4,
		Refs:   avail / 2,
		Turns:  avail, // turns use whatever system and refs leave
	}
}

// Input is one slot per field. They are passed separately rather than as a
// *session.Session so that a one-shot ask, which has no session at all, is not
// forced to fabricate one.
type Input struct {
	// SystemPrompt comes from the profile. SessionSystem overrides it when
	// the transcript carries a `## system` section.
	SystemPrompt  string
	SessionSystem string
	Pinned        string
	Turns         []session.Turn

	// Refs are mandatory: the current turn asked for them explicitly, so
	// exceeding the budget is an error the user must resolve.
	Refs []ref.Resolved
	// CarriedRefs were mentioned in earlier turns of the session. They are
	// re-resolved fresh and kept so follow-up questions still see the file,
	// but they are evictable: oldest goes first when the budget is tight.
	CarriedRefs []ref.Resolved

	Params provider.Params
	Budget Budget

	// Count measures tokens. nil means ref.EstimateTokens, which keeps
	// existing callers and tests working unchanged.
	Count func(string) int
}

type Result struct {
	Request provider.Request

	// Diagnostics worth telling the user about, since silently dropping
	// context is how a harness starts lying.
	DroppedTurns int
	DroppedRefs  int
	SystemTokens int
	RefTokens    int
	TurnTokens   int

	// Estimated is true when budgets were enforced with the chars/4 fallback
	// rather than real token counts.
	Estimated bool
}

// Build assembles the request, evicting oldest turns as needed.
//
// It errors rather than truncates when the non-evictable slots do not fit:
// system and pinned prose are things the user wrote deliberately, and silently
// cutting them produces a model that appears to ignore instructions.
func Build(in Input) (*Result, error) {
	b := in.Budget
	res := &Result{Estimated: in.Count == nil}
	count := in.Count
	if count == nil {
		count = ref.EstimateTokens
	}

	// --- system slot: profile prompt, or the session's override, plus pinned.
	system := in.SystemPrompt
	if in.SessionSystem != "" {
		system = in.SessionSystem
	}
	if in.Pinned != "" {
		if system != "" {
			system += "\n\n"
		}
		system += in.Pinned
	}
	res.SystemTokens = count(system)
	if b.System > 0 && res.SystemTokens > b.System {
		return nil, fmt.Errorf(
			"system prompt and pinned notes are ~%d tokens, over the %d-token slot; shorten the pinned section or raise context_tokens",
			res.SystemTokens, b.System)
	}

	// --- refs slot: mandatory refs must fit; carried ones fill what is left.
	blocks := ref.RenderAll(in.Refs)
	for _, blk := range blocks {
		res.RefTokens += count(blk)
	}
	if b.Refs > 0 && res.RefTokens > b.Refs {
		return nil, fmt.Errorf(
			"refs are ~%d tokens, over the %d-token slot; narrow a line range or raise context_tokens",
			res.RefTokens, b.Refs)
	}

	// Carried refs are prepended oldest-first so the cacheable prefix stays
	// stable as the conversation grows: a new question appends at the tail
	// rather than shifting everything.
	carried := ref.RenderAll(in.CarriedRefs)
	var keptCarried []string
	for _, blk := range carried {
		n := count(blk)
		if b.Refs > 0 && res.RefTokens+n > b.Refs {
			res.DroppedRefs++
			continue
		}
		res.RefTokens += n
		keptCarried = append(keptCarried, blk)
	}
	blocks = append(keptCarried, blocks...)

	// --- turns slot: whatever the stable slots left behind.
	turnBudget := b.Total - res.SystemTokens - res.RefTokens
	if b.Turns > 0 && b.Turns < turnBudget {
		turnBudget = b.Turns
	}
	if turnBudget < 0 {
		turnBudget = 0
	}

	kept, dropped := evict(in.Turns, turnBudget, count)
	res.DroppedTurns = dropped
	for _, t := range kept {
		res.TurnTokens += count(t.Text)
	}

	msgs := make([]provider.Message, 0, len(kept))
	for _, t := range kept {
		msgs = append(msgs, provider.Message{Role: t.Role, Content: t.Text})
	}

	res.Request = provider.Request{
		System: strings.TrimSpace(system),
		Refs:   blocks,
		Turns:  msgs,
		Params: in.Params,
	}
	return res, nil
}

// evict drops the oldest turns until the rest fit, newest-first priority.
// count is threaded through rather than a package global so Build's choice
// of exact-vs-estimate applies consistently to the eviction decision too.
//
// A dangling assistant turn at the front is dropped too: an answer whose
// question has been evicted reads to the model as something it said
// unprompted, which is worse than not having it.
func evict(turns []session.Turn, budget int, count func(string) int) (kept []session.Turn, dropped int) {
	total := 0
	for _, t := range turns {
		total += count(t.Text)
	}

	start := 0
	for start < len(turns) && total > budget {
		total -= count(turns[start].Text)
		start++
		dropped++
	}
	for start < len(turns) && turns[start].Role == provider.RoleAssistant {
		total -= count(turns[start].Text)
		start++
		dropped++
	}
	return turns[start:], dropped
}
