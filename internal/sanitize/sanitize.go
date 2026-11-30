// Package sanitize strips emoji from model output.
//
// The system prompt already tells every profile not to use emoji; the local
// models in use (Qwen3-4B, measured) ignore that instruction constantly. A
// prompt is a request, not a guarantee, so the guarantee lives here instead,
// applied to text after it leaves the model and before it reaches the
// terminal or a saved transcript.
package sanitize

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// stripRange is [lo, hi] inclusive. Kept as data, not a chain of
// if-statements, so the boundaries in the doc comment below are the only
// place the ranges need to be read to be checked.
type stripRange struct {
	lo, hi rune
}

// stripRanges is sorted ascending and non-overlapping so isStrip can binary
// search it; keep it that way when adding entries.
//
// What's deliberately absent, and why — this list is the crux of the
// package, the preserved side matters as much as the stripped side:
//
//   - U+2200–U+22FF Mathematical Operators (∇ ∂ ∑ ∫ ≈ ≠ ≤) and U+2190–U+21FF
//     Arrows (→ ← ↔): this tool's first real workload is a fluid-dynamics
//     session. Stripping either range would mangle every equation.
//   - U+2500–U+257F Box Drawing (─ │ ┌): the project's own config files use
//     these in section headers.
//   - U+25A0–U+25FF Geometric Shapes (■ ▶ ◀): ordinary text, not emoji,
//     despite sitting numerically between two ranges that ARE stripped
//     (dingbats below, misc-symbols-and-arrows above).
//   - Greek letters, U+00A9 ©, U+00AE ®, U+2122 ™, and all ordinary
//     punctuation: never touched because they're never matched.
var stripRanges = []stripRange{
	{0x200D, 0x200D},   // ZWJ — joins emoji into one cluster, e.g. family emoji
	{0x203C, 0x203C},   // ‼
	{0x2049, 0x2049},   // ⁉
	{0x20E3, 0x20E3},   // combining enclosing keycap, e.g. the 1️⃣ in "1️⃣2️⃣3️⃣"
	{0x2139, 0x2139},   // ℹ
	{0x2600, 0x26FF},   // Miscellaneous Symbols (☀ ☂ ☎ ♠)
	{0x2700, 0x27BF},   // Dingbats (✂ ✅ ✈ ❌ ❓)
	{0x2B00, 0x2BFF},   // Misc Symbols and Arrows (⬅ ⭐ ⭕) — NOT the arrows block
	{0x3030, 0x3030},   // 〰
	{0x303D, 0x303D},   // 〽
	{0x3297, 0x3297},   // ㊗
	{0x3299, 0x3299},   // ㊙
	{0xFE0E, 0xFE0E},   // text-presentation variation selector
	{0xFE0F, 0xFE0F},   // emoji-presentation variation selector
	{0x1F000, 0x1FAFF}, // all emoji planes: pictographs, transport, supplemental, flags
}

func isStrip(r rune) bool {
	i := sort.Search(len(stripRanges), func(i int) bool {
		return stripRanges[i].hi >= r
	})
	return i < len(stripRanges) && stripRanges[i].lo <= r
}

func isHWS(r rune) bool {
	return r == ' ' || r == '\t'
}

// StripEmoji removes emoji and decorative pictographs from s, collapsing any
// whitespace left stranded by the removal. Implemented as a Filter run over
// the whole string followed by Flush, so there is exactly one place this
// logic lives and whole-string and streamed callers can never drift apart.
func StripEmoji(s string) string {
	if s == "" {
		return s
	}
	var f Filter
	head := f.Write(s)
	tail := f.Flush()
	if tail == "" {
		return head
	}
	return head + tail
}

// Filter is a streaming emoji stripper. Write emits every byte whose output
// is already determined and returns it; everything else about the design
// follows from minimizing what gets held back, since holding output is
// exactly what turns a streamed reply into one that appears all at once.
//
// Two things are genuinely ambiguous and must be held:
//
//  1. An incomplete UTF-8 rune at the end of a chunk — decoding it could
//     change once the rest of its bytes arrive.
//  2. A trailing run of whitespace and/or strip-candidate runes. Whether it
//     collapses to one space, drops entirely, or is passed through literally
//     depends on what comes right after it: a kept rune (interior — collapse
//     if anything in the run was stripped, else pass through unchanged), a
//     '\n' (end of line — drop if anything was stripped, else pass through
//     unchanged), or nothing more ever arriving (end of stream, via Flush —
//     trailing whitespace is never meaningful there, so it is dropped
//     whether or not anything was stripped).
//
// Dropping a line that becomes nothing but the stripped run also drops that
// line's own '\n': "intro\n🎯   \nmore\n" must become "intro\nmore\n", not
// "intro\n\nmore\n". That needs one more bit of state than the run itself —
// whether anything real has been emitted since the last line start — because
// TrimSpace of pure emitted whitespace is still "nothing".
//
// A ZWJ cluster or skin-tone modifier sequence split across chunks is fine
// to strip piecewise, since each codepoint in it is independently in the
// strip table; this is why Filter only needs to be rune-aware, never
// cluster-aware. Do not add cluster detection here — there is nothing for
// it to do.
type Filter struct {
	partial  []byte // bytes of a rune that may still be incomplete
	run      []byte // literal bytes (space/tab only) of the pending run
	hadStrip bool   // true if a strip-candidate rune fell inside run
	hasText  bool   // true if a real (non-whitespace) rune has been emitted since the last line start
}

// Write cleans one chunk, returning everything now resolved. An incomplete
// trailing rune and a trailing whitespace/strip run are held for the next
// call (or Flush).
func (f *Filter) Write(chunk string) string {
	data := chunk
	if len(f.partial) > 0 {
		data = string(f.partial) + chunk
		f.partial = nil
	}

	var out strings.Builder
	i := 0
	for i < len(data) {
		if !utf8.FullRune([]byte(data[i:])) {
			// Not enough bytes yet to know what rune this is; wait for more.
			f.partial = []byte(data[i:])
			return out.String()
		}
		r, size := utf8.DecodeRuneInString(data[i:])
		f.step(&out, r)
		i += size
	}
	return out.String()
}

// Flush resolves whatever is still pending at end of stream: the run is
// trimmed (trailing whitespace at the true end of a reply is never
// meaningful, stripped or not) and any stranded partial-rune bytes are
// emitted as-is, since there is nothing left to complete them with.
func (f *Filter) Flush() string {
	var out strings.Builder
	f.resolveRun(&out, true)
	out.Write(f.partial)
	f.partial = nil
	f.hasText = false
	return out.String()
}

// step resolves one decoded rune against the pending run and appends
// whatever that resolves to out.
func (f *Filter) step(out *strings.Builder, r rune) {
	switch {
	case r == '\n':
		// The whole line must be dropped, '\n' included, when the run being
		// dropped here is the only thing the line ever had — otherwise a
		// line that was nothing but an emoji becomes a blank line instead
		// of disappearing.
		dropLine := f.hadStrip && !f.hasText
		f.resolveRun(out, false)
		if !dropLine {
			out.WriteByte('\n')
		}
		f.hasText = false
	case isStrip(r):
		f.hadStrip = true
	case isHWS(r):
		f.run = append(f.run, byte(r))
	default:
		f.resolveInterior(out)
		out.WriteRune(r)
		f.hasText = true
	}
}

// resolveRun resolves the pending run as if a line ended here: a run that
// had a strip removed from it is dropped outright; a run of plain
// whitespace is passed through unchanged unless trimEnd says this is the
// true end of the stream, where trailing whitespace is dropped regardless.
func (f *Filter) resolveRun(out *strings.Builder, trimEnd bool) {
	if !f.hadStrip && !trimEnd {
		out.Write(f.run)
	}
	f.run = f.run[:0]
	f.hadStrip = false
}

// resolveInterior resolves the pending run when a kept rune follows it
// directly: a run with a removal collapses to one space (or nothing, if the
// removal had no whitespace around it to begin with); a run with no
// removal passes through unchanged, exactly as written.
func (f *Filter) resolveInterior(out *strings.Builder) {
	switch {
	case f.hadStrip:
		if len(f.run) > 0 {
			out.WriteByte(' ')
		}
	default:
		out.Write(f.run)
	}
	f.run = f.run[:0]
	f.hadStrip = false
}
