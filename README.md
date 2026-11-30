# qwen-harness

A terminal harness for driving a local LLM well. Not a chat app.

Built against Qwen3-4B-Instruct on llama.cpp, in Go, with **zero third-party
dependencies** — one static binary, nothing to install but the binary.

## The thesis

The harness is a **prompt compiler**. The model never sees an open-ended request: every
call is a narrow transformation with known-shape input and mechanically constrained output.
The harness owns control flow; the model does local work only.

That is not an aesthetic preference. It is what the measurements forced.

## The one result that explains the whole design

Same model, same question, ninety seconds apart.

**Unaided** — "what are the six exhaustion levels in 2014 D&D?"

> Level 1: −1 penalty to ability checks and attack rolls. Level 2: −2 … Level 6: −6 and a
> DC 13 Constitution save.

Confident, fluent, and entirely wrong — a flat penalty ladder from a different edition,
padded out with invention.

**Grounded with `@src/rules/conditions.ts`:**

> Level 1 disadvantage on ability checks. Level 2 halves speed. Level 3 disadvantage on
> attack rolls and saving throws. Level 4 halves hit point maximum. Level 5 reduces speed
> to 0. Level 6 results in death. Cumulative, the 2014 ladder.

Correct, complete, correctly attributed.

**A 4B's memory is not a source of truth about anything that matters.** Every feature here
exists to make the answer come from a file instead of from the weights.

## Install

```bash
make install     # builds to ~/.local/bin/qh
make check       # fmt, vet, tests
./scripts/backend.sh   # starts llama.cpp; no-ops if one is already up
```

## Use

```bash
qh what is a mutex                          # a bare question just works
qh "explain @src/rules/hp.ts:1-40"          # grounded on a file range
qh find EXHAUSTION_LADDER src               # locate candidate refs by content
git diff --staged | qh commit               # verbs read stdin
qh repl                                     # full-screen interactive UI
qh eval                                     # the quality suite; exits nonzero on failure
```

`qh help` for the full surface.

## How it is put together

| Piece | What it buys |
|---|---|
| **Refs** (`@path:40-90`) | Turns fabrication into quotation. Content is read fresh every send and never stored, so a 50-turn session about a 400 KB file is still a few KB. |
| **Sessions** | Hand-editable markdown. When the model goes wrong you repair the transcript in `$EDITOR` and `qh redo`, instead of arguing in-band and adding more bad context. |
| **Verbs** | A task template is a file — frontmatter plus a prompt. Adding one recompiles nothing. |
| **Constrained output** | `json_schema → json_object → none`, with local validation at every rung and a retry carrying the named fault. A 4B produces valid structure *mechanically*, even on a backend with no constrained decoding at all. |
| **Exact token budgets** | Counted with the model's own tokenizer, cached by content hash. The chars/4 estimate it replaced ran 604 tokens *over* a 6144 budget while reporting 3 under. |
| **Evals** | Every case runs N times and reports a Wilson interval. A baseline comparison calls a difference real only when the intervals do not overlap. |
| **`qh apply`** | The model describes an edit; the harness decides whether it is safe and performs the write. Diff-only by default. |

## Things worth knowing before you trust it

- **Never ask it a factual question without a ref.** See above. This is the single most
  important line in the documentation.
- `qh review` finds real injected bugs, but contradicts itself when more than one
  discrepancy is present. Treat findings as leads, not verdicts.
- Grounding a cold file costs ~20-25 s of prompt evaluation, then follow-ups on the same
  material are sub-second. Ground once, ask many questions.
- Past two simultaneous constraints the model silently drops one. Checkable constraints
  belong in the harness, not the prompt.

[`docs/capabilities.md`](docs/capabilities.md) rates it task by task, with the measurement
behind each rating. [`ROADMAP.md`](ROADMAP.md) has every phase, including the traps found
and the things that turned out to be wrong.

## A note on the documentation

Both documents record failures as prominently as features, including several where a fix
made things worse and had to be reverted with the measurement attached. That is deliberate:
on a model this small the difference between "it works when I try it" and "it works" is
entirely a question of what was measured, and a document that only lists successes inherits
their blind spots.
