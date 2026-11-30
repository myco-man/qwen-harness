package ref

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Render turns a resolved ref into the block the model sees.
//
// The header repeats the ref exactly as the user wrote it, so the model can
// answer "in derive.ts:40-90 ..." using the same coordinates the user is
// looking at. Line numbers are included for the same reason: without them a
// model asked about a slice will cite line 3 of the slice, not of the file.
func Render(res Resolved) string {
	var b strings.Builder

	span := res.Ref.Span()
	fmt.Fprintf(&b, "@%s%s", res.Display, span)
	if span != "" {
		fmt.Fprintf(&b, " (lines %s of %d", spanLabel(res), res.Lines)
	} else {
		fmt.Fprintf(&b, " (%d lines", res.Lines)
	}
	// The content hash is printed so a model producing an edit can echo it
	// back as a patch's base_sha256. internal/patch already refuses a patch
	// whose base hash does not match the file, but nothing was filling that
	// field in, so the guard never fired — and the hash was being computed
	// here for free and thrown away.
	if res.SHA256 != "" {
		fmt.Fprintf(&b, ", sha %s", res.SHA256[:12])
	}
	b.WriteString(")")
	b.WriteString("\n```")
	b.WriteString(lang(res.Display))
	b.WriteString("\n")

	start := res.Ref.Start
	if start == 0 {
		start = 1
	}
	width := len(fmt.Sprint(start + strings.Count(res.Content, "\n")))
	for i, line := range strings.Split(res.Content, "\n") {
		fmt.Fprintf(&b, "%*d | %s\n", width, start+i, line)
	}
	b.WriteString("```")
	return b.String()
}

// RenderAll joins blocks for every resolved ref.
func RenderAll(all []Resolved) []string {
	out := make([]string, 0, len(all))
	for _, res := range all {
		out = append(out, Render(res))
	}
	return out
}

func spanLabel(res Resolved) string {
	start := res.Ref.Start
	end := res.Ref.End
	if end == 0 || end > res.Lines {
		end = res.Lines
	}
	if start == end {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d-%d", start, end)
}

// lang guesses a fence language. Wrong guesses are harmless; a missing one
// costs the model a hint it would otherwise use.
func lang(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "ts"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "js"
	case ".jsx":
		return "jsx"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".sh", ".bash":
		return "bash"
	case ".json":
		return "json"
	case ".toml":
		return "toml"
	case ".yaml", ".yml":
		return "yaml"
	case ".md", ".markdown":
		return "markdown"
	case ".html":
		return "html"
	case ".css":
		return "css"
	case ".sql":
		return "sql"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".hpp":
		return "cpp"
	case ".java":
		return "java"
	case ".rb":
		return "ruby"
	case ".lua":
		return "lua"
	case ".nix":
		return "nix"
	}
	switch strings.ToLower(filepath.Base(path)) {
	case "dockerfile":
		return "dockerfile"
	case "makefile":
		return "makefile"
	}
	return ""
}

// EstimateTokens is a deliberately crude chars/4 heuristic. It exists to warn
// about a prompt that will not fit, not to budget precisely — real counting
// needs the model's tokenizer, which arrives with phase 2's assembler.
func EstimateTokens(s string) int { return (len(s) + 3) / 4 }
