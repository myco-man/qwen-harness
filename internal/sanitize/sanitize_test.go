package sanitize

import (
	"strings"
	"testing"
)

func TestStripEmoji_EachStrippedRange(t *testing.T) {
	cases := []struct {
		name string
		r    rune
	}{
		{"ZWJ", 0x200D},
		{"double exclamation", 0x203C},
		{"interrobang", 0x2049},
		{"combining enclosing keycap", 0x20E3},
		{"information source", 0x2139},
		{"misc symbols", 0x2614},            // ☂
		{"dingbats", 0x2705},                // ✅
		{"misc symbols and arrows", 0x2B50}, // ⭐
		{"wavy dash", 0x3030},
		{"part alternation mark", 0x303D},
		{"circled congratulation", 0x3297},
		{"circled secret", 0x3299},
		{"text variation selector", 0xFE0E},
		{"emoji variation selector", 0xFE0F},
		{"emoji plane", 0x1F680}, // 🚀
		{"emoji plane top", 0x1FAFF},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := "a" + string(c.r) + "b"
			got := StripEmoji(in)
			if strings.ContainsRune(got, c.r) {
				t.Errorf("StripEmoji(%q) = %q, want U+%04X removed", in, got, c.r)
			}
		})
	}
}

func TestStripEmoji_PreservedRanges(t *testing.T) {
	cases := []struct {
		name string
		r    rune
	}{
		{"nabla", '∇'},
		{"partial differential", '∂'},
		{"almost equal", '≈'},
		{"rightwards arrow", '→'},
		{"leftwards arrow", '←'},
		{"box drawing horizontal", '─'},
		{"black right-pointing triangle", '▶'},
		{"greek rho", 'ρ'},
		{"copyright", '©'},
		{"trademark", '™'},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := "a" + string(c.r) + "b"
			got := StripEmoji(in)
			if !strings.ContainsRune(got, c.r) {
				t.Errorf("StripEmoji(%q) = %q, want U+%04X preserved", in, got, c.r)
			}
			if got != in {
				t.Errorf("StripEmoji(%q) = %q, want unchanged (no emoji present)", in, got)
			}
		})
	}
}

func TestStripEmoji_RealFailureExample(t *testing.T) {
	in := "Great question! 🌊 The Reynolds number ✅ is the ratio ∇·u → turbulence 🚀💧"
	got := StripEmoji(in)

	for _, r := range []rune{'🌊', '✅', '🚀', '💧'} {
		if strings.ContainsRune(got, r) {
			t.Errorf("StripEmoji result still contains %q: %q", string(r), got)
		}
	}
	for _, r := range []rune{'∇', '→'} {
		if !strings.ContainsRune(got, r) {
			t.Errorf("StripEmoji result lost %q: %q", string(r), got)
		}
	}
	if strings.Contains(got, "  ") {
		t.Errorf("StripEmoji left a double space: %q", got)
	}
	want := "Great question! The Reynolds number is the ratio ∇·u → turbulence"
	if got != want {
		t.Errorf("StripEmoji(%q) =\n %q\nwant\n %q", in, got, want)
	}
}

func TestStripEmoji_ZWJSequence(t *testing.T) {
	// Family: man + ZWJ + woman + ZWJ + girl + ZWJ + boy.
	const zwj = "‍"
	family := "\U0001F468" + zwj + "\U0001F469" + zwj + "\U0001F467" + zwj + "\U0001F466"
	in := "our family " + family + " is here"
	got := StripEmoji(in)
	if strings.Contains(got, zwj) {
		t.Errorf("StripEmoji left a stray ZWJ: %q", got)
	}
	want := "our family is here"
	if got != want {
		t.Errorf("StripEmoji(%q) = %q, want %q", in, got, want)
	}
}

func TestStripEmoji_SkinToneModifier(t *testing.T) {
	// Thumbs up + Fitzpatrick type-4 modifier.
	thumbsUp := "\U0001F44D\U0001F3FD"
	in := "nice " + thumbsUp + " work"
	got := StripEmoji(in)
	want := "nice work"
	if got != want {
		t.Errorf("StripEmoji(%q) = %q, want %q", in, got, want)
	}
}

func TestStripEmoji_KeycapDigitsSurvive(t *testing.T) {
	// 1️⃣2️⃣3️⃣ — the digits are plain text, only VS16 + keycap combiner strip.
	in := "1️⃣2️⃣3️⃣"
	got := StripEmoji(in)
	want := "123"
	if got != want {
		t.Errorf("StripEmoji(%q) = %q, want %q", in, got, want)
	}
}

func TestStripEmoji_LineDroppedWhenOnlyEmoji(t *testing.T) {
	in := "intro\n🎯   \nmore text\n"
	got := StripEmoji(in)
	want := "intro\nmore text\n"
	if got != want {
		t.Errorf("StripEmoji(%q) = %q, want %q", in, got, want)
	}
}

func TestStripEmoji_LineWithTextAndEmojiKeepsText(t *testing.T) {
	in := "line one 🎯 stays\nline two\n"
	got := StripEmoji(in)
	want := "line one stays\nline two\n"
	if got != want {
		t.Errorf("StripEmoji(%q) = %q, want %q", in, got, want)
	}
}

func TestStripEmoji_Identity(t *testing.T) {
	cases := []string{
		"",
		"plain text",
		"double  space  preserved",
		"trailing space \n",
		"tab\tseparated\tvalues",
		"multiple\n\n\nnewlines",
		"line with trailing spaces   \nand another\n",
		"∇·u → turbulence, ρ is density (© 2026, all rights reserved ™)",
		"single\nline\nno\ntrailing\nnewline",
	}
	for _, in := range cases {
		got := StripEmoji(in)
		if got != in {
			t.Errorf("StripEmoji(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestFilter_StreamingByteAtATime(t *testing.T) {
	in := "Great question! 🌊 The Reynolds number ✅ is the ratio ∇·u → turbulence 🚀💧\nsecond line 🎯\n"
	want := StripEmoji(in)

	var f Filter
	var got strings.Builder
	for i := 0; i < len(in); i++ {
		got.WriteString(f.Write(in[i : i+1]))
	}
	got.WriteString(f.Flush())

	if got.String() != want {
		t.Errorf("byte-at-a-time Filter =\n %q\nwant\n %q", got.String(), want)
	}
}

func TestFilter_ChunksSplitMidEmoji(t *testing.T) {
	// 🚀 is U+1F680 = F0 9F 9A 80 in UTF-8. Split the chunk mid-character.
	raw := "before " + "🚀" + " after\n"
	want := StripEmoji(raw)

	rocket := []byte("🚀")
	chunks := []string{
		"before " + string(rocket[:1]),
		string(rocket[1:3]),
		string(rocket[3:]) + " after\n",
	}

	var f Filter
	var got strings.Builder
	for _, c := range chunks {
		got.WriteString(f.Write(c))
	}
	got.WriteString(f.Flush())

	if got.String() != want {
		t.Errorf("split-chunk Filter =\n %q\nwant\n %q", got.String(), want)
	}
}

func TestFilter_ZWJSplitAcrossChunks(t *testing.T) {
	family := "\U0001F468‍\U0001F469"
	raw := "family " + family + " photo\n"
	want := StripEmoji(raw)

	// Split right in the middle of the ZWJ joiner's bytes.
	zwj := []byte("‍")
	man := "\U0001F468"
	woman := "\U0001F469"
	chunks := []string{
		"family " + man + string(zwj[:1]),
		string(zwj[1:]) + woman + " photo\n",
	}

	var f Filter
	var got strings.Builder
	for _, c := range chunks {
		got.WriteString(f.Write(c))
	}
	got.WriteString(f.Flush())

	if got.String() != want {
		t.Errorf("ZWJ split Filter =\n %q\nwant\n %q", got.String(), want)
	}
}

// TestFilter_NoTrailingNewlineNeedsFlush used to assert that Write returned
// nothing at all until a '\n' arrived — that was the line-buffering bug
// itself (see TestFilter_IncrementalNoNewline), not a property to preserve.
// What must still hold without a trailing newline is that Flush eventually
// supplies whatever Write legitimately held back, so the total still equals
// whole-string StripEmoji.
func TestFilter_NoTrailingNewlineNeedsFlush(t *testing.T) {
	in := "no newline here 🎯 at all"
	want := StripEmoji(in)

	var f Filter
	got := f.Write(in)
	got += f.Flush()
	if got != want {
		t.Errorf("Filter result = %q, want %q", got, want)
	}
}

// TestFilter_IncrementalNoNewline is the regression test: a one-paragraph
// reply with no newline anywhere must still appear as it streams in, not
// only once the model stops generating. Fails against line-buffered code.
func TestFilter_IncrementalNoNewline(t *testing.T) {
	var f Filter
	got := f.Write("Viscosity is a measure")
	if got == "" {
		t.Fatal("Write with no newline returned nothing, want incremental output")
	}
	if !strings.Contains(got, "Viscosity is a measure") {
		t.Errorf("Write(%q) = %q, want it to contain the input", "Viscosity is a measure", got)
	}
}

// TestFilter_IncrementalAcrossWrites checks the same thing holds across
// several writes with no '\n' anywhere: nothing is held longer than
// necessary, and the concatenation still matches whole-string StripEmoji.
func TestFilter_IncrementalAcrossWrites(t *testing.T) {
	parts := []string{"Viscosity ", "is a measure ", "of a fluid's ", "resistance to flow"}
	in := strings.Join(parts, "")
	want := StripEmoji(in)

	var f Filter
	var got strings.Builder
	for _, p := range parts {
		got.WriteString(f.Write(p))
	}
	got.WriteString(f.Flush())
	if got.String() != want {
		t.Errorf("incremental Filter =\n %q\nwant\n %q", got.String(), want)
	}
}

// TestFilter_TrailingSpaceHeldNotEmittedEarly covers the ambiguous-run rule
// directly: a trailing space cannot be emitted until its fate is known
// (collapsed/dropped vs. passed through), which depends on what arrives
// next — more text (interior: pass through), or nothing more at all
// (Flush: trailing whitespace is never meaningful, so it is dropped).
func TestFilter_TrailingSpaceHeldNotEmittedEarly(t *testing.T) {
	t.Run("interior", func(t *testing.T) {
		var f Filter
		got := f.Write("a ")
		if strings.Contains(got, " ") {
			t.Errorf(`Write("a ") = %q, trailing space must not be emitted yet`, got)
		}
		got += f.Write("b")
		if got != "a b" {
			t.Errorf(`Write("a ") + Write("b") = %q, want "a b"`, got)
		}
	})
	t.Run("flush", func(t *testing.T) {
		var f Filter
		got := f.Write("a ")
		if strings.Contains(got, " ") {
			t.Errorf(`Write("a ") = %q, trailing space must not be emitted yet`, got)
		}
		if tail := f.Flush(); tail != "" {
			t.Errorf(`Flush() after Write("a ") = %q, want ""`, tail)
		}
	})
}

// TestFilter_EmojiAtEOLSplitAcrossWrites: the "drop a trailing emoji and
// the whitespace it was holding up" rule must still apply when the '\n'
// that resolves it arrives in a later Write call than the emoji did.
func TestFilter_EmojiAtEOLSplitAcrossWrites(t *testing.T) {
	want := StripEmoji("done 🎯\n")

	var f Filter
	got := f.Write("done 🎯")
	got += f.Write("\n")
	if got != want {
		t.Errorf("split EOL Filter = %q, want %q", got, want)
	}
}

func TestFilter_IdentityOnEmojiFreeInput(t *testing.T) {
	in := "plain  text\nwith  double  spaces\tand tabs\nand a trailing blank\n\n"
	var f Filter
	var got strings.Builder
	for _, part := range []string{in[:10], in[10:20], in[20:]} {
		got.WriteString(f.Write(part))
	}
	got.WriteString(f.Flush())
	if got.String() != in {
		t.Errorf("Filter(%q) = %q, want unchanged", in, got.String())
	}
}
