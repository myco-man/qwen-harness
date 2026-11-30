package ref

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Journal remembers the hash of every file a ref has resolved, so a later
// resolve can tell you the file changed underneath you.
//
// It is a CACHE, never a source of truth. A missing or corrupt journal costs
// staleness detection and nothing else, so every failure path here degrades to
// an empty journal rather than an error the user has to care about. It stores
// hashes, never content.
type Journal struct {
	path string

	mu      sync.Mutex
	entries map[string]Entry
	dirty   bool
}

type Entry struct {
	SHA256   string    `json:"sha256"`
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"mod_time"`
	LastSeen time.Time `json:"last_seen"`
}

// Staleness reports that a file's content differs from what the journal last
// recorded for it.
type Staleness struct {
	PrevSHA  string
	LastSeen time.Time
	PrevSize int64
}

// LoadJournal reads the journal at path. It never fails: a nonexistent or
// unparseable file yields an empty journal, because this is a cache.
func LoadJournal(path string) *Journal {
	j := &Journal{path: path, entries: map[string]Entry{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return j
	}
	var entries map[string]Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return j // corrupt: discard and rebuild
	}
	j.entries = entries
	return j
}

// Check compares sha against what was last recorded for abs. It does not
// mutate; call Record to update.
func (j *Journal) Check(abs, sha string) *Staleness {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	prev, ok := j.entries[abs]
	if !ok || prev.SHA256 == sha {
		return nil
	}
	return &Staleness{PrevSHA: prev.SHA256, LastSeen: prev.LastSeen, PrevSize: prev.Size}
}

// Record stores the current hash for abs.
func (j *Journal) Record(abs, sha string, size int64, mod time.Time) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	j.entries[abs] = Entry{SHA256: sha, Size: size, ModTime: mod, LastSeen: time.Now()}
	j.dirty = true
}

// Save writes the journal if anything changed. A write failure is returned but
// is never fatal to the caller's real work.
func (j *Journal) Save() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	if !j.dirty || j.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(j.entries, "", "  ")
	if err != nil {
		return err
	}
	// Write-and-rename so an interrupted save cannot leave a half-written
	// journal that the next run would discard wholesale.
	tmp := j.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, j.path); err != nil {
		os.Remove(tmp)
		return err
	}
	j.dirty = false
	return nil
}

// Len reports how many files the journal tracks.
func (j *Journal) Len() int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.entries)
}

// Recorded returns the hash stored for abs, if any.
//
// This is what a patch is validated against: the content the model was
// actually shown, rather than whatever the file happens to say now. Check
// compares and reports staleness; Recorded just hands over the fact.
func (j *Journal) Recorded(abs string) (string, bool) {
	if j == nil {
		return "", false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	e, ok := j.entries[abs]
	return e.SHA256, ok
}
