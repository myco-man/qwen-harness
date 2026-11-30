package assemble

import (
	"strings"
	"testing"

	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/ref"
	"github.com/myco-man/qwen-harness/internal/session"
)

// tokens builds a string of roughly n estimated tokens (4 chars each).
func tokens(n int) string { return strings.Repeat("x", n*4) }

// fp exists because Params.MinP is a pointer: a deliberate min_p of 0 has to
// be distinguishable from an unset one.
func fp(f float64) *float64 { return &f }

func userTurn(text string) session.Turn {
	return session.Turn{Role: provider.RoleUser, Text: text}
}

func asstTurn(text string) session.Turn {
	return session.Turn{Role: provider.RoleAssistant, Text: text}
}

func TestBuildPutsPinnedInSystem(t *testing.T) {
	got, err := Build(Input{
		SystemPrompt: "be terse",
		Pinned:       "house conventions apply",
		Turns:        []session.Turn{userTurn("q")},
		Budget:       DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Request.System, "be terse") {
		t.Errorf("system lost the profile prompt: %q", got.Request.System)
	}
	if !strings.Contains(got.Request.System, "house conventions apply") {
		t.Errorf("system lost the pinned section: %q", got.Request.System)
	}
}

// A transcript's ## system section is an override, not an addition: the user
// edited the file to replace what the profile says.
func TestSessionSystemOverridesProfile(t *testing.T) {
	got, err := Build(Input{
		SystemPrompt:  "from profile",
		SessionSystem: "from transcript",
		Turns:         []session.Turn{userTurn("q")},
		Budget:        DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Request.System, "from profile") {
		t.Errorf("profile prompt survived the override: %q", got.Request.System)
	}
	if !strings.Contains(got.Request.System, "from transcript") {
		t.Errorf("transcript system missing: %q", got.Request.System)
	}
}

// Deliberate user content is never silently cut. A model that appears to
// ignore its instructions because they were truncated is the worst failure
// mode available, so this errors instead.
func TestOversizedSystemIsAnError(t *testing.T) {
	_, err := Build(Input{
		SystemPrompt: tokens(5000),
		Turns:        []session.Turn{userTurn("q")},
		Budget:       DefaultBudget(8192, 2048),
	})
	if err == nil {
		t.Fatal("want error for oversized system slot, got nil")
	}
	if !strings.Contains(err.Error(), "pinned") && !strings.Contains(err.Error(), "system") {
		t.Errorf("error does not name the slot: %v", err)
	}
}

func TestOversizedRefsIsAnError(t *testing.T) {
	big := ref.Resolved{
		Ref:     ref.Ref{Path: "big.txt"},
		Display: "big.txt",
		Content: tokens(5000),
		Lines:   1,
	}
	_, err := Build(Input{
		Turns:  []session.Turn{userTurn("q")},
		Refs:   []ref.Resolved{big},
		Budget: DefaultBudget(8192, 2048),
	})
	if err == nil {
		t.Fatal("want error for oversized refs slot, got nil")
	}
	if !strings.Contains(err.Error(), "narrow") {
		t.Errorf("error does not suggest narrowing a range: %v", err)
	}
}

// Turns are the one slot that evicts rather than erroring: history is
// expendable in a way the user's instructions are not.
func TestEvictsOldestTurns(t *testing.T) {
	// The three turns below estimate ~202 tokens, so a 150 budget must evict.
	budget := Budget{Total: 150, Turns: 150}

	got, err := Build(Input{
		Turns: []session.Turn{
			userTurn(tokens(100)),
			asstTurn(tokens(100)),
			userTurn("newest"),
		},
		Budget: budget,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DroppedTurns == 0 {
		t.Fatal("nothing evicted despite exceeding the budget")
	}
	last := got.Request.Turns[len(got.Request.Turns)-1]
	if last.Content != "newest" {
		t.Errorf("newest turn not kept; last = %q", last.Content)
	}
}

// An answer whose question was evicted reads to the model as something it
// said unprompted. Drop it too.
func TestEvictionDropsDanglingAssistant(t *testing.T) {
	got, err := Build(Input{
		Turns: []session.Turn{
			userTurn(tokens(200)),  // evicted
			asstTurn(tokens(10)),   // dangling, must also go
			userTurn("the latest"), // kept
		},
		Budget: Budget{Total: 100, Turns: 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Request.Turns) == 0 {
		t.Fatal("every turn evicted")
	}
	if got.Request.Turns[0].Role == provider.RoleAssistant {
		t.Errorf("leading turn is an assistant answer with no question: %+v", got.Request.Turns)
	}
	if got.DroppedTurns != 2 {
		t.Errorf("DroppedTurns = %d, want 2", got.DroppedTurns)
	}
}

func TestNoEvictionWhenItFits(t *testing.T) {
	got, err := Build(Input{
		Turns: []session.Turn{
			userTurn("one"),
			asstTurn("two"),
			userTurn("three"),
		},
		Budget: DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DroppedTurns != 0 {
		t.Errorf("DroppedTurns = %d, want 0", got.DroppedTurns)
	}
	if len(got.Request.Turns) != 3 {
		t.Errorf("got %d turns, want 3", len(got.Request.Turns))
	}
}

// The refs slot must reach the request as rendered blocks, since the provider
// is what positions them.
func TestRefsBecomeRequestBlocks(t *testing.T) {
	got, err := Build(Input{
		Turns: []session.Turn{userTurn("q")},
		Refs: []ref.Resolved{{
			Ref:     ref.Ref{Path: "a.txt", Start: 1, End: 2},
			Display: "a.txt",
			Content: "one\ntwo",
			Lines:   2,
		}},
		Budget: DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Request.Refs) != 1 {
		t.Fatalf("got %d ref blocks, want 1", len(got.Request.Refs))
	}
	if !strings.Contains(got.Request.Refs[0], "a.txt") {
		t.Errorf("ref block missing the path: %q", got.Request.Refs[0])
	}
	if got.RefTokens == 0 {
		t.Error("RefTokens not accounted")
	}
}

// The system+pinned slot is stable across sends; the refs follow; the
// volatile question is last. This ordering is what kept 729 of 739 tokens in
// the prompt cache, so it gets a test rather than a comment.
func TestSlotOrderPutsVolatileLast(t *testing.T) {
	got, err := Build(Input{
		SystemPrompt: "stable system",
		Pinned:       "stable pinned",
		Turns:        []session.Turn{userTurn("volatile question")},
		Refs: []ref.Resolved{{
			Ref:     ref.Ref{Path: "a.txt"},
			Display: "a.txt",
			Content: "stable file",
			Lines:   1,
		}},
		Budget: DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Request.System == "" {
		t.Fatal("system slot empty")
	}
	if len(got.Request.Turns) != 1 {
		t.Fatalf("got %d turns, want 1", len(got.Request.Turns))
	}
	if got.Request.Turns[0].Content != "volatile question" {
		t.Errorf("last turn = %q, want the volatile question", got.Request.Turns[0].Content)
	}
	// Refs must not be folded into the turn here; the provider does that.
	if strings.Contains(got.Request.Turns[0].Content, "stable file") {
		t.Error("assembler inlined refs into the turn; that is the provider's job")
	}
}

func TestDefaultBudgetReservesRoomForTheAnswer(t *testing.T) {
	b := DefaultBudget(8192, 2048)
	if b.Total != 8192-2048 {
		t.Errorf("Total = %d, want %d", b.Total, 8192-2048)
	}
	if b.System >= b.Total {
		t.Error("system slot may not consume the whole budget")
	}
	if b.Refs >= b.Total {
		t.Error("refs slot may not consume the whole budget")
	}

	// A window too small to be usable must still yield a floor rather than a
	// negative budget that evicts everything.
	tiny := DefaultBudget(100, 2048)
	if tiny.Total < 256 {
		t.Errorf("Total = %d, want a floor of at least 256", tiny.Total)
	}
}

func TestBuildWithNoTurns(t *testing.T) {
	got, err := Build(Input{
		SystemPrompt: "sys",
		Budget:       DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Request.Turns) != 0 {
		t.Errorf("got %d turns, want 0", len(got.Request.Turns))
	}
}

func TestParamsPassThrough(t *testing.T) {
	got, err := Build(Input{
		Turns:  []session.Turn{userTurn("q")},
		Params: provider.Params{Temperature: 0.2, MaxTokens: 512, MinP: fp(0.05)},
		Budget: DefaultBudget(8192, 512),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Request.Params.Temperature != 0.2 || got.Request.Params.MaxTokens != 512 {
		t.Errorf("params not passed through: %+v", got.Request.Params)
	}
}

// Carried refs keep a follow-up question anchored to the file it refers to.
// Without them "which of those is a constant?" sees only names.
func TestCarriedRefsAreIncluded(t *testing.T) {
	got, err := Build(Input{
		Turns: []session.Turn{userTurn("follow-up")},
		CarriedRefs: []ref.Resolved{{
			Ref: ref.Ref{Path: "old.txt"}, Display: "old.txt",
			Content: "earlier file", Lines: 1,
		}},
		Budget: DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Request.Refs) != 1 {
		t.Fatalf("got %d ref blocks, want 1", len(got.Request.Refs))
	}
	if !strings.Contains(got.Request.Refs[0], "old.txt") {
		t.Errorf("carried ref missing: %q", got.Request.Refs[0])
	}
}

// Carried refs are evictable; mandatory ones are not. A tight budget must
// drop the carried block and keep the one the current turn asked for.
func TestCarriedRefsEvictBeforeMandatory(t *testing.T) {
	mandatory := ref.Resolved{
		Ref: ref.Ref{Path: "now.txt"}, Display: "now.txt",
		Content: "current", Lines: 1,
	}
	big := ref.Resolved{
		Ref: ref.Ref{Path: "old.txt"}, Display: "old.txt",
		Content: tokens(400), Lines: 1,
	}

	got, err := Build(Input{
		Turns:       []session.Turn{userTurn("q")},
		Refs:        []ref.Resolved{mandatory},
		CarriedRefs: []ref.Resolved{big},
		Budget:      Budget{Total: 400, Refs: 200, Turns: 400},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DroppedRefs != 1 {
		t.Errorf("DroppedRefs = %d, want 1", got.DroppedRefs)
	}
	if len(got.Request.Refs) != 1 {
		t.Fatalf("got %d ref blocks, want 1", len(got.Request.Refs))
	}
	if !strings.Contains(got.Request.Refs[0], "now.txt") {
		t.Errorf("the mandatory ref was evicted instead of the carried one: %q", got.Request.Refs[0])
	}
}

// stubCount reports a fixed per-call token count for any non-empty text,
// regardless of length — deliberately nothing like chars/4. (Empty text
// still counts as 0, matching ref.EstimateTokens, so an absent system/pinned
// slot doesn't spuriously eat into the budget.) If eviction, budgeting or
// Estimated silently fall back to ref.EstimateTokens instead of using this,
// these numbers will not line up and the test fails.
func stubCount(perCall int) func(string) int {
	return func(s string) int {
		if s == "" {
			return 0
		}
		return perCall
	}
}

// This is the test that proves the chars/4 bug is actually fixed: a stub
// counter that disagrees sharply with the chars/4 estimate must be what
// decides eviction, not the estimate formula.
func TestEvictionFollowsCounterNotEstimate(t *testing.T) {
	// Each turn is short text (chars/4 estimate ~= 1 token each, nowhere
	// near a 150 budget), but the stub reports 100 tokens per turn. Only the
	// stub's view can make eviction fire here.
	turns := []session.Turn{
		userTurn("a"),
		asstTurn("b"),
		userTurn("c"),
	}

	estimateOnly, err := Build(Input{
		Turns:  turns,
		Budget: Budget{Total: 150, Turns: 150},
	})
	if err != nil {
		t.Fatal(err)
	}
	if estimateOnly.DroppedTurns != 0 {
		t.Fatalf("estimate-only build dropped %d turns, want 0 (sanity check on the estimate)", estimateOnly.DroppedTurns)
	}
	if !estimateOnly.Estimated {
		t.Error("Estimated = false with no Count supplied, want true")
	}

	got, err := Build(Input{
		Turns:  turns,
		Budget: Budget{Total: 150, Turns: 150},
		Count:  stubCount(100),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Estimated {
		t.Error("Estimated = true with a Count supplied, want false")
	}
	if got.DroppedTurns == 0 {
		t.Fatal("stub-counted build dropped nothing; eviction is not consulting Count")
	}
	last := got.Request.Turns[len(got.Request.Turns)-1]
	if last.Content != "c" {
		t.Errorf("newest turn not kept; last = %q", last.Content)
	}
	// TurnTokens must reflect the stub's accounting (multiples of 100), not
	// chars/4, or callers reporting budget usage would show the wrong thing.
	if got.TurnTokens%100 != 0 {
		t.Errorf("TurnTokens = %d, want a multiple of 100 (the stub's per-turn count)", got.TurnTokens)
	}
}

// The system and refs slots must also route through Count, not just turns:
// an oversized-system error should fire on the counter's numbers.
func TestSystemBudgetFollowsCounterNotEstimate(t *testing.T) {
	// "tiny" is a handful of chars/4 tokens by the estimate, comfortably
	// under any budget. The stub reports 1000 tokens for it instead.
	_, err := Build(Input{
		SystemPrompt: "tiny",
		Turns:        []session.Turn{userTurn("q")},
		Budget:       Budget{Total: 2000, System: 500, Turns: 2000},
		Count:        stubCount(1000),
	})
	if err == nil {
		t.Fatal("want error: the stub counter reports the system slot as over budget, estimate would not")
	}
}

// Carried blocks come first so the cacheable prefix stays stable: a new
// question appends at the tail instead of shifting everything.
func TestCarriedRefsComeFirst(t *testing.T) {
	got, err := Build(Input{
		Turns: []session.Turn{userTurn("q")},
		Refs: []ref.Resolved{{
			Ref: ref.Ref{Path: "now.txt"}, Display: "now.txt", Content: "c", Lines: 1,
		}},
		CarriedRefs: []ref.Resolved{{
			Ref: ref.Ref{Path: "old.txt"}, Display: "old.txt", Content: "o", Lines: 1,
		}},
		Budget: DefaultBudget(8192, 2048),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Request.Refs) != 2 {
		t.Fatalf("got %d ref blocks, want 2", len(got.Request.Refs))
	}
	if !strings.Contains(got.Request.Refs[0], "old.txt") {
		t.Errorf("carried ref is not first: %q", got.Request.Refs[0])
	}
}
