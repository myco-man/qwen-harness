# harness — roadmap

A CLI for driving a local LLM well. Not a chat app.

Command name `qh` throughout is a placeholder.

## Thesis

The harness is a **prompt compiler**, not a chat UI. The model never sees an open-ended
request. Every call is a narrow transformation with known-shape input and mechanically
constrained output. The harness owns control flow; the model does local work only.

## The four constraints

1. **CLI only.** No TUI framework, no web UI, no curses.
2. **Kitty is the UI layer.** Panes instead of widgets, OSC-8 hyperlinks instead of a file
   browser, `kitten hints` instead of a selection UI, shell integration instead of
   "paste your terminal output here". Degrade to plain stdout elsewhere.
3. **Model agnostic.** Provider adapters + capability negotiation.
4. **File reference, never file storage.** No byte of a user's file is ever copied into
   harness state. See below — this is the load-bearing constraint.

---

## Refs: the no-duplicate rule

A session stores **pointers**, resolved fresh at prompt-assembly time.

```
@src/core/derive.ts            whole file
@src/core/derive.ts:40-90      line range
@src/core/derive.ts#deriveAc   symbol (phase 3+)
```

A ref on disk is `{path, range, size, sha256, mtime}` — metadata only, no content.
At assembly the resolver reads the file and inlines it. Consequences, all intended:

- **Sessions stay small forever.** A 50-turn session referencing a 400 KB file is still
  a few KB of transcript.
- **Sessions auto-freshen.** Re-running a turn sees current file content. You edit code,
  re-ask, and the model sees the edit without you re-pasting anything.
- **Staleness is detectable.** Hash mismatch on resolve means the file changed since the
  turn that referenced it. Default policy: re-read and annotate the transcript
  (`file changed since turn 4`). Never silently serve stale bytes.

**Trap — reproducibility.** Once a file changes you cannot reconstruct what the model
actually saw. We accept this rather than duplicating content. Mitigations:
- Store the hash, so divergence is always *detectable* even when not recoverable.
- For git-tracked files, store `{blob_oid, commit}` instead. Git is already a
  content-addressed deduplicated store — we get recoverable history for free and still
  write zero bytes of our own.
- Untracked files: hash-only, with a staleness warning at resolve time.

**Dedupe applies to tokens too.** If three turns reference the same file, resolve once and
inline once; later references render as a back-pointer. Same principle, applied to the
context window instead of the disk.

### Storage layout

```
~/.config/qh/
  profiles/*.toml          provider + model + sampler presets
  verbs/*.md               prompt templates (phase 3)
~/.local/share/qh/sessions/
  2026-11-23-derive-refactor.md         transcript — source of truth, hand-editable
  2026-11-23-derive-refactor.refs.json  hash journal — pure CACHE, regenerable
```

The transcript is markdown with turns delimited by headings and refs in-band as plain
`@path:range` text. Human-editable, greppable, diffable, git-able. The sidecar is a cache:
delete it and you lose staleness detection, nothing else. It is never the source of truth.

**Editing the transcript is a first-class operation.** When the model goes sideways you
open the file in `$EDITOR`, delete the bad turn, fix your own phrasing, and `qh redo`.
You never argue with a small model in-band — that just adds more bad context. Branch a
session with `cp`.

---

## Phases

### Phase 0 — spike ✅ *done*
**Runtime: Go** 1.26, stdlib only. No third-party dependencies at all.

One provider adapter against **OpenAI-compatible `/v1/chat/completions`** — the broadest
single target, since llama.cpp's server, Ollama, LM Studio and vLLM all speak it. That
defers the phase 5 decision instead of pre-empting it.

```
cmd/qh/main.go                  ask + profiles, flags, timing, SIGINT handling
internal/provider/provider.go   the backend-agnostic interface
internal/provider/openai.go     the one adapter, SSE streaming
internal/provider/openai_test.go  7 tests, httptest SSE stub
internal/profile/profile.go     config load + env override
scripts/backend.sh              start llama.cpp without the 180-char invocation
```

Deviation from this doc: profiles are **JSON, not TOML**, to keep the spike
dependency-free. Revisit at phase 3, when verbs make profiles rich enough that
hand-editing JSON hurts.

Decisions made here that later phases depend on:
- `Request` keeps `System` and `Turns` as **separate ordered slots**, not a flat message
  slice, so the cacheable prefix is structural. Phase 2 inserts pinned + resolved-ref
  slots between them, each with its own budget.
- Reasoning tokens stream on a **separate channel** and go to stderr, so
  `qh ask ... > out.md` captures the answer only. Discarded unless `--think`.
- SIGINT leaves the partial answer on screen. Never discard generated tokens.

**Measured** against real llama.cpp (`~/src/llama.cpp`, Vulkan) serving
Qwen3-4B-Instruct-2507 abliterated Q4_K_M, three calls sharing one system prefix:

```
call 1   startup 445µs · ttft 240ms · total 504ms · 34.1 tok/s · prompt 53
call 2   startup 475µs · ttft  73ms · total 299ms · 35.4 tok/s · prompt 53 (47 cached)
call 3   startup 316µs · ttft  66ms · total 332ms · 33.9 tok/s · prompt 53 (47 cached)
```

**Startup ~400 µs settles the keybinding question.** Budget was 50 ms; we are two orders of
magnitude under. No daemon needed, now or at any later phase.

**The prompt cache is real and reported.** 47 of 53 tokens served from cache, TTFT 240 ms →
~70 ms, a 3.4× improvement on the latency the user actually feels. This promotes the
`System`/`Turns` slot split from a tidiness choice to a **load-bearing performance
decision** — phase 2's assembler must keep volatile content at the tail or it forfeits this.
llama.cpp honours `cache_prompt` and does populate
`usage.prompt_tokens_details.cached_tokens`.

**Trap — the reasoning channel is inert on this setup, and the model is only half the
reason.** Qwen3-4B-*Instruct*-2507 is a non-thinking variant: asked to think step by step it
emits ordinary content tokens and the server never sends `reasoning_content`. But a Thinking
variant alone is not enough either — llama.cpp needs `--jinja` plus a `--reasoning-format`
to split `<think>` tags into the separate field. So the reasoning code path is written and
unit-tested but has never run against real output. **Treat it as unverified until both a
Thinking model and those server flags are in play.**

Exit criteria met.

Backend launch is `scripts/backend.sh` — it resolves the HF-cache snapshot glob, sets
`LD_LIBRARY_PATH` (required: `llama-server` is a 12 KB shim that links its real work out to
`.so` files beside it), names which weights it picked when several match, and no-ops if
something is already listening. Overridable via `LLAMA_BIN_DIR MODEL_GLOB PORT CTX_SIZE NGL`.

Profiles written at `~/.config/qh/profiles/`: `default` (temp 0.7) and `terse`
(temp 0.2, one-sentence system prompt) — the second doubles as the first evidence that
per-task sampler presets belong in config rather than flags.

### Phase 1 — refs and the resolver ✅ *done*

```
internal/ref/parse.go      ref grammar
internal/ref/resolve.go    read, dedupe, size/binary guards, git provenance
internal/ref/journal.go    hash journal (cache), staleness detection
internal/ref/render.go     the block the model sees, + token estimate
internal/term/term.go      OSC 8, TTY and Kitty detection
```

Grammar: `@path`, `@path:40`, `@path:40-90`, `@path:40-` (to EOF), `@"with spaces.md"`.
`@` must sit at a word boundary, so `foo@bar.com` is not a ref. Trailing sentence
punctuation is stripped — `@foo.go?` and `@a.go, @b.go` behave as written.

New command: **`qh refs`** dry-runs resolution — paths, line counts, token estimates,
hashes, git recoverability, staleness — and sends nothing. Exits nonzero when refs were
written but none resolved.

**Measured** against a real TypeScript codebase and the live 4B:

```
startup 178µs · 1 ref in 3.114ms · ttft 328ms · total 1.151s · prompt 739 (729 cached)
startup 171µs · 3 refs in 6.614ms · ttft 3.677s · total 6.865s · prompt 1391
```

**729 of 739 tokens cached settles the ref placement question empirically.** Putting ref
blocks at the head of the first user turn (rather than in their own message) keeps them
inside the cacheable prefix, so re-asking about one file costs almost nothing. Phase 2's
assembler must not disturb this.

Startup is unchanged at ~175 µs because **ref resolution is timed separately** — folding
file I/O, hashing and git lookups into "startup" hid a real per-ref cost behind a number
that means process init. Resolution runs concurrently across refs: ~3 ms for one with git
provenance, ~2.2 ms each for three with `-no-git`.

Verified behaviours:
- **Guards.** A 379 KB generated data file is refused with the limit, the actual size, and a
  suggested range — never silently truncated. Binary files (NUL) refused. Directories,
  missing files, inverted ranges, start-past-EOF all refused with a reason.
- **Partial failure.** One bad path does not sink the good refs beside it.
- **Dedupe.** The same file-and-range twice, or spelled `a.txt` and `./a.txt`, inlines once.
  Distinct ranges of one file stay distinct.
- **Freshness.** Content is re-read every call; editing between calls changes what the
  model sees with nothing re-pasted.
- **Staleness.** Change reported on the next resolve, silent when unchanged.
- **No storage.** A test asserts the journal file contains a sentinel string from the
  file's content *nowhere* — 1393 bytes tracked 5 files.
- **Git provenance.** Committed content reports `recoverable`; uncommitted reports
  `NOT recoverable`, which is the honest answer since the blob is not in the object DB.

Exit criteria met.

### Phase 2 — sessions ✅ *done*

```
internal/session/session.go   session lifecycle, listing, active pointer
internal/session/parse.go     transcript parse + render + atomic save
internal/assemble/assemble.go slots, budgets, eviction
```

Commands: `new`, `resume`, `list`, `redo`, `edit`, `show`, `end`.

Transcript sections, all hand-editable: `## system` (overrides the profile prompt),
`## pinned` (always sent, never evicted, may contain refs), `## user` / `## assistant`.

**Transcript parsing is fence-aware.** A model that prints `## user` inside a ``` block
must not be able to forge a turn boundary — without this, one code-block answer silently
splits the conversation. Headings count at column 0 only, and `~~~` fences count too.

**Slot order, enforced by a test rather than a comment:**

```
system + pinned  |  carried refs  |  current refs  |  turns (volatile, last)
```

**Carried refs — a design flaw caught by end-to-end verification.** The first
implementation resolved only the latest turn's refs. Asking "which of those is a constant?"
as a follow-up then lost the file, and the model answered from remembered names alone. Refs
mentioned earlier in a session are now re-resolved fresh on every send and kept. The cost
is near zero because they sit in the cached prefix: the follow-up ran at 756 of 780 tokens
cached. Current-turn refs are mandatory (over budget is an error); carried refs are
evictable (oldest dropped, and reported).

**Eviction policy.** Turns are the only slot that evicts rather than erroring — history is
expendable in a way the user's own instructions are not. A dangling assistant turn at the
front is dropped too: an answer whose question was evicted reads to the model as something
it said unprompted. An oversized system/pinned or current-refs slot errors with the token
counts and the fix, because a model that appears to ignore truncated instructions is the
worst failure mode available.

**Measured** on the live 4B:

```
turn 1, ref present    prompt 741 (740 cached) · est sys 23/refs 339/turns 17
turn 2, carried ref     prompt 780 (756 cached) · est sys 23/refs 339/turns 46
after hand-edit + redo  prompt 782 (761 cached) · answered the edited question
eviction, 400-tok ctx   dropped 6 oldest turns · prompt 15
```

Verified end to end: session survives restart; hand-editing the transcript then `qh redo`
drops the stale answer and re-sends the edited question (different, correct answer); pinned
prose reaches the system slot and changes the reply; `-no-session` is genuinely isolated
(prompt 10 tokens); budget overruns error with actionable messages; a 4-turn session
referencing a 150-line file is **320 bytes on disk**.

Exit criteria met.

Deferred to phase 5 by design: exact token counting. Budgets use the chars/4 estimate, and
the roadmap already assigns tokenizer abstraction to the provider-breadth phase.

### Phase 3 — verbs ✅ *done*

```
internal/verb/verb.go    verb loading, frontmatter, template render
internal/verb/schema.go  JSON Schema subset validator + JSON extraction
cmd/qh/verbcmd.go        constraint ladder + validate-retry loop
cmd/qh/stream.go         shared streaming, extracted from ask
```

A verb is `~/.config/qh/verbs/<name>.md`: a JSON frontmatter block between `---` fences,
then the prompt body with `{{input}}`. Read fresh on every invocation, so editing one takes
effect immediately with nothing to reload. Frontmatter carries `temperature`, `top_p`,
`min_p`, `max_tokens`, `think`, `schema`, `retries`, `system`, `description`.

`temperature` is a **pointer** internally so that `0` — the right value for extraction — is
distinguishable from unset.

Invocation is `qh <verb> [input]`, dispatched when argv[0] matches no built-in. Built-ins
always win, so adding a verb can never shadow one; `Exists` refuses path separators and dots
so argv cannot escape the verb directory. Verbs read stdin when piped
(`git diff | qh review`) and are deliberately **one-shot** — `qh summarize @file` must not
append to whatever session happens to be active.

**Rule: if a verb's prompt needs more than one paragraph, it is two verbs.**

#### Two independent mechanisms, not one

```
ladder:      json_schema  →  json_object  →  none      (ask the BACKEND to enforce)
validation:  extract → decode → validate → retry       (check what ACTUALLY arrived)
```

Correctness never depends on which rung the backend accepted. A backend that ignores
`response_format`, or enforces it loosely, is caught by local validation. The retry hands
back the failed attempt **plus the named faults** — small models repair a named defect far
more reliably than they re-derive an answer. Ladder steps do not consume the retry budget;
a network error is never mistaken for an unsupported feature.

The validator is a deliberate JSON Schema subset (type, required, properties, items, enum,
minimum/maximum, min/maxLength, min/maxItems, additionalProperties) — no dependency, and it
reports *every* problem rather than the first, because a model fixes three named faults in
one retry but needs three round trips to fix them singly. Schema typos fail at **load**
time, before a generation is paid for.

`ExtractJSON` strips fences and surrounding prose, and tracks string state so a brace inside
a string value cannot end the scan early. Rejecting ```` ```json\n{...}\n``` ```` would
discard a correct answer on a formatting technicality.

**Measured.** llama.cpp *does* accept `response_format: json_schema` — `qh exports` returned
valid JSON first try at `constraint json_schema`. To verify the exit criterion properly, a
proxy (`scratchpad/no_schema_proxy.py`) rejected every `response_format` to simulate a
backend without constrained decoding:

```
qh: backend rejected json_schema, falling back to json_object
qh: backend rejected json_object, falling back to none
qh: attempt 1 failed validation (1 problem), retrying
{"exports": [ ... ]}            ← schema-valid
constraint none · 2 attempts · prompt 1108 (1063 cached)
```

Exit criterion met: schema-valid JSON from a backend with no native constraint, via prompt
guidance plus one local validate-retry.

Deviation: invocation is `qh <verb>`, not the `qh extract --verb invoice` this doc
originally sketched. One verb per file with its own schema makes the extra flag redundant.

### Phase 4 — Kitty ✅ *done*

```
internal/kitty/kitty.go    remote control: get-text, launch, notify, clipboard
cmd/qh/kittycmd.go         explain / pane / notify + the -notify flag
docs/kitty.conf            config snippet, per-window grant
```

Commands: `qh explain [-from focused|previous] [-screen] [-clip]`, `qh pane [-location]
[-cmd]`, `qh notify`, plus opt-in `-notify` on `ask`/`redo`/verbs.

**This machine grants remote control per window, not globally**
(`launch --allow-remote-control`, with `allow_remote_control no`). Two consequences that
shaped the design, both discovered by inspecting the real kitty.conf rather than assuming:

- **A keybinding is the interface.** Commands needing `kitty @` only work in a window
  launched with the grant, so `docs/kitty.conf` leads with the per-window form and keeps the
  global setting at `no`. Recommending a global grant would have regressed a deliberate
  least-privilege choice.
- **An overlay is not the window it covers.** `kitty @ get-text` with no `--match` reads the
  *focused* window, which for an overlay is its own empty buffer. So `qh explain` defaults to
  `-from previous` (`--match recent:1`). Without this the headline feature returns "nothing
  captured" when invoked exactly as documented.

**`kitten notify` and `kitten clipboard` do not use remote control at all** — they talk to
the terminal over OSC escape sequences (verified against kitty's source). So they work with
`allow_remote_control no`, and gating them on `Available()` is a bug. `qh notify` and
`qh explain -clip` both had it; both fixed.

Every exec is bounded by a 3 s timeout, because qh is bound to a keystroke and a stale
remote-control socket must not hang it. The exec layer is an injectable package var so argv
construction and output parsing are unit-tested without a live Kitty.

Untested end-to-end: `Split`/`Overlay`/`SetTitle`/`get-text` against a real socket. This
environment has kitty on PATH but is not running inside it, so only argv construction and
the `Available()` gating are covered.

#### Original sketch

Everything here is Kitty doing the work:

| Need | Kitty feature |
|---|---|
| Layout | `kitty @ launch --location=vsplit` — transcript pane, input pane |
| "Explain that error" | shell integration + `kitty @ get-text --extent=last_cmd_output` |
| Pick a path off screen into a ref | `kitten hints` bound to a key |
| Long generation finished | `kitten notify` |
| Clipboard in/out (works over ssh) | `kitten clipboard` / OSC 52 |
| Clickable file refs | OSC 8 hyperlinks + `open_actions` |
| Any image or diagram output | graphics protocol / `kitten icat` |
| App keybindings | `map f1 launch --type=overlay qh ask` in `kitty.conf` |

Ship a `kitty.conf` snippet as documentation. Detect via `$KITTY_WINDOW_ID`; every feature
degrades to plain stdout when absent, so Kitty is a capability, not a dependency.

Exit: piping the last command's output into a verb with one keystroke, and refs printed by
the harness open in `$EDITOR` on click.

### Out of band — found by stress-testing, fixed early

A deliberately adversarial session (hydrodynamics, nine turns, model asked to emit markdown
headings) surfaced three defects that no unit test would have caught. All three are fixed
ahead of their nominal phase.

**1. Transcript heading forgery — history rewriting.** Asked to format a dialogue with
`## User` / `## Assistant` headings, the model emitted exactly that, unfenced. A real 10-turn
session parsed as **19 turns**, shredding one answer into ten fake ones. Three turns later,
asked what the first question was, the model answered with a line *it had invented* — now
sitting in the transcript as a user turn. `qh redo` would have re-sent the model's own
fabrication as the user's words.

Fixed by escape-on-write / unescape-on-read in `internal/session`, with one shared predicate
so Render and Parse are exact inverses at any backslash depth. Escaping runs unconditionally,
including inside fences: Parse already ignores fenced headings, but a hand-edit that deletes
one backtick would otherwise turn a documented example back into live delimiters, and
hand-editing is a first-class workflow here. Also added `Session.Problems()`, which flags
consecutive same-role turns — the signature of both forgery and a botched hand-edit.

**2. The chars/4 estimate did not bind the budget.** Measured mid-session:

```
prompt budget    6144      estimated turns 6141  -> 3 under, eviction never fired
ACTUAL prompt    6748      -> 604 OVER; prompt+reserve 8796 vs 8192 context
```

The error is **content-dependent, not a constant margin**: plain prose estimates 21% *high*
("Explain the Navier-Stokes equations…" is 14 tokens, estimated 17), while markdown, LaTeX
and emoji push it low. Padding the estimate cannot fix that.

Fixed by `internal/tokcount` over llama.cpp's `/tokenize` (at the server root — `/v1/tokenize`
is a 404). Counts are cached on `namespace:sha256(text)`, and because turn text is immutable
once written, each turn is tokenized **at most once ever** — so a send costs O(1) backend
calls, not O(turns). Falls back to the estimate permanently on `ErrNoTokenizer`, so a backend
without the endpoint pays one failed call, not one per count. `assemble.Result.Estimated`
reports which mode was used, because an approximate budget and an enforced one are different
promises.

**3. Verbosity.** The `default` profile had no system prompt, so one-line questions drew
~1450-token answers padded with emoji, headings and closing encouragement — which is what
burned the context window in eight turns. Measured on one question:

| system prompt | words |
|---|---|
| none | 340 |
| "at most 3 sentences" | 59 |
| current default | 76 |

The current default cuts padding ~4× while preserving the gap between simple and complex
answers (76 words vs 254 for Navier-Stokes), so it is not a flat cap. `max_tokens` also
dropped 2048 → 800, which frees 1248 tokens of prompt budget. Capping tokens alone was
rejected: it truncates mid-sentence instead of making the model choose brevity.

Profiles now ship in `examples/profiles/`: `default`, `terse`, `deep`, `tiny`.

**4. No emoji, enforced rather than requested.** Every profile's system prompt already said
"no emoji" and the model emitted them anyway. Prompts are requests. `internal/sanitize`
strips emoji from the output path — before printing *and* before the transcript stores them —
with an `-emoji` escape hatch. The hard part is the preserve-list: ∇ ∂ ≈ → and box-drawing ─
must survive while ✅ ⭐ 🌊 do not, so Mathematical Operators, Arrows, Geometric Shapes and
box-drawing blocks are explicitly excluded from the strip set.

### Tiers 0-2 — acting on the three-agent audit ✅ *done*

Three parallel audits (model/runtime, harness code, workflow) produced a ranked plan. What
landed, and what the retests said.

**Tier 0 — verified bugs**

- **Refs were parsed out of captured material.** `git diff | qh review` read `@@ -10,7 +10,7 @@`
  as a file ref; Java and Python source did the same with `@Override` and `@staticmethod`.
  Noisy stderr in the common case, and a silent splice of an unrelated file in the unlucky
  one — on the flagship use case. Fixed with `promptParts`, which keeps what the user TYPED
  separate from material captured for them; refs resolve against the typed half only, and
  `stripCaptured` handles session history, where a turn stores the combined text. Measured
  0 spurious refs across all three, typed refs intact.
- `review.md` truncated findings mid-sentence at `max_tokens: 800`. Raised to 1200.
- **A fix I had to revert.** The audit flagged that pinning `--n-gpu-layers 99` suppresses
  llama.cpp's memory-fit check. Removing the pin let auto-fit leave layers on the CPU and
  generation fell **32 → 11-16 tok/s**. Restored, with the measurement written into
  `backend.sh` so the next reader of that warning does not repeat it. Acting on a warning
  without measuring its cost is how this regression happened.

**Tier 1**

- `TopK` added through all five layers (it existed nowhere), and profiles set to Qwen3's
  published tuning: `top_p 0.8, top_k 20, min_p 0`.
- **`min_p: 0` was inexpressible.** `profile.Load` overlays the file on `Default()`, so an
  absent key meant "keep 0.05", and `omitempty` dropped an explicit zero on the wire. Fixed
  with pointer semantics so unset and zero stop being the same thing. Verified on the wire
  with an echo server rather than by reading the code.
- **Patch provenance made real, then redesigned.** `ref.Render` now prints the content hash,
  which was computed for free and thrown away. First attempt had the verb echo it back as
  `base_sha256`; measured result was `a1b2c3d4e5f6` — the *shape* of a hash. Transcribing
  twelve random hex characters is close to the worst thing to ask a 4B, and it was
  bookkeeping the harness already did. `qh apply` now reads the hash from the ref journal:
  nothing is asked of the model, and nothing can be fabricated. Verified — a stale patch is
  refused with the real hashes while the model supplies no hash at all.
- Docs corrected on three counts: the model's trained window is **262,144 tokens** (32768 is
  a memory ceiling, not a model one), prompt eval is **133-503 tok/s** and depth-dependent
  rather than a flat 230, and **a 14B does not fit** — an earlier claim here that it would
  was wrong, given an 11.3 GiB Vulkan heap below system RAM.

**Tier 2**

- **`qh find`** — grep-then-ref, printing clickable `@path:line` candidates. The roadmap's
  own non-goals said "refs plus grep first" and only the refs half had been built. Symbol
  refs make grounding a *known* file cheaper; this fixes not knowing which file, which is the
  more common failure. 25 ms on this repo, skips vendor dirs and oversize generated files,
  sends nothing to a model — picking the relevant match is a judgement the user makes in a
  second and a 4B makes badly.
- **Prose assertions** in the verb retry loop, reusing the eval checkers: a verb declares
  `assert` and a missed property is retried with the named fault. **Built but unexercised** —
  the constraint collapse it targets is a multi-turn phenomenon, and verbs are one-shot. The
  identical collapse scenario passes 3/3 as a verb with zero retries. The mechanism is proven
  by stub test rather than demonstrated in practice, and opting in costs live echo, since a
  retried attempt cannot be un-printed.

### Phase 5 — provider breadth
llama.cpp (GBNF, `cache_prompt`), Ollama (`format`), any OpenAI-compatible endpoint
(vLLM, LM Studio). Capability probe at profile creation, cached in the profile.

Adapters must abstract: chat vs completion endpoint, constrained-decoding dialect,
prompt-cache flags, reasoning/thinking toggle, tool-call dialect (Hermes tags vs
`tool_calls`), and token counting.

Exit: the same verb produces valid output on all three backends.

### Phase 6 — evals ✅ *done*

```
internal/eval/eval.go     Case, Runner, Wilson, baseline comparison
internal/eval/assert.go   deterministic assertions
cmd/qh/evalcmd.go         qh eval
examples/evals/*.md       7 cases, each from a measured failure
docs/eval-baseline.json   the current baseline
```

`qh eval [-dir] [-runs N] [-case NAME] [-save F] [-baseline F] [-v] [-json]`. Case files use
the verb format: JSON frontmatter, prompt body. Assertions are `contains`, `not_contains`,
`regex`, `not_regex`, `min/max_words`, `min/max/exact sentences`, `max_lines`, `no_emoji` and
`json_schema` (reusing the verb validator, so a schema'd verb is evaluated the way it runs,
constraint and all).

**Every assertion is exactly computable, by design.** No model grades another model: a
stochastic grader over a stochastic generator yields a number whose movement cannot be
attributed to either. That rules out "is this well written?" and keeps only arithmetic
questions — a real limit, and the right trade for a regression suite.

**Each case runs N times and reports a pass rate with a Wilson 95% interval.** This is the
whole point. A suite reporting pass/fail from one sample would license confident claims about
changes that are coin flips — which is exactly the mistake already made in this project, where
the brevity prompt was adopted on a single word-count comparison. A baseline comparison calls
a difference real **only when the intervals do not overlap**; everything else prints as
"within noise".

Wilson rather than the normal approximation because the normal interval has zero width at
5/5 — the case a small suite hits most often, and precisely where an honest width matters.
Hand-computed values are asserted in the tests.

**Honest about being underpowered.** At n=5, 5/5 spans 57–100% and cannot be distinguished
from 4/5; even n=30 leaves 100% and 80% overlapping. The report says so in its own output.
n=5 (~3 min) is a smoke test; n=30 (~17 min) is the floor for claiming an improvement.

**Measured baseline** — all 7 cases 5/5, with cost visible:

```
brevity                   5/5   3519 ms    96 tok
instruction-following     5/5    217 ms     3 tok
no-emoji                  5/5   6899 ms   193 tok
no-padding                5/5    708 ms    17 tok
revise-under-constraints  5/5   5643 ms   161 tok
sentence-count            5/5   3924 ms   114 tok
structured-output         5/5   4075 ms   118 tok
```

Evals never touch a session (an eval appending to the active transcript would corrupt it and
change the next run's prompt) and run with the emoji filter **off**, so a `no_emoji`
assertion sees what the model produced rather than what the filter cleaned — otherwise it
would pass by construction.

#### What building the suite found

Writing the cases immediately caught a case that lied. `sentence-count` was labelled as
documenting a known weakness and then passed 5/5: the constraint-collapse failure measured in
the story test needed *competing* constraints, and alone the model handles an exact count
fine. Tightening it to three simultaneous constraints still passed 5/5.

Reproducing it faithfully as a **one-shot revision** — the text to rewrite placed in the
prompt rather than sitting in conversation history — also passed 5/5. That is a result, not a
null: the identical task collapsed in the multi-turn session (round 2 dropped the
four-sentence rule and degenerated into twelve fragments), so **the failure was caused by the
conversation history, not by task difficulty**. Which converts the `revise` verb from a
reasoned guess into an evidence-backed fix, and it now ships in `examples/verbs/`.

### Phase 6 — original sketch
A file of ~20 cases you actually care about. `qh eval` scores them. Local model output is
noisy enough that vibes lie about whether a prompt change helped.

Exit: a deliberate prompt regression shows up as a score drop.

### Phase 7 — tools (later, maybe)
A ReAct loop with **at most four** tools. Small models degrade sharply past that and past
~3 steps. Wherever the harness can decide the sequence, the harness decides it.

---

### Phase 7 — the TUI ✅ *built; interactively unverified*

**A direction correction, recorded because it changes an earlier decision.** "CLI" was read
here as one-shot commands, and what was wanted was closer to Claude Code: a persistent
interactive loop. What exists is *stateful one-shot* — the conversation persists in the
transcript, but every `qh ask` is a fresh process. The original brainstorm listed this as
"shape B, a file-backed REPL" and said it would be merged with the unix-verb shape; shape A
and B's *storage* were built, and the loop never was. That gap was introduced here, not
missed by the user.

Two earlier positions are explicitly overridden by this phase, both by the user's decision
after the trade-offs were put to them:

- "A TUI framework" was a non-goal. It remains a non-goal as a *dependency* — the TUI is
  hand-built — but a TUI is now wanted.
- Zero dependencies is kept. `golang.org/x/term` was offered for line editing and declined,
  so raw mode goes through `syscall`/`ioctl` directly. `syscall.Termios`, `TCGETS/TCSETS`,
  `TIOCGWINSZ` and `SIGWINCH` are all stdlib on Linux, so this costs nothing but care.

**The constraint that shapes the architecture: a TUI cannot be tested from the agent's
shell** (`TERM=dumb`, no tty). So the design pushes everything into testable layers and
keeps the untestable part as thin as possible:

```
internal/tui/key.go      bytes -> key events; pure state machine      ✅ 13 tests
internal/tui/screen.go   cell grid + diff renderer + Snapshot()        ✅ 15 tests
internal/tui/termios.go  raw mode, winsize, SIGWINCH — the only tty code ✅ thin
internal/tui/editor.go   line editor over key events                  ✅ 28 tests
internal/tui/layout.go   transcript + input + status panes             ✅ 20 tests
internal/tui/termios.go  + Suspend, so $EDITOR can borrow the terminal ✅
cmd/qh/slash.go          slash parsing and completion                  ✅ 4 tests
cmd/qh/repl.go           wiring: session, assemble, streaming, slashes ✅
```

`qh repl` (or `qh chat`). 93 test cases in internal/tui, 462 across the project.

**Everything crossing into the UI goroutine is a message.** The generation runs on its own
goroutine and posts deltas down a channel; all state mutation and all drawing happen on the
loop. Frames coalesce whatever has already queued before drawing, because at 30 tok/s one
frame per token is wasted work.

**Nothing may write to stderr while the TUI owns the screen.** The one-shot path reports ref
diagnostics to stderr, which inside the UI lands at whatever cursor position the diff
renderer last left and corrupts the frame. Hence `resolveRefsQuiet` and `say()`: every
message is routed into the transcript as a notice, where it also survives scrollback — a
warning that vanishes on the next keystroke may as well not exist.

**The context budget is now always visible** in the status line, labelled `tok` or `est`.
It was previously only reachable behind `-timing`, which meant nobody saw it until something
broke.

Slash commands: `/help /new /resume /list /end /edit /redo /refs /pin /profile /verbs
/clear /quit`. Tab completes, and refuses to guess on an ambiguous prefix — `/re` matches
redo, refs and resume, so it does nothing rather than pick one. A line starting with a path
(`/home/...`) is not treated as a command.

`/edit` suspends the terminal, hands it to `$EDITOR` with its mode restored, then re-enters
and reloads the transcript — the hand-edit-then-`/redo` loop, now without leaving the UI.

**The one-shot commands stay.** A REPL cannot do `git diff | qh review`, so the unix-verb
surface is not replaced by this, only joined.

`Screen.Snapshot()` returning `[]string` is what makes layout assertable without a
terminal — tests read the grid instead of parsing escape sequences.

Decisions already made and tested:

- **The diff renderer is not an optimisation**, it is what makes the approach viable. Full
  redraws flicker and are unusable over ssh. A test asserts that unchanged text is never
  re-emitted, and that one style run costs one SGR rather than one per cell.
- **A resize forces a full repaint.** The terminal has reflowed its own contents, so diffing
  against what was last drawn would leave stale cells.
- **Bracketed paste is mandatory, decoded as a single event.** Without it a multi-line paste
  delivers each newline as Enter, submitting every line of the paste as its own prompt — the
  most destructive input bug a REPL can have. Tested split across reads, including a
  terminator split mid-marker.
- **Every escape sequence survives being split at any byte**, asserted by feeding input one
  byte at a time and comparing against whole-string decoding. A terminal gives no guarantee
  that one read is one event.
- **A lone ESC is held, not guessed.** It is indistinguishable from the start of a sequence
  until more bytes arrive or the read times out.
- **The terminal is always restored** — `Close` is idempotent and reachable from a defer, a
  signal handler and a panic recovery at once. A crash that leaves raw mode with no echo
  looks to the user like a broken shell. `ISIG` is off so Ctrl-C arrives as a byte and the UI
  can decide whether it cancels a generation or exits.
- Rune width is a compact range table covering CJK, Hangul, Kana and fullwidth forms rather
  than a full Unicode database; rarer scripts are assumed single-width, which is wrong and
  accepted.

## Non-goals

- A third-party TUI framework. The TUI is hand-built; see phase 7.
- A vector DB / RAG stack. Refs plus grep first; revisit only if that demonstrably fails.
- Multi-user, auth, sync, a server.
- Copying file content into harness state, for any reason, ever.

## Open decisions

**Reasoning-token handling.** Phase 0 streams them to stderr and discards them unless
`--think`. Still open for phase 2: does a reasoning block ever belong *in* the transcript,
and if so does it count against the context budget? Leaning no and no, with the raw
response kept in the sidecar cache for debugging.

**Symbol refs (`@file#symbol`).** Needs tree-sitter or LSP. Real value, real dependency.
Deferred to phase 3 as a maybe.
