// Package profile loads backend + sampler configuration.
//
// Phase 0 uses JSON, not the TOML the roadmap specifies, to keep the spike
// dependency-free: a keybinding-invoked CLI wants a trivial build and a fast
// start. Revisit when phase 3 verbs make profiles rich enough that hand-editing
// JSON hurts.
package profile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Profile struct {
	Name string `json:"-"`

	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	APIKey  string `json:"api_key,omitempty"`

	System string `json:"system,omitempty"`

	Temperature float64  `json:"temperature"`
	TopP        float64  `json:"top_p,omitempty"`
	TopK        int      `json:"top_k,omitempty"`
	MinP        *float64 `json:"min_p,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`

	// ContextTokens is the backend's context window. It must match the
	// server's --ctx-size: too high and the backend silently truncates from
	// the front, dropping the system prompt the user is relying on.
	ContextTokens int `json:"context_tokens,omitempty"`

	// Seed fixes the sampler's RNG. Unset means the backend picks one per
	// request, which is right for interactive use and wrong for delegation:
	// a subtask handed to the model and then found to be wrong cannot be
	// re-run identically without this.
	Seed *int `json:"seed,omitempty"`

	// AllowEmoji disables the output emoji filter. Emoji are stripped by default:
	// the local models in use emit them constantly despite being told not to, and
	// a prompt instruction is a request rather than a guarantee.
	AllowEmoji bool `json:"allow_emoji,omitempty"`
}

// Default is what you get with no config file at all, so the spike runs the
// moment a backend is up.
func Default() Profile {
	return Profile{
		Name:          "default",
		BaseURL:       "http://127.0.0.1:8080/v1",
		Model:         "local",
		Temperature:   0.7,
		MinP:          floatp(0.05),
		MaxTokens:     2048,
		ContextTokens: 8192,
	}
}

// floatp is for defaults that must be distinguishable from an unset zero.
func floatp(f float64) *float64 { return &f }

func Dir() string {
	if d := os.Getenv("QH_CONFIG_DIR"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ".qh"
	}
	return filepath.Join(base, "qh")
}

// Load resolves a profile by name, then applies environment overrides. A
// missing named profile is an error; a missing "default" profile is not —
// it falls back to Default() so there is nothing to set up before first run.
func Load(name string) (Profile, error) {
	p := Default()
	path := filepath.Join(Dir(), "profiles", name+".json")

	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &p); err != nil {
			return p, fmt.Errorf("%s: %w", path, err)
		}
		p.Name = name
	case os.IsNotExist(err) && name == "default":
		// fine — use built-in defaults
	default:
		return p, fmt.Errorf("profile %q: %w", name, err)
	}

	// Env wins over file: lets you point at another backend for one command.
	if v := os.Getenv("QH_BASE_URL"); v != "" {
		p.BaseURL = v
	}
	if v := os.Getenv("QH_MODEL"); v != "" {
		p.Model = v
	}
	if v := os.Getenv("QH_API_KEY"); v != "" {
		p.APIKey = v
	}
	return p, nil
}

// List returns the names of profiles on disk, if any.
func List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(Dir(), "profiles"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); filepath.Ext(n) == ".json" {
			names = append(names, n[:len(n)-len(".json")])
		}
	}
	return names, nil
}
