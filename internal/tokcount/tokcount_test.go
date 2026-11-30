package tokcount

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/myco-man/qwen-harness/internal/provider"
)

// longText is long enough to clear minExactChars, so Count takes the exact
// path rather than skipping straight to estimation.
const longText = "Explain the Navier-Stokes equations and what each term represents."

func countingFunc(n int, err error) (func(context.Context, string) (int, error), *int32) {
	var calls int32
	return func(ctx context.Context, text string) (int, error) {
		atomic.AddInt32(&calls, 1)
		return n, err
	}, &calls
}

func TestCountUsesExactPath(t *testing.T) {
	exact, calls := countingFunc(14, nil)
	c := New(exact, "", "test-model")

	got := c.Count(longText)
	if got != 14 {
		t.Errorf("Count = %d, want 14", got)
	}
	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times, want 1", *calls)
	}
	if !c.Exact() {
		t.Error("Exact() = false, want true after a successful exact count")
	}
	hits, misses, fallbacks := c.Stats()
	if hits != 0 || misses != 1 || fallbacks != 0 {
		t.Errorf("stats = %d/%d/%d, want 0/1/0", hits, misses, fallbacks)
	}
}

func TestCountFallsBackWhenExactIsNil(t *testing.T) {
	c := New(nil, "", "test-model")
	got := c.Count(longText)
	want := (len(longText) + 3) / 4
	if got != want {
		t.Errorf("Count = %d, want estimate %d", got, want)
	}
	if c.Exact() {
		t.Error("Exact() = true with a nil exact func")
	}
	_, _, fallbacks := c.Stats()
	if fallbacks != 1 {
		t.Errorf("fallbacks = %d, want 1", fallbacks)
	}
}

func TestCountFallsBackOnExactError(t *testing.T) {
	exact, calls := countingFunc(0, errors.New("backend unavailable"))
	c := New(exact, "", "test-model")

	got := c.Count(longText)
	want := (len(longText) + 3) / 4
	if got != want {
		t.Errorf("Count = %d, want estimate %d", got, want)
	}
	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times, want 1", *calls)
	}
	// A transient error does not permanently disable exact counting.
	if !c.Exact() {
		t.Error("Exact() = false after a single transient error, want true")
	}
}

// ErrNoTokenizer means the backend will never support this, so the fallback
// must stick: the exact func must not be called again.
func TestErrNoTokenizerCausesPermanentFallback(t *testing.T) {
	exact, calls := countingFunc(0, provider.ErrNoTokenizer)
	c := New(exact, "", "test-model")

	first := c.Count(longText)
	if atomic.LoadInt32(calls) != 1 {
		t.Fatalf("exact called %d times after first Count, want 1", *calls)
	}
	if c.Exact() {
		t.Error("Exact() = true after ErrNoTokenizer, want false")
	}

	second := c.Count(longText + " and some more text to keep it long enough to matter here.")
	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times after second Count, want still 1 (ErrNoTokenizer must stick)", *calls)
	}
	if first == 0 || second == 0 {
		t.Error("fallback estimate should never be zero for non-empty text")
	}
}

func TestCacheHitAvoidsSecondCall(t *testing.T) {
	exact, calls := countingFunc(14, nil)
	c := New(exact, "", "test-model")

	c.Count(longText)
	c.Count(longText)

	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times, want 1 (second Count should hit cache)", *calls)
	}
	hits, misses, _ := c.Stats()
	if hits != 1 || misses != 1 {
		t.Errorf("stats hits/misses = %d/%d, want 1/1", hits, misses)
	}
}

func TestCacheSurvivesRoundTripThroughDisk(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "tokcount.json")

	exact, calls := countingFunc(14, nil)
	c1 := New(exact, cachePath, "test-model")
	c1.Count(longText)
	if err := c1.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	exact2, calls2 := countingFunc(999, nil) // must never be called
	c2 := New(exact2, cachePath, "test-model")
	got := c2.Count(longText)
	if got != 14 {
		t.Errorf("Count after reload = %d, want 14 (from disk cache)", got)
	}
	if atomic.LoadInt32(calls2) != 0 {
		t.Errorf("exact called %d times after reload, want 0", *calls2)
	}
	_ = calls
}

func TestCorruptCacheFileDegradesToEmpty(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "tokcount.json")
	if err := os.WriteFile(cachePath, []byte("{not valid json"), 0o644); err != nil {
		t.Fatal(err)
	}

	exact, calls := countingFunc(14, nil)
	c := New(exact, cachePath, "test-model")
	got := c.Count(longText)
	if got != 14 {
		t.Errorf("Count = %d, want 14", got)
	}
	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times, want 1 (corrupt cache must not panic or wedge)", *calls)
	}
}

func TestMissingCacheFileDegradesToEmpty(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "does-not-exist.json")

	exact, calls := countingFunc(14, nil)
	c := New(exact, cachePath, "test-model")
	got := c.Count(longText)
	if got != 14 {
		t.Errorf("Count = %d, want 14", got)
	}
	if atomic.LoadInt32(calls) != 1 {
		t.Errorf("exact called %d times, want 1", *calls)
	}
}

// Two models' counts must never collide under the same cache file: the
// tokenizer is different, so a shared count would be silently wrong.
func TestNamespacingKeepsModelsSeparate(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "tokcount.json")

	exactA, _ := countingFunc(14, nil)
	cA := New(exactA, cachePath, "model-a")
	cA.Count(longText)
	if err := cA.Save(); err != nil {
		t.Fatal(err)
	}

	exactB, callsB := countingFunc(99, nil)
	cB := New(exactB, cachePath, "model-b")
	got := cB.Count(longText)
	if got != 99 {
		t.Errorf("Count for model-b = %d, want 99 (must not reuse model-a's cached count)", got)
	}
	if atomic.LoadInt32(callsB) != 1 {
		t.Errorf("exact called %d times for model-b, want 1", *callsB)
	}

	// Reload model-a fresh and confirm its entry is still there, untouched
	// by model-b's write.
	exactA2, callsA2 := countingFunc(-1, nil) // must not be called: cache hit
	cA2 := New(exactA2, cachePath, "model-a")
	gotA := cA2.Count(longText)
	if gotA != 14 {
		t.Errorf("Count for model-a after reload = %d, want 14", gotA)
	}
	if atomic.LoadInt32(callsA2) != 0 {
		t.Error("model-a's cache entry was clobbered by model-b's save")
	}

	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk map[string]int
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	for k := range onDisk {
		if !strings.HasPrefix(k, "model-a:") && !strings.HasPrefix(k, "model-b:") {
			t.Errorf("unexpected cache key %q", k)
		}
	}
}

func TestShortStringsSkipExactCounting(t *testing.T) {
	exact, calls := countingFunc(999, nil)
	c := New(exact, "", "test-model")

	got := c.Count("hi")
	want := (len("hi") + 3) / 4
	if got != want {
		t.Errorf("Count(%q) = %d, want estimate %d", "hi", got, want)
	}
	if atomic.LoadInt32(calls) != 0 {
		t.Error("exact called for a short string; short strings should skip the round trip")
	}
}

func TestConcurrentCountIsRaceFree(t *testing.T) {
	exact, _ := countingFunc(14, nil)
	c := New(exact, "", "test-model")

	var wg sync.WaitGroup
	texts := []string{longText, longText + "x", longText + "y", "short", strings.Repeat("z", 100)}
	for i := 0; i < 50; i++ {
		wg.Add(1)
		text := texts[i%len(texts)]
		go func(s string) {
			defer wg.Done()
			c.Count(s)
		}(text)
	}
	wg.Wait()
	_, _, _ = c.Stats()
}
