package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OpenAI speaks the /v1/chat/completions dialect, which llama.cpp's server,
// Ollama, LM Studio and vLLM all implement. One adapter, four backends.
type OpenAI struct {
	BaseURL string // e.g. http://127.0.0.1:8080/v1
	Model   string
	APIKey  string // usually empty for local
	HTTP    *http.Client
}

func NewOpenAI(baseURL, model, apiKey string) *OpenAI {
	return &OpenAI{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Model:   model,
		APIKey:  apiKey,
		// No overall timeout: generation is slow and legitimately so.
		// Cancellation is the caller's job, via ctx.
		HTTP: &http.Client{Timeout: 0},
	}
}

func (o *OpenAI) Name() string { return "openai-compat" }

// Caps is a stub in phase 0. Phase 5 probes /props (llama.cpp) and /v1/models
// and records the result in the profile. Tokenizer is reported true
// optimistically: CountTokens itself returns ErrNoTokenizer on the backends
// that lack /tokenize, and that is the signal callers key fallback on.
func (o *OpenAI) Caps(context.Context) (Caps, error) {
	return Caps{JSONSchema: true, PromptCache: true, Tokenizer: true}, nil
}

// tokenizeOrigin derives the server root from BaseURL: llama.cpp exposes
// /tokenize at the root, not under /v1, so a BaseURL of .../v1 needs that
// last segment trimmed. Done with net/url rather than string surgery so a
// BaseURL with no /v1 segment, a trailing slash, or a non-default port all
// survive.
func tokenizeOrigin(baseURL string) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(u.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	u.Path = path
	return strings.TrimRight(u.String(), "/"), nil
}

type tokenizeRequest struct {
	Content string `json:"content"`
}

type tokenizeResponse struct {
	Tokens []int `json:"tokens"`
}

// CountTokens implements provider.Tokenizer against llama.cpp's /tokenize
// endpoint. A short timeout is enforced locally: counting backs a budget
// check and must never hang a CLI that's waiting on a keystroke.
func (o *OpenAI) CountTokens(ctx context.Context, text string) (int, error) {
	origin, err := tokenizeOrigin(o.BaseURL)
	if err != nil {
		return 0, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	body, err := json.Marshal(tokenizeRequest{Content: text})
	if err != nil {
		return 0, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		origin+"/tokenize", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}

	resp, err := o.HTTP.Do(httpReq)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", origin, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return 0, ErrNoTokenizer
	default:
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return 0, fmt.Errorf("%s returned %s: %s", origin, resp.Status, strings.TrimSpace(string(snippet)))
	}

	var tr tokenizeResponse
	if err := json.NewDecoder(resp.Body).Decode(&tr); err != nil {
		return 0, fmt.Errorf("decoding /tokenize response: %w", err)
	}
	return len(tr.Tokens), nil
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type responseFormat struct {
	Type       string          `json:"type"`
	JSONSchema *jsonSchemaSpec `json:"json_schema,omitempty"`
}

type jsonSchemaSpec struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
	Strict bool            `json:"strict,omitempty"`
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []chatMessage   `json:"messages"`
	Stream         bool            `json:"stream"`
	StreamOptions  *streamOpts     `json:"stream_options,omitempty"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
	Temperature    float64         `json:"temperature"`
	TopP           float64         `json:"top_p,omitempty"`
	TopK           int             `json:"top_k,omitempty"`
	MinP           *float64        `json:"min_p,omitempty"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	Stop           []string        `json:"stop,omitempty"`
	Seed           *int            `json:"seed,omitempty"`
	CachePrompt    bool            `json:"cache_prompt,omitempty"` // llama.cpp; ignored elsewhere
}

type streamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"` // Qwen3 et al.
			Reasoning        string `json:"reasoning"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (o *OpenAI) Stream(ctx context.Context, req Request, fn func(Event) error) error {
	msgs := make([]chatMessage, 0, len(req.Turns)+1)
	if req.System != "" {
		msgs = append(msgs, chatMessage{Role: string(RoleSystem), Content: req.System})
	}

	refBlock := ""
	if len(req.Refs) > 0 {
		refBlock = strings.Join(req.Refs, "\n\n") + "\n\n"
	}
	// Refs go at the head of the first user turn — see Request.Refs. If there
	// is no user turn at all they become one, so a refs-only request is still
	// well formed.
	injected := refBlock == ""
	for _, t := range req.Turns {
		content := t.Content
		if !injected && t.Role == RoleUser {
			content = refBlock + content
			injected = true
		}
		msgs = append(msgs, chatMessage{Role: string(t.Role), Content: content})
	}
	if !injected {
		msgs = append(msgs, chatMessage{Role: string(RoleUser), Content: strings.TrimRight(refBlock, "\n")})
	}

	var format *responseFormat
	switch {
	case req.Constraint == ConstraintSchema && req.Schema != nil:
		name := req.SchemaName
		if name == "" {
			name = "output"
		}
		format = &responseFormat{
			Type:       "json_schema",
			JSONSchema: &jsonSchemaSpec{Name: name, Schema: req.Schema, Strict: true},
		}
	case req.Constraint == ConstraintJSON:
		format = &responseFormat{Type: "json_object"}
	}

	body, err := json.Marshal(chatRequest{
		Model:          o.Model,
		Messages:       msgs,
		Stream:         true,
		StreamOptions:  &streamOpts{IncludeUsage: true},
		ResponseFormat: format,
		Temperature:    req.Params.Temperature,
		TopP:           req.Params.TopP,
		TopK:           req.Params.TopK,
		MinP:           req.Params.MinP,
		MaxTokens:      req.Params.MaxTokens,
		Stop:           req.Params.Stop,
		Seed:           req.Params.Seed,
		CachePrompt:    true,
	})
	if err != nil {
		return err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		o.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}

	resp, err := o.HTTP.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%s: %w (is the backend running?)", o.BaseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("%s returned %s: %s", o.BaseURL, resp.Status, strings.TrimSpace(string(snippet)))
	}

	sc := bufio.NewScanner(resp.Body)
	// Long single-line SSE payloads are normal; the 64 KB default is not enough.
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue // comments, keepalives, event: lines
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}

		var chunk chatChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			// A malformed chunk is a backend bug, not a reason to lose the
			// stream we already have.
			continue
		}

		for _, c := range chunk.Choices {
			reasoning := c.Delta.ReasoningContent
			if reasoning == "" {
				reasoning = c.Delta.Reasoning
			}
			if reasoning != "" {
				if err := fn(Event{Reasoning: reasoning}); err != nil {
					return err
				}
			}
			if c.Delta.Content != "" {
				if err := fn(Event{Text: c.Delta.Content}); err != nil {
					return err
				}
			}
		}

		if chunk.Usage != nil {
			u := &Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
			}
			if d := chunk.Usage.PromptTokensDetails; d != nil {
				u.CachedTokens = d.CachedTokens
			}
			if err := fn(Event{Done: true, Usage: u}); err != nil {
				return err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading stream: %w", err)
	}
	return nil
}
