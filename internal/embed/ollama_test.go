package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

type fakeOllama struct {
	mu     sync.Mutex
	inputs []string
	calls  int
	trunc  []bool
}

func (f *fakeOllama) server(digest string, dim int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/version":
			json.NewEncoder(w).Encode(map[string]string{"version": "0.0-test"})
		case "/api/tags":
			json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "nomic-embed-text:latest", "digest": digest}}})
		case "/api/embed":
			var req struct {
				Model    string   `json:"model"`
				Input    []string `json:"input"`
				Truncate *bool    `json:"truncate"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			f.mu.Lock()
			f.calls++
			f.inputs = append(f.inputs, req.Input...)
			f.trunc = append(f.trunc, req.Truncate != nil && *req.Truncate)
			f.mu.Unlock()
			out := make([][]float32, len(req.Input))
			for i := range out {
				out[i] = make([]float32, dim)
				out[i][i%dim] = 1
			}
			json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestOllama(t *testing.T) {
	f := &fakeOllama{}
	srv := f.server("abc123", 8)
	defer srv.Close()
	ctx := context.Background()
	cfg := Config{Provider: "ollama", URL: srv.URL, Model: "nomic-embed-text", Dim: 8, Revision: "sha256:abc123", BatchSize: 2}
	o, err := NewOllama(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if o.Info.ModelSHA256 != "abc123" || !strings.HasPrefix(o.Tokenizer(), "wordpiece-go:nomic-bert@sha256:") {
		t.Fatalf("info %+v tokenizer %s", o.Info, o.Tokenizer())
	}
	f.calls, f.inputs, f.trunc = 0, nil, nil
	vecs, err := o.Embed(ctx, Document, []string{"a", "b", "c"})
	if err != nil || len(vecs) != 3 || f.calls != 2 {
		t.Fatalf("embed: %v %d vecs, %d calls", err, len(vecs), f.calls)
	}
	if f.inputs[0] != "search_document: a" || f.trunc[0] {
		t.Fatalf("prefix/truncate: %q %v", f.inputs[0], f.trunc)
	}
	if _, err := o.Embed(ctx, Query, []string{"q"}); err != nil || f.inputs[len(f.inputs)-1] != "search_query: q" {
		t.Fatalf("query prefix: %v", err)
	}
	spans, err := o.Chunk(ctx, strings.Repeat("word ", 600), 256)
	if err != nil || len(spans) != 3 || spans[0].Tokens != 256 {
		t.Fatalf("chunk %v %+v", err, spans)
	}

	bad := cfg
	bad.Revision = "sha256:other"
	if _, err := NewOllama(ctx, bad); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("want digest mismatch, got %v", err)
	}
	bad = cfg
	bad.Dim = 16
	if _, err := NewOllama(ctx, bad); err == nil {
		t.Fatal("want dim mismatch")
	}
	bad = cfg
	bad.Model = "all-minilm"
	if _, err := NewOllama(ctx, bad); err == nil || !strings.Contains(err.Error(), "no pinned tokenizer") {
		t.Fatalf("want tokenizer refusal, got %v", err)
	}
	bad = cfg
	bad.Model = "nomic-embed-text-v2"
	if _, err := NewOllama(ctx, bad); err == nil || !strings.Contains(err.Error(), "not pulled") {
		t.Fatalf("want not-pulled error, got %v", err)
	}
}

// TestLiveOllama runs against a real Ollama when MEMORY_OLLAMA_URL is set.
func TestLiveOllama(t *testing.T) {
	url := os.Getenv("MEMORY_OLLAMA_URL")
	if url == "" {
		t.Skip("MEMORY_OLLAMA_URL not set")
	}
	o, err := NewOllama(context.Background(), Config{Provider: "ollama", URL: url, Model: "nomic-embed-text", Dim: 768, BatchSize: 8})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 80)
	spans, err := o.Chunk(context.Background(), text, 256)
	if err != nil || len(spans) < 2 {
		t.Fatalf("chunk %v %d", err, len(spans))
	}
	texts := make([]string, len(spans))
	for i, s := range spans {
		texts[i] = text[s.Start:s.End]
	}
	vecs, err := o.Embed(context.Background(), Document, texts)
	if err != nil || len(vecs) != len(spans) {
		t.Fatalf("embed %v", err)
	}
	t.Logf("live ollama: %+v, %d chunks", o.Info, len(spans))
}
