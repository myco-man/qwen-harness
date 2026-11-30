package main

import (
	"testing"

	"github.com/myco-man/qwen-harness/internal/provider"
	"github.com/myco-man/qwen-harness/internal/tui"
)

// The displayed conversation IS the conversation. Deriving the request from the
// session instead meant a sessionless REPL showed several exchanges on screen
// and sent only the latest question, so the model could not recall something
// agreed two turns earlier.
func TestConversationTurnsSendsTheWholeVisibleHistory(t *testing.T) {
	a := &app{entries: []tui.Entry{
		{Role: tui.RoleNotice, Text: "No session — kept in memory"},
		{Role: tui.RoleUser, Text: "call me Captain"},
		{Role: tui.RoleAssistant, Text: "Yes, I'll call you Captain."},
		{Role: tui.RoleUser, Text: "what is my title?"},
	}}

	turns := a.conversationTurns()
	if len(turns) != 3 {
		t.Fatalf("got %d turns, want 3 (the notice excluded): %+v", len(turns), turns)
	}
	if turns[0].Role != provider.RoleUser || turns[0].Text != "call me Captain" {
		t.Errorf("turn 0 = %+v; the earliest exchange must survive", turns[0])
	}
	if turns[1].Role != provider.RoleAssistant {
		t.Errorf("turn 1 role = %q, want assistant", turns[1].Role)
	}
	if turns[2].Text != "what is my title?" {
		t.Errorf("turn 2 = %q, want the current question last", turns[2].Text)
	}
}

// Notices are the harness talking to the user, not part of the conversation.
func TestConversationTurnsExcludesNotices(t *testing.T) {
	a := &app{entries: []tui.Entry{
		{Role: tui.RoleUser, Text: "q"},
		{Role: tui.RoleNotice, Text: "dropped 2 oldest turns to fit the budget"},
		{Role: tui.RoleNotice, Text: "file changed on disk"},
		{Role: tui.RoleAssistant, Text: "a"},
	}}
	for _, turn := range a.conversationTurns() {
		if turn.Text == "file changed on disk" || turn.Text == "dropped 2 oldest turns to fit the budget" {
			t.Errorf("a harness notice reached the model as conversation: %q", turn.Text)
		}
	}
	if n := len(a.conversationTurns()); n != 2 {
		t.Errorf("got %d turns, want 2", n)
	}
}

// An in-flight answer occupies an empty placeholder entry until its first
// token arrives; sending that as a turn would hand the model a blank reply
// attributed to itself.
func TestConversationTurnsSkipsTheStreamingPlaceholder(t *testing.T) {
	a := &app{entries: []tui.Entry{
		{Role: tui.RoleUser, Text: "question"},
		{Role: tui.RoleAssistant, Text: ""},
	}}
	turns := a.conversationTurns()
	if len(turns) != 1 {
		t.Fatalf("got %d turns, want 1: %+v", len(turns), turns)
	}
	if turns[0].Text != "question" {
		t.Errorf("turn = %q", turns[0].Text)
	}
}

func TestConversationTurnsEmpty(t *testing.T) {
	a := &app{}
	if n := len(a.conversationTurns()); n != 0 {
		t.Errorf("got %d turns from an empty transcript", n)
	}
}
