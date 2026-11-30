package ref

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultMaxBytes caps how much of one file a single ref may inline.
//
// Oversized refs are an error, never a silent truncation: a model handed the
// first 256 KB of a 400 KB file and no warning will answer confidently about
// code it never saw.
const DefaultMaxBytes int64 = 256 << 10

// Resolved is a ref plus the content read for it right now. It is produced per
// call and never persisted.
type Resolved struct {
	Ref     Ref
	AbsPath string
	Display string // relative to Root when that is shorter
	Content string
	Lines   int    // total lines in the file, not in the slice
	SHA256  string // of the whole file, so identity is range-independent
	Size    int64
	ModTime time.Time

	Git   *GitProv
	Stale *Staleness
}

// GitProv records git provenance, which is how a ref stays recoverable
// without the harness storing a byte. If Recoverable, the exact content can be
// retrieved later with `git cat-file blob <Blob>` even after the file changes.
type GitProv struct {
	Blob        string
	Commit      string
	Recoverable bool
}

type Resolver struct {
	Root     string // usually the working directory
	MaxBytes int64
	Journal  *Journal
	NoGit    bool
}

// Resolve reads every ref, deduplicating by file-and-range so the same region
// mentioned three times is inlined once. Errors are returned per ref: one
// unreadable file must not sink the rest of the prompt.
func (r *Resolver) Resolve(refs []Ref) ([]Resolved, []error) {
	maxBytes := r.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}

	type slot struct {
		res *Resolved
		err error
	}
	slots := make([]slot, len(refs))
	seen := map[string]bool{}
	var wg sync.WaitGroup

	for i, ref := range refs {
		abs, err := r.abs(ref.Path)
		if err != nil {
			slots[i].err = fmt.Errorf("%s: %w", ref.Raw, err)
			continue
		}
		if key := ref.key(abs); seen[key] {
			continue // duplicate: resolved once already
		} else {
			seen[key] = true
		}

		wg.Add(1)
		go func(i int, ref Ref, abs string) {
			defer wg.Done()
			res, err := r.one(ref, abs, maxBytes)
			if err != nil {
				slots[i].err = fmt.Errorf("%s: %w", ref.Raw, err)
				return
			}
			slots[i].res = res
		}(i, ref, abs)
	}
	wg.Wait()

	var out []Resolved
	var errs []error
	for _, s := range slots {
		switch {
		case s.err != nil:
			errs = append(errs, s.err)
		case s.res != nil:
			out = append(out, *s.res)
		}
	}
	return out, errs
}

func (r *Resolver) abs(path string) (string, error) {
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	root := r.Root
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		root = wd
	}
	return filepath.Join(root, path), nil
}

func (r *Resolver) one(ref Ref, abs string, maxBytes int64) (*Resolved, error) {
	if err := ref.Valid(); err != nil {
		return nil, err
	}

	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no such file")
		}
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("is a directory")
	}

	// A whole-file ref over the cap is rejected before reading, so pointing at
	// a huge generated file costs nothing.
	if ref.Start == 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("%s exceeds the %s limit; add a line range (%s:1-200) or raise -max-ref-bytes",
			humanBytes(info.Size()), humanBytes(maxBytes), ref.Path)
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	// NUL means binary. Inlining it wastes context and can derail tokenizers.
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("looks binary (contains NUL)")
	}

	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])

	lines := strings.Split(string(data), "\n")
	// A trailing newline yields a final empty element that is not a line.
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	content, err := slice(lines, ref)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > maxBytes {
		return nil, fmt.Errorf("selected range is %s, over the %s limit",
			humanBytes(int64(len(content))), humanBytes(maxBytes))
	}

	res := &Resolved{
		Ref:     ref,
		AbsPath: abs,
		Display: r.display(abs),
		Content: content,
		Lines:   len(lines),
		SHA256:  sha,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Stale:   r.Journal.Check(abs, sha),
	}
	if !r.NoGit {
		res.Git = gitProv(abs)
	}
	r.Journal.Record(abs, sha, info.Size(), info.ModTime())
	return res, nil
}

// slice extracts the referenced lines. A start past EOF is an error, because a
// silently empty ref is worse than a message: the model would answer about
// nothing and sound just as sure.
func slice(lines []string, ref Ref) (string, error) {
	if ref.Start == 0 {
		return strings.Join(lines, "\n"), nil
	}
	if ref.Start > len(lines) {
		return "", fmt.Errorf("line %d is past EOF (file has %d lines)", ref.Start, len(lines))
	}
	end := ref.End
	if end == 0 || end > len(lines) {
		end = len(lines) // :N- to EOF, and clamp an overlong range
	}
	return strings.Join(lines[ref.Start-1:end], "\n"), nil
}

func (r *Resolver) display(abs string) string {
	root := r.Root
	if root == "" {
		if wd, err := os.Getwd(); err == nil {
			root = wd
		}
	}
	if root == "" {
		return abs
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return abs
	}
	return rel
}

// gitProv asks git whether this content is already stored in the object
// database. We never copy the bytes; if git has them, the ref stays
// reconstructible after the file changes, which is what buys back the
// reproducibility the no-storage rule costs.
func gitProv(abs string) *GitProv {
	dir := filepath.Dir(abs)

	top, err := gitOut(dir, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return nil
	}

	blob, err := gitOut(dir, "hash-object", "--", abs)
	if err != nil || blob == "" {
		return nil
	}
	p := &GitProv{Blob: blob}
	p.Commit, _ = gitOut(dir, "rev-parse", "--short", "HEAD")

	// cat-file -e exits nonzero when the object is absent, which is exactly
	// the uncommitted case.
	if err := exec.Command("git", "-C", dir, "cat-file", "-e", blob+"^{blob}").Run(); err == nil {
		p.Recoverable = true
	}
	return p
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Stderr = nil
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
