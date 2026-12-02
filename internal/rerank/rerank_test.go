package rerank

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeServer emulates llama-server --rerank: /props and /v1/rerank (results
// sorted by score, as llama.cpp returns them). Score = shared words count.
func fakeServer(t *testing.T, modelPath string, status int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			json.NewEncoder(w).Encode(map[string]any{"model_path": modelPath, "build_info": "b-test"})
		case "/v1/rerank":
			if status != 200 {
				w.WriteHeader(status)
				return
			}
			var req struct {
				Query     string   `json:"query"`
				Documents []string `json:"documents"`
				TopN      int      `json:"top_n"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			type res struct {
				Index int     `json:"index"`
				Score float64 `json:"relevance_score"`
			}
			var out []res
			for i, d := range req.Documents {
				n := 0
				for _, w := range strings.Fields(req.Query) {
					if strings.Contains(d, w) {
						n++
					}
				}
				out = append(out, res{i, float64(n) - 1})
			}
			// sort desc like llama.cpp
			for i := range out {
				for j := i + 1; j < len(out); j++ {
					if out[j].Score > out[i].Score {
						out[i], out[j] = out[j], out[i]
					}
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"results": out})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestLlamaCppRerank(t *testing.T) {
	model := filepath.Join(t.TempDir(), "r.gguf")
	os.WriteFile(model, []byte("fake reranker"), 0o600)
	sum := sha256.Sum256([]byte("fake reranker"))
	srv := fakeServer(t, model, 200)
	defer srv.Close()
	ctx := context.Background()
	cfg := Config{Provider: "llamacpp", URL: srv.URL, Model: "bge-reranker-v2-m3", Revision: "sha256:" + hex.EncodeToString(sum[:])}
	l, err := NewLlamaCpp(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if l.ModelSHA256 == "" || l.Name() != "llamacpp:bge-reranker-v2-m3" {
		t.Fatalf("%+v", l)
	}
	got, err := l.Rerank(ctx, "postgres billing", []string{"lunch pizza", "postgres for billing", "billing monthly"})
	if err != nil {
		t.Fatal(err)
	}
	// Scores come back in document order even though the server sorts them.
	if len(got) != 3 || got[0] != -1 || got[1] != 1 || got[2] != 0 {
		t.Fatalf("scores %v", got)
	}
	if s, err := l.Rerank(ctx, "q", nil); err != nil || s != nil {
		t.Fatal("empty docs")
	}
	bad := cfg
	bad.Revision = "sha256:00"
	if _, err := NewLlamaCpp(ctx, bad); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("revision mismatch: %v", err)
	}
	down := fakeServer(t, model, 501) // rerank endpoint not enabled
	defer down.Close()
	cfg2 := cfg
	cfg2.URL = down.URL
	if _, err := NewLlamaCpp(ctx, cfg2); err == nil || !strings.Contains(err.Error(), "--rerank") {
		t.Fatalf("disabled endpoint: %v", err)
	}
	if r, err := New(Config{Provider: "none"}); r != nil || err != nil {
		t.Fatal("none")
	}
	if _, err := New(Config{Provider: "cohere"}); err == nil {
		t.Fatal("unsupported provider accepted")
	}
}

// TestLiveReranker runs against a real llama-server --rerank when
// MEMORY_RERANK_URL is set (scripts/rerank-server.sh env).
func TestLiveReranker(t *testing.T) {
	url := os.Getenv("MEMORY_RERANK_URL")
	if url == "" {
		t.Skip("MEMORY_RERANK_URL not set")
	}
	l, err := NewLlamaCpp(context.Background(), Config{Provider: "llamacpp", URL: url,
		Model: os.Getenv("MEMORY_RERANK_MODEL"), Revision: os.Getenv("MEMORY_RERANK_REVISION")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := l.Rerank(context.Background(), "which database does billing use",
		[]string{"Lunch is pizza on Friday.", "We chose Postgres for the billing service.", "Invoices go out monthly."})
	if err != nil || len(s) != 3 || !(s[1] > s[0] && s[1] > s[2]) {
		t.Fatalf("live rerank %v %v", s, err)
	}
	t.Logf("live reranker %s (sha256 %s): %v", l.ModelPath, l.ModelSHA256, s)
}
