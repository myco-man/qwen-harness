# What this is good for

Ratings measured against the actual setup — Qwen3-4B-Instruct-2507 Q4_K_M on llama.cpp,
32768 context, ~32 tok/s — not against a frontier model. Every rating below is from a probe
run on this machine, and where a rating is inferred rather than measured it says so.

Scale: **Strong** (use it for this) · **Usable** (right most of the time, check it) ·
**Marginal** (works when narrowly scoped) · **No** (actively misleading).

## The one result that defines the tool

The same question, same model, ninety seconds apart.

**Unaided** — "what are the six exhaustion levels in 2014 D&D?"

> Level 1: −1 penalty to ability checks and attack rolls. Level 2: −2 … Level 6: −6 and a
> DC 13 Constitution save.

Entirely wrong, and wrong in the specific way this project's own `CLAUDE.md` warns about: it
produced a flat −X ladder, which is the *2024* rules, padded out with invention.

**Grounded with `@src/rules/conditions.ts` and `@src/rules/max-hp.ts:1-40`:**

> Level 1 disadvantage on ability checks. Level 2 halves speed. Level 3 disadvantage on
> attack rolls and saving throws. Level 4 halves hit point maximum. Level 5 reduces speed to
> 0. Level 6 results in death. Cumulative, the 2014 ladder.

Correct, complete, cumulative, correctly attributed.

**That gap is the entire value proposition.** A 4B's parametric memory is not a source of
truth about anything that matters. The harness's job is to make sure the answer comes from a
file instead, and the measured difference between those two modes is the difference between
unusable and reliable.

## Ratings

### Strong — grounded transformation of text you supply

| Task | Evidence |
|---|---|
| Explaining a file or range you point at | `@src/rules/hp.ts:1-30` summarised accurately, including the no-randomness design and the death-save counter scheme |
| Structured extraction to a schema | `qh exports` 5/5 schema-valid, and still 5/5 through a proxy that refuses all constrained decoding |
| Data reshaping (CSV→JSON and similar) | correct once piped input actually reached the model — see the bug note below |
| Commit messages from a diff | "Fix temporary health reduction by applying damage only when temp is positive" — specific and right |
| Short code from a clear spec | `ClampInt` correct and idiomatic first try |
| Terse factual answers | Reynolds number explained correctly; Re = 99,600 computed correctly for water at 20 °C in a 5 cm pipe at 2 m/s |
| Rephrasing, tightening, tone changes — **one shot** | revision under three simultaneous constraints, 5/5 |

The pattern: **the material is in the prompt, and the task is one transformation.**

### Usable — check the output, but it is usually right

| Task | Caveat |
|---|---|
| Multi-turn Q&A about one file | Works, and refs are carried so follow-ups still see the file. Correctly recalled a number it computed four turns earlier. Degrades as context fills. |
| Drafting short prose | Four sentences when four were asked for, competent quality. Longer pieces drift. |
| Summarising a single document | Accurate on code; not tested on long prose. |
| Finding bugs via `qh review` | **Now measured:** given code with two injected bugs (an off-by-one ability-modifier calc, a temp-HP-goes-negative) it caught both at correct severity. It also contradicted itself on a secondary discrepancy when more than one was present, matching the two-constraint ceiling. Treat findings as leads, not verdicts. |
| Explaining terminal errors (`qh explain`) | Mechanism works; the Kitty capture path is interactively unverified. |

### Marginal — only with tight scoping

| Task | Why |
|---|---|
| Iterative revision over several turns | **Measured failure.** Asked to rewrite with an ominous tone, it appended dread clauses to each original sentence rather than rewriting. Adding a third constraint made it silently drop the first. Use `qh revise` instead, which re-sends the text with no history — that configuration measures 5/5 on the same task. |
| Anything needing more than two simultaneous constraints | Same failure. Checkable constraints should be enforced by the harness, not requested in the prompt. |
| Long conversations | 8192 context is the binding limit; see below. |
| Creative writing beyond a few hundred words | Quality falls off, and the brevity default fights it (use `-profile deep`). |

### No — do not use it for these

| Task | Why |
|---|---|
| **Any factual recall without a ref** | The exhaustion result above. Rules, APIs, versions, history, library behaviour — it will answer fluently and be wrong. This is the single most important line in this document. |
| Reasoning across a whole codebase | Nothing retrieves for you. Refs are manual, and the budget fits roughly one medium file. |
| Multi-step agentic work | There is no tool calling, no shell access, no loop that acts. The harness deliberately holds control flow; the model only transforms. |
| Arithmetic or logic you will not check | It got Reynolds right; that is not evidence it gets the next one right. |
| Anything where a confident wrong answer is costly | A 4B's failure mode is fluent fabrication, not visible confusion. |

## Hard ceilings

**Context was never the model's limit — it was a flag.** `--ctx-size 8192` was an arbitrary
choice. Raised to 32768 and measured: ~4.5 GiB of KV cache, ~4 GB still free.

The model's trained window is **262,144 tokens**, read from its own GGUF metadata. 32768 is
not a model ceiling and never was; it is where this machine's memory runs out. The binding
limit is the **Vulkan heap, which caps near 11.3 GiB** — below total system RAM, because the
iGPU's driver will not map more. Any plan to raise context or model size has to fit under
that, not under 15 GB.

```
context_tokens         32768
reserved for the answer   800   (default profile)
prompt budget          31968
  refs slot (50%)      15984   ≈ 60 KB ≈ 1500 lines of code
  system + pinned (25%) 7992
  turns                 remainder
```

**The real cost is wall-clock, not capacity.** Prompt evaluation is **not a flat rate**: it
ranges 133-503 tok/s and the driver is how deep into the context the fill reaches, since
attention cost grows with position. The oft-quoted "230 tok/s" is the average over one cold
0→5473 fill, which makes it a fair figure for *that* operation and a misleading constant.
Either way the cost is paid once, because the prompt cache then absorbs it:

```
5476-token prompt, cold   ttft 23.87s   (3 cached)
same prompt, warm         ttft 95ms     (5475 cached)   251x
same refs, new question   ttft 567ms    (5453 cached)
```

So a large ref is **one slow turn per file, then sub-second follow-ups** — which is exactly
why refs are ordered before the question. The practical rule: ground generously, then ask
many questions against the same material. Switching files mid-session costs a fresh 20-30 s.

The 379 KB `spells.json` is still refused with a suggested line range rather than silently
truncated.

**Throughput.** ~27-35 tok/s, TTFT 250-400 ms warm. A short answer is 1-5 s; a long one 10-50 s.
Prompt caching is doing heavy lifting: 99% cache hits were measured on later turns of a
session, with TTFT dropping 240 ms → 70 ms.

**A bigger model mostly does not fit.** Measured from GGUF metadata and the live Vulkan heap
reading: Qwen3-8B Q4_K_M needs ~10.9 GB at 32k and only fits with quantised KV (~8.6 GB), at
roughly half the speed (est. 14-16 tok/s). **Qwen3-14B does not fit at all** — ~15.2 GB
against 15.85 GB of system RAM and an 11.3 GiB heap cap. An earlier claim here that a 14B
would fit was wrong. MoE models do not help: total weights must be resident regardless of
how few parameters are active per token.

**Capabilities that do not exist.** Tool calling, retrieval, embeddings, multi-file
awareness, image input, reasoning tokens (the model is a non-thinking variant and llama.cpp
would additionally need `--jinja --reasoning-format`).

**One backend verified.** Ollama, vLLM and LM Studio are *believed* compatible because they
speak the same dialect. None has been run, and `Caps()` probes nothing.

## Where the harness adds the most, ranked

1. **Refs.** Turns fabrication into quotation. The exhaustion result is the whole argument.
2. **Schema + validate-retry.** Makes a 4B produce valid structure *mechanically*, including
   on a backend with no constrained decoding at all.
3. **Brevity defaults.** 340 → 76 words on the same question, and 4× less context burned per
   turn, which is what makes multi-turn viable at 8192.
4. **Exact token counting.** The chars/4 estimate ran 604 tokens *over* a 6144 budget while
   reporting 3 under. Budgets that do not bind are not budgets.
5. **The editable transcript.** Repair context in `$EDITOR` and re-send, instead of arguing
   with a small model in-band and adding more bad context.
6. **Evals.** The only thing standing between "I think this prompt is better" and knowing.

## A bug this exercise found

`cat data.csv | qh 'convert this to JSON'` **silently discarded the piped data**:
`readPrompt` took arguments *or* stdin, never both. The model received an instruction with no
input and answered from a memorised example — inventing a table of Alice/Bob/Charlie in place
of the goblins actually piped in.

That is the worst failure class in the whole system: silent input loss producing confident,
plausible output. Fixed in both `ask` and the verb path — material first, question last — with
tests. Found by probing a capability rather than reading the code, which is the third time
this session that running the thing caught what inspection did not.
