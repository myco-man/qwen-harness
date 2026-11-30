package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/myco-man/qwen-harness/internal/profile"
	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/tokcount"
)

// tokenCachePath holds counts keyed by content hash. It is a cache in the
// strict sense — deleting it costs one re-tokenisation per turn and nothing
// else.
func tokenCachePath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "qh", "tokens.json")
}

// countNamespace keeps one model's token counts from being served to another.
//
// It is derived from the profile rather than probed from the backend, to keep
// startup free of an extra round trip. The gap that leaves: swapping the model
// file behind an unchanged base_url and model name reuses the previous model's
// counts, since nothing in the namespace changed. Backends disagree enough
// about tokenisation for that to matter, so the fix when it bites is to delete
// the cache — a changed namespace is merely a cold cache, never a wrong one.
func countNamespace(p profile.Profile) string {
	return p.Model + "@" + p.BaseURL
}

// newCounter builds the token counter used to enforce context budgets:
// the backend's own tokenizer when it has one, the chars/4 estimate otherwise.
//
// Exact counting matters because the estimate is wrong in both directions
// depending on content — prose runs over four characters per token, markdown
// and LaTeX under — so it cannot be corrected with a safety margin. A measured
// session overflowed its 6144-token budget by 604 tokens while the estimate
// still read 3 tokens under.
//
// The returned func persists the cache and should be deferred by the caller.
func newCounter(p profile.Profile, prov provider.Provider) (*tokcount.Counter, func()) {
	var exact func(context.Context, string) (int, error)
	if t, ok := prov.(provider.Tokenizer); ok {
		exact = t.CountTokens
	}

	c := tokcount.New(exact, tokenCachePath(), countNamespace(p))
	return c, func() {
		if err := c.Save(); err != nil {
			fmt.Fprintf(os.Stderr, "qh: could not save token cache: %v\n", err)
		}
	}
}
