// Package ref parses and resolves file references.
//
// A Ref is a pointer, never content. Nothing in this package stores file bytes
// anywhere durable: Resolve reads from disk on every call, and the journal
// keeps hashes only. That is the harness's load-bearing constraint — sessions
// must stay small and must auto-freshen as the underlying files change.
package ref

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Ref is a parsed pointer to a region of a file.
//
//	Start == 0 && End == 0   whole file
//	Start >  0 && End == 0   from Start to EOF
//	Start >  0 && End >  0   inclusive line range
//
// Lines are 1-based, matching every editor and every compiler error.
type Ref struct {
	Raw   string // exact source text, for diagnostics
	Path  string // as written: may be relative, may contain ~
	Start int
	End   int
}

// refPattern requires @ at a word boundary so foo@bar.com is not a ref.
// The leading group is a lookbehind substitute, Go's regexp having none.
var refPattern = regexp.MustCompile(`(^|[\s(\[{<'"` + "`" + `])@(?:"([^"]*)"|([^\s]+))`)

// rangePattern matches a trailing :N, :N-M or :N- suffix.
var rangePattern = regexp.MustCompile(`:(\d+)(?:-(\d*))?$`)

// trailingPunct is stripped from unquoted paths so "see @foo.go." and
// "@a.go, @b.go" behave the way anyone writing a sentence expects.
const trailingPunct = `.,;!?)]}>'"` + "`"

// Parse extracts every ref in s, in order of appearance. Text that merely
// contains @ is left alone. Quote a path to include spaces: @"my file.txt".
func Parse(s string) []Ref {
	var refs []Ref
	for _, m := range refPattern.FindAllStringSubmatch(s, -1) {
		lead, quoted, bare := m[1], m[2], m[3]

		if quoted != "" || (bare == "" && strings.Contains(m[0], `""`)) {
			// Quoted paths are taken verbatim; a range may still follow, but
			// only outside the quotes, which the pattern does not capture.
			// Keep it simple: quoted means whole file.
			if quoted == "" {
				continue
			}
			refs = append(refs, Ref{Raw: strings.TrimPrefix(m[0], lead), Path: quoted})
			continue
		}
		if bare == "" {
			continue
		}

		token := strings.TrimRight(bare, trailingPunct)
		if token == "" {
			continue
		}

		r := Ref{Raw: "@" + token, Path: token}
		if loc := rangePattern.FindStringSubmatch(token); loc != nil {
			start, err := strconv.Atoi(loc[1])
			if err == nil && start > 0 {
				r.Path = token[:len(token)-len(loc[0])]
				r.Start = start
				switch {
				case loc[2] == "" && strings.HasSuffix(loc[0], "-"):
					r.End = 0 // :N- means to EOF
				case loc[2] == "":
					r.End = start // :N means exactly line N
				default:
					if end, err := strconv.Atoi(loc[2]); err == nil {
						r.End = end
					}
				}
			}
		}
		if r.Path == "" {
			continue
		}
		refs = append(refs, r)
	}
	return refs
}

// Span renders the range the way it was written, for display.
func (r Ref) Span() string {
	switch {
	case r.Start == 0:
		return ""
	case r.End == 0:
		return fmt.Sprintf(":%d-", r.Start)
	case r.End == r.Start:
		return fmt.Sprintf(":%d", r.Start)
	default:
		return fmt.Sprintf(":%d-%d", r.Start, r.End)
	}
}

// key identifies a ref for deduplication: same file, same lines, one copy.
func (r Ref) key(abs string) string { return abs + r.Span() }

// Valid reports whether the range is coherent.
func (r Ref) Valid() error {
	if r.Start < 0 || r.End < 0 {
		return fmt.Errorf("negative line number")
	}
	if r.Start > 0 && r.End > 0 && r.End < r.Start {
		return fmt.Errorf("range %s ends before it starts", r.Span())
	}
	return nil
}
