// Package rerank provides the optional cross-encoder reranker used by the
// service to reorder the top candidates of a text query. Providers are
// separately started local services (llama.cpp llama-server --rerank); the
// engine never calls them.
package rerank

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Reranker scores documents against a query. Higher is more relevant; the
// scale is provider-specific (llama.cpp returns cross-encoder logits).
type Reranker interface {
	Rerank(ctx context.Context, query string, docs []string) ([]float32, error)
	Name() string
}

// Config configures the provider (MEMORY_RERANK_*).
type Config struct {
	Provider string // "none" | "llamacpp"
	URL      string
	Model    string
	Revision string // "sha256:<hex>" verified against the served GGUF
	Timeout  time.Duration
}

// New builds and verifies the configured reranker; (nil, nil) for "none".
func New(c Config) (Reranker, error) {
	switch c.Provider {
	case "", "none":
		return nil, nil
	case "llamacpp":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return NewLlamaCpp(ctx, c)
	}
	return nil, fmt.Errorf("MEMORY_RERANK_PROVIDER=%s is not supported (use llamacpp)", c.Provider)
}

// LlamaCpp calls llama-server's POST /v1/rerank.
type LlamaCpp struct {
	cfg  Config
	http *http.Client
	// Observed at startup.
	ModelPath, ModelSHA256, BuildInfo string
}

// NewLlamaCpp connects and verifies the served model against cfg.Revision.
func NewLlamaCpp(ctx context.Context, cfg Config) (*LlamaCpp, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	l := &LlamaCpp{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
	var props struct {
		ModelPath string `json:"model_path"`
		BuildInfo string `json:"build_info"`
	}
	if err := l.call(ctx, http.MethodGet, "/props", nil, &props); err != nil {
		return nil, fmt.Errorf("rerank llama-server at %s not reachable: %w", cfg.URL, err)
	}
	l.ModelPath, l.BuildInfo = props.ModelPath, props.BuildInfo
	if want, ok := strings.CutPrefix(cfg.Revision, "sha256:"); ok {
		got, err := fileSHA256(props.ModelPath)
		if err != nil {
			return nil, fmt.Errorf("cannot verify rerank model revision (served file %s): %w", props.ModelPath, err)
		}
		if got != want {
			return nil, fmt.Errorf("served rerank model sha256 %s does not match MEMORY_RERANK_REVISION sha256:%s", got, want)
		}
		l.ModelSHA256 = got
	}
	// Probe: the endpoint must be enabled (--rerank) and return one score per document.
	if _, err := l.Rerank(ctx, "probe", []string{"probe document"}); err != nil {
		return nil, fmt.Errorf("rerank probe failed (is llama-server started with --rerank?): %w", err)
	}
	return l, nil
}

// Name identifies the provider and model.
func (l *LlamaCpp) Name() string { return "llamacpp:" + l.cfg.Model }

// Rerank returns one score per document, in document order.
func (l *LlamaCpp) Rerank(ctx context.Context, query string, docs []string) ([]float32, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	var resp struct {
		Results []struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err := l.call(ctx, http.MethodPost, "/v1/rerank",
		map[string]any{"query": query, "documents": docs, "top_n": len(docs)}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Results) != len(docs) {
		return nil, fmt.Errorf("reranker returned %d scores for %d documents", len(resp.Results), len(docs))
	}
	out := make([]float32, len(docs))
	seen := make([]bool, len(docs))
	for _, r := range resp.Results {
		if r.Index < 0 || r.Index >= len(docs) || seen[r.Index] {
			return nil, fmt.Errorf("reranker returned a malformed result index %d", r.Index)
		}
		seen[r.Index] = true
		out[r.Index] = float32(r.Score)
	}
	return out, nil
}

func (l *LlamaCpp) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(l.cfg.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		// Report only the status: provider error bodies may echo the query or documents.
		return fmt.Errorf("%s %s: provider returned HTTP %d", method, path, resp.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: malformed provider response", method, path)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
