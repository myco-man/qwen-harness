// Package tokcount counts tokens for budget enforcement: exact when the
// backend can do it, a chars/4 estimate otherwise, with the exact path cached
// so a transcript turn is only ever sent to the tokenizer once.
package tokcount

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/myco-man/qwen-harness/internal/provider"
)

// minExactChars is the point below which a round trip to the backend's
// tokenizer costs more (latency, a request) than the chars/4 estimate's
// error is worth correcting. Below it, Count estimates without asking.
const minExactChars = 24

// exactTimeout bounds a single tokenizer call. Counting backs a budget check
// on a path that can be as tight as a keystroke; it must never hang.
const exactTimeout = 5 * time.Second

// Counter counts tokens for budget enforcement. It prefers the backend's real
// tokenizer and falls back to a chars/4 estimate, so Count never fails.
type Counter struct {
	exact     func(context.Context, string) (int, error)
	cachePath string
	namespace string

	mu       sync.Mutex
	entries  map[string]int
	dirty    bool
	disabled bool // exact confirmed to have no tokenizer; permanent for this Counter

	hits, misses, fallbacks int
}

// New builds a Counter. exact may be nil, which forces estimation. cachePath
// may be "" to disable persistence.
//
// namespace is folded into every cache key. Token counts are tokenizer-
// specific: reusing another model's counts under the same key would be
// silently wrong, so the caller must name its model (or backend config)
// explicitly rather than this package guessing from, say, a URL.
func New(exact func(context.Context, string) (int, error), cachePath, namespace string) *Counter {
	c := &Counter{
		exact:     exact,
		cachePath: cachePath,
		namespace: namespace,
		entries:   map[string]int{},
	}
	if cachePath == "" {
		return c
	}
	// A cache: missing or corrupt degrades to empty, never an error the
	// caller has to handle.
	data, err := os.ReadFile(cachePath)
	if err != nil {
		return c
	}
	var onDisk map[string]int
	if err := json.Unmarshal(data, &onDisk); err != nil {
		return c
	}
	c.entries = onDisk
	return c
}

// Count returns the token count for text. It never returns an error: a
// counting failure degrades to the estimate rather than blocking a send.
func (c *Counter) Count(text string) int {
	if len(text) < minExactChars {
		c.mu.Lock()
		c.fallbacks++
		c.mu.Unlock()
		return estimate(text)
	}

	key := c.key(text)

	c.mu.Lock()
	if c.exact == nil || c.disabled {
		c.fallbacks++
		c.mu.Unlock()
		return estimate(text)
	}
	if n, ok := c.entries[key]; ok {
		c.hits++
		c.mu.Unlock()
		return n
	}
	c.mu.Unlock()

	// The network call happens outside the lock: it is the slow part, and
	// holding the mutex across it would serialize unrelated Count calls on a
	// concurrent caller.
	ctx, cancel := context.WithTimeout(context.Background(), exactTimeout)
	n, err := c.exact(ctx, text)
	cancel()

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		if errors.Is(err, provider.ErrNoTokenizer) {
			c.disabled = true
		}
		c.fallbacks++
		return estimate(text)
	}
	c.entries[key] = n
	c.dirty = true
	c.misses++
	return n
}

// Exact reports whether counts are coming from the real tokenizer. Callers
// show this to the user, because an approximate budget and an enforced one
// are different promises.
func (c *Counter) Exact() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exact != nil && !c.disabled
}

// Save persists the cache. Errors are the caller's to ignore.
func (c *Counter) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.dirty || c.cachePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(c.cachePath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c.entries, "", "  ")
	if err != nil {
		return err
	}
	// Write-and-rename so an interrupted save cannot leave a half-written
	// cache that the next run would discard wholesale.
	tmp := c.cachePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.cachePath); err != nil {
		os.Remove(tmp)
		return err
	}
	c.dirty = false
	return nil
}

// Stats reports cache hits, misses and fallbacks, for the timing line.
func (c *Counter) Stats() (hits, misses, fallbacks int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, c.fallbacks
}

// key namespaces by model so one cache file can hold several models' counts
// without collision, and a model swap can't silently serve stale numbers.
func (c *Counter) key(text string) string {
	sum := sha256.Sum256([]byte(text))
	return c.namespace + ":" + hex.EncodeToString(sum[:])
}

// estimate is the same chars/4 heuristic as internal/ref.EstimateTokens,
// duplicated rather than imported so tokcount's only internal dependency is
// provider's ErrNoTokenizer sentinel.
func estimate(s string) int { return (len(s) + 3) / 4 }
