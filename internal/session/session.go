// Package session stores conversations as hand-editable markdown.
//
// The transcript file is the SOURCE OF TRUTH. Nothing is cached about a
// session that the file does not say, which is what makes `qh edit` followed
// by `qh redo` work: you repair context in $EDITOR instead of arguing with a
// small model in-band, and the next send reads your repair.
//
// Transcripts hold no file content — only @ref pointers, resolved fresh at
// send time. A 50-turn session about a 400 KB file is still a few KB.
package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/myco-man/qwen-harness/internal/provider"
)

// ErrConcurrentWrite reports that the transcript changed on disk after it was
// loaded, so saving would discard another process's turns.
var ErrConcurrentWrite = errors.New("transcript changed on disk since it was loaded")

type Turn struct {
	Role provider.Role
	Text string
}

type Session struct {
	ID      string
	Path    string
	Title   string
	Profile string
	Created time.Time

	// System overrides the profile's system prompt when non-empty.
	System string
	// Pinned is prose that is always sent, outside the evictable turn
	// history. It may contain refs.
	Pinned string
	Turns  []Turn

	// loadedModTime and loadedSize snapshot the transcript file as Parse saw
	// it, so Save can detect a second writer. Zero value means "not loaded
	// from disk" (e.g. a Session built in a test or by New), which must skip
	// the check rather than false-positive on every in-memory session.
	loadedModTime time.Time
	loadedSize    int64
}

// Dir is where transcripts live. Data, not cache: losing these loses work.
func Dir() string {
	if d := os.Getenv("QH_SESSION_DIR"); d != "" {
		return d
	}
	base, err := os.UserHomeDir()
	if err != nil {
		return ".qh/sessions"
	}
	return filepath.Join(base, ".local", "share", "qh", "sessions")
}

// SidecarPath is the per-session ref journal: a regenerable cache sitting
// beside the transcript. Deleting it costs staleness detection, nothing else.
func (s *Session) SidecarPath() string {
	return strings.TrimSuffix(s.Path, ".md") + ".refs.json"
}

var slugUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// Slug makes a filesystem- and tab-completion-friendly name fragment.
func Slug(s string) string {
	s = slugUnsafe.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

// New creates a transcript on disk. The date prefix makes `ls` and tab
// completion chronological for free.
func New(title, profileName string) (*Session, error) {
	now := time.Now()
	slug := Slug(title)
	if slug == "" {
		slug = "session"
	}

	dir := Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}

	base := now.Format("2006-01-02") + "-" + slug
	id := base
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, id+".md")); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%d", base, i)
	}

	s := &Session{
		ID:      id,
		Path:    filepath.Join(dir, id+".md"),
		Title:   title,
		Profile: profileName,
		Created: now,
	}
	return s, s.Save()
}

// Open loads a session by id or by path.
func Open(idOrPath string) (*Session, error) {
	path := idOrPath
	if !strings.HasSuffix(path, ".md") {
		path = filepath.Join(Dir(), idOrPath+".md")
	}
	return Parse(path)
}

// Append adds a turn in memory. Call Save to persist.
func (s *Session) Append(role provider.Role, text string) {
	s.Turns = append(s.Turns, Turn{Role: role, Text: strings.TrimSpace(text)})
}

// TruncateForRedo drops trailing assistant turns so the last user turn can be
// re-sent. It returns how many were removed.
//
// Hand-edits to the transcript are picked up automatically, because the file
// was re-parsed on load: redo re-sends whatever the file now says.
func (s *Session) TruncateForRedo() int {
	n := 0
	for len(s.Turns) > 0 && s.Turns[len(s.Turns)-1].Role == provider.RoleAssistant {
		s.Turns = s.Turns[:len(s.Turns)-1]
		n++
	}
	return n
}

// LastUser returns the most recent user turn, which is the one whose refs get
// resolved on a send.
func (s *Session) LastUser() (Turn, bool) {
	for i := len(s.Turns) - 1; i >= 0; i-- {
		if s.Turns[i].Role == provider.RoleUser {
			return s.Turns[i], true
		}
	}
	return Turn{}, false
}

// Info is the cheap summary `qh list` needs, without parsing whole bodies.
type Info struct {
	ID       string
	Title    string
	Profile  string
	Turns    int
	Modified time.Time
	// Damaged reports whether Problems() found anything, so a listing can
	// flag a corrupted session without the caller re-parsing it.
	Damaged bool
}

// List enumerates sessions, newest first.
func List() ([]Info, error) {
	entries, err := os.ReadDir(Dir())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var out []Info
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".md" {
			continue
		}
		path := filepath.Join(Dir(), name)
		s, err := Parse(path)
		if err != nil {
			continue // a broken transcript must not break the listing
		}
		info := Info{
			ID:      strings.TrimSuffix(name, ".md"),
			Title:   s.Title,
			Profile: s.Profile,
			Turns:   len(s.Turns),
			Damaged: s.Problems() != nil,
		}
		if st, err := e.Info(); err == nil {
			info.Modified = st.ModTime()
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.After(out[j].Modified) })
	return out, nil
}

// currentPath points at the active session id.
func currentPath() string {
	return filepath.Join(filepath.Dir(Dir()), "current")
}

// SetCurrent marks a session active for bare `qh ask`.
func SetCurrent(id string) error {
	p := currentPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(id+"\n"), 0o644)
}

// ClearCurrent ends the active session, returning qh ask to one-shot mode.
func ClearCurrent() error {
	err := os.Remove(currentPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// Current returns the active session id, or "" when there is none.
// QH_SESSION overrides the stored pointer for one command.
func Current() string {
	if v := os.Getenv("QH_SESSION"); v != "" {
		return v
	}
	data, err := os.ReadFile(currentPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Latest returns the most recently modified session id.
func Latest() (string, error) {
	list, err := List()
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", fmt.Errorf("no sessions yet")
	}
	return list[0].ID, nil
}
