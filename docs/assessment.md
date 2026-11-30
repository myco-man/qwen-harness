# Assessment

Written 2026-11-24 after phases 0–3; revised after phase 4 and the stress-test round.
Honest rather than flattering: the point is to know what would break first.

## What the stress tests changed

Four of the seven weaknesses listed below were found by *running* the thing, not by reading
it, and none would have been caught by a unit test. Worth recording as a method note: the
unit tests all passed while the transcript was silently rewriting the user's history.

- A model asked to emit `## User` headings forged turn boundaries — 10 turns parsed as 19 —
  and three turns later reported its own invented line back as the user's first question.
- The chars/4 budget read 3 tokens under a 6144 limit while the real prompt was 604 tokens
  over it, because the error is content-dependent in both directions.
- The default profile had no system prompt, so one-line questions drew 1450-token answers.
- The emoji filter's first implementation was line-buffered, which silently killed streaming
  for single-paragraph answers — the now-common case, because of the brevity fix above.

Each is fixed and recorded in ROADMAP.md under "Out of band".

## Shape

| | |
|---|---|
| Code | 3557 lines, Go, **zero third-party dependencies** |
| Tests | 2413 lines, 155 cases |
| Packages | `provider`, `ref`, `session`, `assemble`, `verb`, `term`, `profile` |
| Startup | ~175 µs — two orders of magnitude under the 50 ms keybinding budget |
| Verified against | llama.cpp + Qwen3-4B-Instruct-2507 Q4_K_M, live |

## What is genuinely solid

**The layering held up.** `rules compute, dice realize` has an analogue here that turned out
to matter: `provider` knows nothing about refs or sessions, `assemble` knows nothing about
HTTP, `ref` knows nothing about prompts. Every slot boundary that looked like fussiness in
phase 0 paid off later — the `System`/`Turns` split became the cache-hit mechanism, and
`Request.Refs` as pre-rendered strings let the provider position them without importing
`ref`.

**Prompt-cache behaviour is measured, not assumed.** 729/739, 740/741, 1063/1108 tokens
served from cache across phases. The slot ordering that produces this has a test, so a
future refactor that reorders it fails loudly rather than quietly costing 3× TTFT.

**The no-storage constraint is enforced by tests that read bytes on disk**, not by
convention. A 4-turn session about a 150-line file is 320 bytes. The ref journal holds
hashes only, asserted with a sentinel string.

**Failure messages are actionable.** Every refusal names the limit, the actual value, and
the fix — oversized refs suggest a line range, oversized system prompts name the slot,
truncated JSON points at `max_tokens`. This is load-bearing for the retry loop, where the
error text is literally the next prompt.

**Two mechanisms rather than one, twice over.** Backend constraint *and* local validation.
Hash journal *and* git blob provenance. In both cases the second mechanism covers the
first's failure mode, and in both cases the first's absence degrades rather than breaks.

## What is weak

**1. Token budgets are a chars/4 guess.** Every `est` number in the timing line is
approximate. At 8192 with a 2048 reserve there is enough slack that it has never mattered,
but push toward the window and llama.cpp will truncate from the front — silently dropping
the system prompt — before the estimate complains. Phase 5 owns this; until then, treat
`context_tokens` as needing real headroom, not a tight fit.

**2. "Model agnostic" is a claim, not a result.** One adapter, exercised against llama.cpp,
an SSE stub, and a rejecting proxy. Ollama, vLLM and LM Studio are *believed* compatible
because they speak the same dialect; none has been run. `Caps()` returns optimistic
constants and probes nothing.

**3. The reasoning channel has never processed real reasoning tokens.** Qwen3-4B-Instruct
is a non-thinking variant and llama.cpp additionally needs `--jinja --reasoning-format` to
split `<think>` tags. The code path is written and unit-tested against synthetic SSE; treat
it as unverified.

**4. There are no evals, so every quality judgement here is anecdotal.** *(Phase 6 in
progress.)* Right now a prompt change that makes verbs 20% worse would not be noticed. This
is the biggest gap between "it works when I try it" and "it works", and the stress tests
sharpened it: the brevity prompt was adopted on one word-count comparison, which at
temperature 0.7 on a 4B could easily be noise. Anything the eval harness reports must come
with an uncertainty interval, or it will license exactly that mistake with a number attached.

**5. Carried refs re-resolve on every send.** Correct and cheap in tokens (the cache absorbs
them), but the *resolution* cost is not bounded the way the token cost is: a session
mentioning twenty files re-reads and re-hashes twenty files per turn. Concurrency hides it
at current scale; it will not scale to a long working session.

**6. Concurrent writes to one session will lose turns.** Saves are atomic, so the file never
corrupts, but two `qh` processes on the same session are last-write-wins. No locking.

**7. Verbs cannot participate in a session.** Deliberate, and probably right, but it means
there is no way to iterate on a structured extraction conversationally.

## What the model does badly, and which of those the harness can fix

Measured on Qwen3-4B-Instruct across a story asked for in four sentences then revised three
times (tone, then vocabulary, then person and tense):

| behaviour | harness-addressable? |
|---|---|
| **Edit by accretion.** Asked to rewrite with an ominous tone, it appended dread clauses to each original sentence rather than rewriting. Bloat then compounds across rounds. | **Yes, structurally.** It appends because the old text is sitting in the conversation history. A revise verb that takes the target text as `{{input}}` with *no* history leaves nothing to append to. |
| **Constraint collapse.** A third simultaneous constraint (tone + sentence count + vocabulary) made it silently drop the first and fail the third anyway. Adding two more constraints froze it entirely. | **Partly.** "Four sentences" is a `strings.Count` away from being checkable, and the phase-3 retry-with-the-error loop already exists. Checkable constraints can be enforced; genuinely fuzzy ones cannot. |
| Verbosity, emoji, closing encouragement | **Yes**, and already done — prompt for the first, output filter for the second. |
| Recalling its own earlier numeric answers | **Yes**, and already working: it correctly recalled a Reynolds number computed four turns earlier. |

The pattern worth generalising: the harness can fix a model limitation whenever the fault is
either *checkable after the fact* or *caused by prompt structure it controls*. It cannot fix
a limitation that is purely a capability gap. Both of the first two rows are the former,
which is why they are worth building.

## Risks ranked by what I would hit first

1. **No evals** — silent quality regressions, and no way to tell a prompt improvement from
   noise on a model this small.
2. **Token estimation** — the first time a context window is pushed hard, the failure will
   look like the model ignoring instructions.
3. **Single verified backend** — the portability claim is untested where it matters.
4. **Session write races** — only once two panes are driving one session, which phase 4
   makes *considerably* more likely.

That last one is worth noting before phase 4 rather than after: splitting the work across
Kitty panes is exactly the thing that turns a theoretical race into a real one.

## Deviations from the roadmap, all deliberate

- Profiles are JSON, not TOML (keeps the binary dependency-free).
- Verb invocation is `qh <verb>`, not `qh extract --verb <name>`.
- Refs carry across session turns; the original design resolved only the latest turn, which
  end-to-end testing showed loses the file on a follow-up question.
- Exact token counting deferred to phase 5, as the roadmap itself assigns it.

## Installation

Resolved during phase 4 prep: `make install` builds to `~/.local/bin/qh`, which is already
on this machine's `$PATH`. `make check` runs fmt, vet and tests — note `gofmt -l` exits 0
even when it finds problems, so the Makefile synthesises the failure.

## Phase 4 precondition discovered during prep

This machine sets `allow_remote_control no` globally and grants it **per window** via
`launch --allow-remote-control`, with the config comment explaining the choice. That is
deliberate least privilege and the Kitty integration must work with it rather than asking
for a global grant. Two consequences:

- Kitty-dependent commands only function in a window launched with the per-window grant,
  so the keybinding *is* the interface, not a convenience.
- An overlay is a different window from the shell beneath it, so reading "the last command
  output" needs `kitty @ --match recent:1`. Reading the focused window would return the
  overlay's own empty buffer.
