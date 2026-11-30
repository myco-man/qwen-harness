package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseServer serves the given raw SSE body and records the decoded request.
func sseServer(t *testing.T, body string, got *chatRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got != nil {
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, got); err != nil {
				t.Errorf("request body not valid JSON: %v", err)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, body)
	}))
}

func collect(t *testing.T, srv *httptest.Server, req Request) (text, reasoning string, usage *Usage) {
	t.Helper()
	var sb, rb strings.Builder
	p := NewOpenAI(srv.URL, "test-model", "")
	err := p.Stream(context.Background(), req, func(ev Event) error {
		sb.WriteString(ev.Text)
		rb.WriteString(ev.Reasoning)
		if ev.Done && ev.Usage != nil {
			usage = ev.Usage
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	return sb.String(), rb.String(), usage
}

func TestStreamSplitsReasoningFromText(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"let me "}}]}`,
		`data: {"choices":[{"delta":{"reasoning_content":"think"}}]}`,
		`data: {"choices":[{"delta":{"content":"Hello"}}]}`,
		`data: {"choices":[{"delta":{"content":", world"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],` +
			`"usage":{"prompt_tokens":42,"completion_tokens":7,` +
			`"prompt_tokens_details":{"cached_tokens":40}}}`,
		`data: [DONE]`,
		``,
	}, "\n\n")

	srv := sseServer(t, body, nil)
	defer srv.Close()

	text, reasoning, usage := collect(t, srv, Request{
		Turns: []Message{{Role: RoleUser, Content: "hi"}},
	})

	if text != "Hello, world" {
		t.Errorf("text = %q, want %q", text, "Hello, world")
	}
	if reasoning != "let me think" {
		t.Errorf("reasoning = %q, want %q", reasoning, "let me think")
	}
	if usage == nil {
		t.Fatal("usage not reported")
	}
	if usage.PromptTokens != 42 || usage.CompletionTokens != 7 {
		t.Errorf("tokens = %d/%d, want 42/7", usage.PromptTokens, usage.CompletionTokens)
	}
	if usage.CachedTokens != 40 {
		t.Errorf("cached = %d, want 40", usage.CachedTokens)
	}
}

// The reasoning channel is named `reasoning` by some servers and
// `reasoning_content` by others. Both must land on the same Event field.
func TestStreamAcceptsAlternateReasoningKey(t *testing.T) {
	body := `data: {"choices":[{"delta":{"reasoning":"hmm"}}]}` + "\n\n" +
		`data: [DONE]` + "\n\n"
	srv := sseServer(t, body, nil)
	defer srv.Close()

	_, reasoning, _ := collect(t, srv, Request{})
	if reasoning != "hmm" {
		t.Errorf("reasoning = %q, want %q", reasoning, "hmm")
	}
}

// A malformed chunk is a backend bug and must not discard the stream we
// already have, nor abort what follows.
func TestStreamSurvivesMalformedChunk(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"a"}}]}`,
		`data: {this is not json`,
		`: keepalive comment`,
		`event: ping`,
		`data: {"choices":[{"delta":{"content":"b"}}]}`,
		`data: [DONE]`,
		``,
	}, "\n\n")
	srv := sseServer(t, body, nil)
	defer srv.Close()

	text, _, _ := collect(t, srv, Request{})
	if text != "ab" {
		t.Errorf("text = %q, want %q", text, "ab")
	}
}

// The cacheable prefix is structural: System must serialize first, Turns in
// order after it. Phase 2's assembler depends on this.
func TestStreamPreservesSlotOrder(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{
		System: "sys",
		Turns: []Message{
			{Role: RoleUser, Content: "one"},
			{Role: RoleAssistant, Content: "two"},
			{Role: RoleUser, Content: "three"},
		},
	})

	want := []chatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "one"},
		{Role: "assistant", Content: "two"},
		{Role: "user", Content: "three"},
	}
	if len(got.Messages) != len(want) {
		t.Fatalf("got %d messages, want %d", len(got.Messages), len(want))
	}
	for i := range want {
		if got.Messages[i] != want[i] {
			t.Errorf("message %d = %+v, want %+v", i, got.Messages[i], want[i])
		}
	}
	if !got.Stream {
		t.Error("stream not requested")
	}
	if !got.CachePrompt {
		t.Error("cache_prompt not requested")
	}
}

// An empty System must not produce an empty system message, which some
// backends reject and which would poison the cache prefix.
func TestStreamOmitsEmptySystem(t *testing.T) {
	var got chatRequest
	srv := sseServer(t, "data: [DONE]\n\n", &got)
	defer srv.Close()

	collect(t, srv, Request{Turns: []Message{{Role: RoleUser, Content: "hi"}}})

	if len(got.Messages) != 1 {
		t.Fatalf("got %d messages, want 1: %+v", len(got.Messages), got.Messages)
	}
	if got.Messages[0].Role != "user" {
		t.Errorf("role = %q, want user", got.Messages[0].Role)
	}
}

// An HTTP error must surface the server's complaint, not a bare status.
func TestStreamSurfacesHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"model not found"}}`)
	}))
	defer srv.Close()

	p := NewOpenAI(srv.URL, "nope", "")
	err := p.Stream(context.Background(), Request{}, func(Event) error { return nil })
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if !strings.Contains(err.Error(), "model not found") {
		t.Errorf("error %q does not include the server message", err)
	}
}

// Cancellation must propagate, so Ctrl-C stops generation.
func TestStreamHonoursContextCancellation(t *testing.T) {
	srv := sseServer(t, `data: {"choices":[{"delta":{"content":"a"}}]}`+"\n\n", nil)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	p := NewOpenAI(srv.URL, "test-model", "")
	err := p.Stream(ctx, Request{}, func(ev Event) error {
		cancel()
		return ctx.Err()
	})
	if err == nil {
		t.Fatal("want error from cancelled callback, got nil")
	}
}
