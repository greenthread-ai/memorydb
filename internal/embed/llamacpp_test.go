package embed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

// wordCount is a fake tokenizer: one token per whitespace-separated word,
// plus one per rune for words longer than 10 runes.
func wordCount(_ context.Context, s string) (int, error) {
	n := 0
	for _, w := range strings.Fields(s) {
		if utf8.RuneCountInString(w) > 10 {
			n += utf8.RuneCountInString(w)
		} else {
			n++
		}
	}
	return n, nil
}

func TestChunkText(t *testing.T) {
	ctx := context.Background()
	check := func(text string, max int) []Span {
		t.Helper()
		spans, err := ChunkText(ctx, text, max, wordCount)
		if err != nil {
			t.Fatal(err)
		}
		prev := uint32(0)
		for i, s := range spans {
			if i > 0 && s.Start != prev {
				t.Fatalf("gap/overlap at span %d: %+v", i, spans)
			}
			if s.Tokens < 1 || int(s.Tokens) > max || s.End <= s.Start || int(s.End) > len(text) {
				t.Fatalf("bad span %+v", s)
			}
			if !utf8.ValidString(text[s.Start:s.End]) {
				t.Fatalf("span splits UTF-8: %+v", s)
			}
			if n, _ := wordCount(ctx, text[s.Start:s.End]); n != int(s.Tokens) {
				t.Fatalf("token count mismatch %d vs %d", n, s.Tokens)
			}
			prev = s.End
		}
		return spans
	}
	if s := check("", 4); len(s) != 0 {
		t.Fatalf("empty: %+v", s)
	}
	if s := check("   ", 4); len(s) != 0 {
		t.Fatalf("blank: %+v", s)
	}
	if s := check("one two three", 4); len(s) != 1 || s[0].Tokens != 3 {
		t.Fatalf("short: %+v", s)
	}
	s := check("a b c d e f g h i j", 4)
	if len(s) != 3 || s[0].Tokens != 4 || s[2].Tokens != 2 {
		t.Fatalf("split: %+v", s)
	}
	// An over-long word is split on rune boundaries (multi-byte safe).
	check("ok ééééééééééééééééé done", 5)
	r := rand.New(rand.NewSource(1))
	words := []string{"tea", "Lisbon", "über", "日本語", "x", "supercalifragilistic", "🙂🙂"}
	for i := 0; i < 200; i++ {
		var b strings.Builder
		for j := 0; j < r.Intn(80); j++ {
			b.WriteString(words[r.Intn(len(words))])
			b.WriteString([]string{" ", "  ", "\n", "\t"}[r.Intn(4)])
		}
		check(b.String(), 1+r.Intn(12))
	}
	if _, err := ChunkText(ctx, "\xff", 4, wordCount); err == nil {
		t.Fatal("invalid UTF-8 accepted")
	}
}

type fake struct {
	mu     sync.Mutex
	inputs []string
	calls  atomic.Int64
}

// server emulates llama-server's /props, /tokenize and /v1/embeddings.
func (f *fake) server(modelPath string, dim int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			json.NewEncoder(w).Encode(map[string]any{"model_path": modelPath, "build_info": "b-test"})
		case "/tokenize":
			var req struct {
				Content string `json:"content"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			n, _ := wordCount(r.Context(), req.Content)
			json.NewEncoder(w).Encode(map[string]any{"tokens": make([]int, n)})
		case "/v1/embeddings":
			f.calls.Add(1)
			var req struct {
				Input []string `json:"input"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			f.mu.Lock()
			f.inputs = append(f.inputs, req.Input...)
			f.mu.Unlock()
			var data []map[string]any
			for i := range req.Input {
				v := make([]float32, dim)
				v[i%dim] = 1
				data = append(data, map[string]any{"index": i, "embedding": v})
			}
			for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 { // client must sort by index
				data[i], data[j] = data[j], data[i]
			}
			json.NewEncoder(w).Encode(map[string]any{"data": data})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestLlamaCpp(t *testing.T) {
	model := filepath.Join(t.TempDir(), "m.gguf")
	os.WriteFile(model, []byte("fake model"), 0o600)
	sum := sha256.Sum256([]byte("fake model"))
	f := &fake{}
	srv := f.server(model, 8)
	defer srv.Close()
	ctx := context.Background()
	cfg := Config{Provider: "llamacpp", URL: srv.URL, Model: "nomic-embed-text-v1.5", Dim: 8,
		Revision: "sha256:" + hex.EncodeToString(sum[:]), BatchSize: 3}
	l, err := NewLlamaCpp(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if l.Info.ModelSHA256 == "" || l.Info.BuildInfo != "b-test" || l.Info.Dim != 8 {
		t.Fatalf("info %+v", l.Info)
	}
	f.calls.Store(0)
	f.inputs = nil
	vecs, err := l.Embed(ctx, Document, []string{"a", "b", "c", "d", "e", "f", "g"})
	if err != nil || len(vecs) != 7 {
		t.Fatalf("embed %v %d", err, len(vecs))
	}
	if f.calls.Load() != 3 {
		t.Fatalf("want 3 bounded batches, got %d", f.calls.Load())
	}
	if f.inputs[0] != "search_document: a" {
		t.Fatalf("doc prefix: %q", f.inputs[0])
	}
	if vecs[1][1] != 1 || vecs[0][0] != 1 {
		t.Fatal("order not restored by index")
	}
	f.inputs = nil
	if _, err := l.Embed(ctx, Query, []string{"q"}); err != nil || f.inputs[0] != "search_query: q" {
		t.Fatalf("query prefix: %v %q", err, f.inputs)
	}
	spans, err := l.Chunk(ctx, "one two three four five", 2)
	if err != nil || len(spans) != 3 {
		t.Fatalf("chunk %v %+v", err, spans)
	}

	bad := cfg
	bad.Revision = "sha256:00"
	if _, err := NewLlamaCpp(ctx, bad); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("want revision mismatch, got %v", err)
	}
	bad = cfg
	bad.Dim = 16
	if _, err := NewLlamaCpp(ctx, bad); err == nil {
		t.Fatal("want dim mismatch")
	}
	bad = cfg
	bad.URL = "http://127.0.0.1:1"
	if _, err := NewLlamaCpp(ctx, bad); err == nil {
		t.Fatal("want unreachable error")
	}
}

// TestLiveProvider runs against a real llama-server when MEMORY_EMBED_URL is
// set (see `scripts/embed-server.sh env`).
func TestLiveProvider(t *testing.T) {
	if os.Getenv("MEMORY_EMBED_URL") == "" {
		t.Skip("MEMORY_EMBED_URL not set")
	}
	cfg := Config{Provider: "llamacpp", URL: os.Getenv("MEMORY_EMBED_URL"), Model: os.Getenv("MEMORY_EMBED_MODEL"),
		Revision: os.Getenv("MEMORY_EMBED_REVISION"), BatchSize: 8}
	l, err := NewLlamaCpp(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("The quick brown fox jumps over the lazy dog. ", 80)
	spans, err := l.Chunk(context.Background(), text, 256)
	if err != nil || len(spans) < 2 {
		t.Fatalf("chunk %v %d", err, len(spans))
	}
	for _, s := range spans {
		if n, _ := l.CountTokens(context.Background(), text[s.Start:s.End]); n != int(s.Tokens) || n > 256 {
			t.Fatalf("span %+v has %d tokens", s, n)
		}
	}
	t.Logf("live provider: %+v, %d chunks", l.Info, len(spans))
}
