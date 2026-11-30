package provider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenizeOriginTrimsV1(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8080/v1":  "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/v1/": "http://127.0.0.1:8080",
		"http://127.0.0.1:8080":     "http://127.0.0.1:8080",
		"http://127.0.0.1:8080/":    "http://127.0.0.1:8080",
	}
	for in, want := range cases {
		got, err := tokenizeOrigin(in)
		if err != nil {
			t.Fatalf("tokenizeOrigin(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("tokenizeOrigin(%q) = %q, want %q", in, got, want)
		}
	}
}

// /tokenize lives at the server root in llama.cpp, not under /v1. A
// misderived origin would 404 against a real backend, which this guards.
func TestCountTokensHitsServerRootNotV1(t *testing.T) {
	var gotPath string
	var gotBody tokenizeRequest
	mux := http.NewServeMux()
	mux.HandleFunc("/tokenize", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &gotBody)
		json.NewEncoder(w).Encode(tokenizeResponse{Tokens: []int{1, 2, 3, 4}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, baseURL := range []string{srv.URL + "/v1", srv.URL + "/v1/", srv.URL} {
		p := NewOpenAI(baseURL, "test-model", "")
		n, err := p.CountTokens(context.Background(), "hello world")
		if err != nil {
			t.Fatalf("CountTokens(base=%q): %v", baseURL, err)
		}
		if n != 4 {
			t.Errorf("CountTokens(base=%q) = %d, want 4", baseURL, n)
		}
		if gotPath != "/tokenize" {
			t.Errorf("CountTokens(base=%q) hit path %q, want /tokenize", baseURL, gotPath)
		}
		if gotBody.Content != "hello world" {
			t.Errorf("request body content = %q, want %q", gotBody.Content, "hello world")
		}
	}
}

func TestCountTokensMapsNotFoundToErrNoTokenizer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	p := NewOpenAI(srv.URL+"/v1", "test-model", "")
	_, err := p.CountTokens(context.Background(), "hi")
	if !errors.Is(err, ErrNoTokenizer) {
		t.Errorf("err = %v, want ErrNoTokenizer", err)
	}
}

func TestCountTokensMapsMethodNotAllowedAndNotImplemented(t *testing.T) {
	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		p := NewOpenAI(srv.URL, "test-model", "")
		_, err := p.CountTokens(context.Background(), "hi")
		srv.Close()
		if !errors.Is(err, ErrNoTokenizer) {
			t.Errorf("status %d: err = %v, want ErrNoTokenizer", status, err)
		}
	}
}

// A 500 is a transient or real failure, not "this backend lacks the
// capability" — it must not be mistaken for ErrNoTokenizer, or callers would
// give up on a backend that actually supports counting.
func TestCountTokensServerErrorIsNotErrNoTokenizer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, "boom")
	}))
	defer srv.Close()

	p := NewOpenAI(srv.URL, "test-model", "")
	_, err := p.CountTokens(context.Background(), "hi")
	if err == nil {
		t.Fatal("want error, got nil")
	}
	if errors.Is(err, ErrNoTokenizer) {
		t.Error("500 must not map to ErrNoTokenizer")
	}
}

func TestCapsReportsTokenizer(t *testing.T) {
	p := NewOpenAI("http://127.0.0.1:8080/v1", "test-model", "")
	caps, err := p.Caps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Tokenizer {
		t.Error("Caps.Tokenizer = false, want true")
	}
}
