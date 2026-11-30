package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/myco-man/qwen-harness/internal/term"
)

// cmdFind locates candidate refs by content, printing them in the `@path:line`
// form the rest of the harness consumes.
//
// This exists because grounding was entirely manual: refs work beautifully
// once you know which file to point at, and offer nothing when you do not.
// The roadmap's own non-goals said "refs plus grep first" and only the refs
// half was ever built.
//
// It deliberately does NOT send anything to a model. Deciding which file is
// relevant from a list of matches is a judgement the user makes in a second
// and a 4B makes badly — and a wrong guess here poisons the grounding that
// everything else depends on.
func cmdFind(args []string) error {
	fs_ := flag.NewFlagSet("find", flag.ContinueOnError)
	ignoreCase := fs_.Bool("i", false, "case-insensitive match")
	maxHits := fs_.Int("n", 20, "stop after this many matches")
	context := fs_.Int("context", 0, "lines of context to suggest around each hit")
	globPat := fs_.String("glob", "", "only search paths matching this glob (e.g. '*.ts')")
	literal := fs_.Bool("F", false, "treat the pattern as a literal string, not a regex")
	if err := fs_.Parse(args); err != nil {
		return err
	}
	if fs_.NArg() == 0 {
		return errors.New("usage: qh find [flags] <pattern> [dir]")
	}

	pattern := fs_.Arg(0)
	if *literal {
		pattern = regexp.QuoteMeta(pattern)
	}
	if *ignoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return fmt.Errorf("bad pattern: %w", err)
	}

	root := "."
	if fs_.NArg() > 1 {
		root = fs_.Arg(1)
	}

	hits, scanned, err := searchTree(root, re, *globPat, *maxHits)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		fmt.Fprintf(os.Stderr, "no matches in %d files\n", scanned)
		return nil
	}

	for _, h := range hits {
		label := fmt.Sprintf("@%s:%d", h.Path, h.Line)
		if *context > 0 {
			lo := h.Line - *context
			if lo < 1 {
				lo = 1
			}
			label = fmt.Sprintf("@%s:%d-%d", h.Path, lo, h.Line+*context)
		}
		// The path is a clickable OSC-8 link under Kitty, so a match can be
		// opened in $EDITOR as well as pasted into a prompt.
		abs, _ := filepath.Abs(h.Path)
		fmt.Printf("%s\n", term.FileLink(os.Stdout, abs, label, h.Line))
		fmt.Println(term.Dim(os.Stdout, "    "+strings.TrimSpace(h.Text)))
	}

	fmt.Fprintln(os.Stderr, term.Dim(os.Stderr, fmt.Sprintf(
		"%d match%s in %d files — paste a ref into a question, e.g. qh \"what does %s do\"",
		len(hits), pluralES(len(hits)), scanned,
		fmt.Sprintf("@%s:%d", hits[0].Path, hits[0].Line))))
	return nil
}

type hit struct {
	Path string
	Line int
	Text string
}

// skipDirs are never worth searching and would otherwise dominate the results.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, "target": true, "__pycache__": true,
	".venv": true, "venv": true, ".cache": true,
}

// maxFileBytes skips anything too large to be source. Generated data files are
// the common case — a generated data file can be hundreds of KB — and matching
// inside them produces refs no one can use.
const maxFileBytes = 512 << 10

func searchTree(root string, re *regexp.Regexp, glob string, limit int) ([]hit, int, error) {
	var hits []hit
	scanned := 0

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable directory is not a reason to stop
		}
		if d.IsDir() {
			if skipDirs[d.Name()] || (strings.HasPrefix(d.Name(), ".") && d.Name() != "." && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if len(hits) >= limit {
			return filepath.SkipAll
		}
		if glob != "" {
			if ok, _ := filepath.Match(glob, d.Name()); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxFileBytes || info.Size() == 0 {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		scanned++

		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		if root != "." {
			rel = filepath.Join(root, rel)
		}

		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for n := 1; sc.Scan(); n++ {
			line := sc.Text()
			// A NUL means binary; stop rather than emitting noise.
			if strings.IndexByte(line, 0) >= 0 {
				return nil
			}
			if re.MatchString(line) {
				hits = append(hits, hit{Path: rel, Line: n, Text: line})
				if len(hits) >= limit {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, scanned, err
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Path != hits[j].Path {
			return hits[i].Path < hits[j].Path
		}
		return hits[i].Line < hits[j].Line
	})
	return hits, scanned, nil
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}
