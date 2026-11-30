package provider

import (
	"strings"
	"testing"
)

// Refs must land at the head of the FIRST user turn: inside the stable prefix
// so repeated questions about one file reuse the cache, and without emitting
// two consecutive user messages.
func TestRefsPrependToFirstUserTurn(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{
		System: "sys",
		Refs:   []string{"BLOCK_A", "BLOCK_B"},
		Turns:  []Message{{Role: RoleUser, Content: "the question"}},
	})

	if len(got.Messages) != 2 {
		t.Fatalf("got %d messages, want 2 (system + user): %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "system" {
		t.Fatalf("message 0 role = %q, want system", got.Messages[0].Role)
	}

	user := got.Messages[1]
	if user.Role != "user" {
		t.Fatalf("message 1 role = %q, want user", user.Role)
	}
	if !strings.HasPrefix(user.Content, "BLOCK_A") {
		t.Errorf("user content does not start with the first ref block:\n%s", user.Content)
	}
	if !strings.Contains(user.Content, "BLOCK_B") {
		t.Errorf("second ref block missing:\n%s", user.Content)
	}
	if !strings.HasSuffix(user.Content, "the question") {
		t.Errorf("question is not last — refs must precede it so it stays the volatile tail:\n%s", user.Content)
	}
	if strings.Index(user.Content, "BLOCK_A") > strings.Index(user.Content, "BLOCK_B") {
		t.Error("ref blocks are out of order")
	}
}

// With a multi-turn history, refs attach to the first user turn only, not to
// every one of them.
func TestRefsAttachOnlyOnce(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{
		Refs: []string{"BLOCK"},
		Turns: []Message{
			{Role: RoleUser, Content: "first"},
			{Role: RoleAssistant, Content: "answer"},
			{Role: RoleUser, Content: "second"},
		},
	})

	if n := strings.Count(concat(got.Messages), "BLOCK"); n != 1 {
		t.Errorf("ref block appears %d times, want 1", n)
	}
	if !strings.HasPrefix(got.Messages[0].Content, "BLOCK") {
		t.Errorf("ref block not on the first user turn: %q", got.Messages[0].Content)
	}
}

// A request carrying refs but no user turn must still be well formed.
func TestRefsOnlyRequestBecomesUserTurn(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{Refs: []string{"BLOCK"}})

	if len(got.Messages) != 1 {
		t.Fatalf("got %d messages, want 1: %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" {
		t.Errorf("role = %q, want user", got.Messages[0].Role)
	}
	if got.Messages[0].Content != "BLOCK" {
		t.Errorf("content = %q, want %q", got.Messages[0].Content, "BLOCK")
	}
}

// No refs must mean no change at all to the message the user wrote.
func TestNoRefsLeavesTurnUntouched(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{Turns: []Message{{Role: RoleUser, Content: "plain"}}})

	if got.Messages[0].Content != "plain" {
		t.Errorf("content = %q, want %q", got.Messages[0].Content, "plain")
	}
}

func concat(msgs []chatMessage) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Content)
	}
	return b.String()
}
