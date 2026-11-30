package main

import "strings"

// Slash commands are parsed separately from their execution so the parsing is
// testable without a terminal or a backend.

type slashCmd struct {
	Name string
	Arg  string // everything after the command word, trimmed
}

// slashHelp lists the commands and what they do, in the order shown by /help.
var slashHelp = [][2]string{
	{"/help", "this list"},
	{"/new [title]", "start a session and make it active"},
	{"/resume <id|latest>", "switch to an existing session"},
	{"/list", "list sessions"},
	{"/end", "leave the session; asks become one-shot"},
	{"/edit", "open the transcript in $EDITOR, then reload it"},
	{"/redo", "re-send the last question, re-reading any @refs"},
	{"/refs <text>", "show what @refs resolve to without sending"},
	{"/pin <text>", "add to the pinned section, always sent"},
	{"/profile [name]", "show or switch profile"},
	{"/verbs", "list task templates"},
	{"/clear", "clear the visible transcript (the file is untouched)"},
	{"/quit", "leave (also ctrl-d on an empty line)"},
}

// parseSlash splits a line into a command and its argument. It returns ok
// false when the line is not a slash command at all.
//
// A bare "/" is not a command: it is far more likely the start of a path the
// user is typing than a mistake worth erroring on.
func parseSlash(line string) (slashCmd, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "/") || line == "/" {
		return slashCmd{}, false
	}
	// A line beginning with a path like /home/... is not a command either.
	// Commands have no slashes after the first.
	word, rest, _ := strings.Cut(line, " ")
	if strings.Contains(word[1:], "/") {
		return slashCmd{}, false
	}
	return slashCmd{Name: word, Arg: strings.TrimSpace(rest)}, true
}

// completeSlash returns the single command matching a prefix, for Tab. It
// returns "" when the prefix is ambiguous or matches nothing, because silently
// picking one of several would be worse than doing nothing.
func completeSlash(prefix string) string {
	if !strings.HasPrefix(prefix, "/") {
		return ""
	}
	var match string
	for _, h := range slashHelp {
		name, _, _ := strings.Cut(h[0], " ")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if match != "" {
			return "" // ambiguous
		}
		match = name
	}
	return match
}

// knownSlash reports whether name is a command, used to tell a typo'd command
// from a question that happens to start with a slash.
func knownSlash(name string) bool {
	for _, h := range slashHelp {
		n, _, _ := strings.Cut(h[0], " ")
		if n == name {
			return true
		}
	}
	return false
}

func slashHelpText() string {
	var b strings.Builder
	b.WriteString("commands:\n")
	for _, h := range slashHelp {
		b.WriteString("  ")
		b.WriteString(h[0])
		for i := len(h[0]); i < 22; i++ {
			b.WriteByte(' ')
		}
		b.WriteString(h[1])
		b.WriteByte('\n')
	}
	b.WriteString("\nkeys:\n")
	for _, k := range [][2]string{
		{"enter", "send"},
		{"\\ then enter", "continue on a new line"},
		{"ctrl-j, alt-enter", "new line"},
		{"ctrl-c", "stop a generation, or clear the input"},
		{"ctrl-d", "quit on an empty line"},
		{"up / down", "history, or move within a multi-line buffer"},
		{"pgup / pgdn", "scroll the transcript"},
		{"ctrl-a/e/k/u/w/y", "line editing"},
		{"tab", "complete a slash command"},
	} {
		b.WriteString("  ")
		b.WriteString(k[0])
		for i := len(k[0]); i < 22; i++ {
			b.WriteByte(' ')
		}
		b.WriteString(k[1])
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}
