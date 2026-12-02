package embed

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/greenthread-ai/memorydb/internal/embed/wordpiece"
)

// Ollama talks to a separately started Ollama server: POST /api/embed for
// vectors (truncate=false, so over-long inputs fail instead of being cut).
// Ollama has no tokenize API, so token counts for chunking come from the
// pinned Go WordPiece tokenizer, which is only available for nomic-embed
// models; other models are rejected rather than counted approximately.
type Ollama struct {
	cfg       Config
	http      *http.Client
	tok       *wordpiece.Tokenizer
	docPrefix string
	qPrefix   string
	Info      ProviderInfo
}

// NewOllama connects, verifies the model digest (MEMORY_EMBED_REVISION of
// the form "sha256:<digest>" must equal the digest reported by /api/tags)
// and probes the dimension.
func NewOllama(ctx context.Context, cfg Config) (*Ollama, error) {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 32
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	if !strings.Contains(strings.ToLower(cfg.Model), "nomic-embed") {
		return nil, fmt.Errorf("no pinned tokenizer for Ollama model %q (only nomic-embed-text is supported); real-mode chunking stops rather than approximate token counts", cfg.Model)
	}
	o := &Ollama{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}, tok: wordpiece.NomicBERT(),
		docPrefix: "search_document: ", qPrefix: "search_query: "}
	var ver struct {
		Version string `json:"version"`
	}
	if err := o.call(ctx, http.MethodGet, "/api/version", nil, &ver); err != nil {
		return nil, fmt.Errorf("ollama at %s not reachable: %w", cfg.URL, err)
	}
	var tags struct {
		Models []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"models"`
	}
	if err := o.call(ctx, http.MethodGet, "/api/tags", nil, &tags); err != nil {
		return nil, err
	}
	digest := ""
	for _, m := range tags.Models {
		if m.Name == cfg.Model || m.Name == cfg.Model+":latest" {
			digest = m.Digest
		}
	}
	if digest == "" {
		return nil, fmt.Errorf("model %q is not pulled in Ollama (ollama pull %s)", cfg.Model, cfg.Model)
	}
	if want, ok := strings.CutPrefix(cfg.Revision, "sha256:"); ok && want != digest {
		return nil, fmt.Errorf("Ollama model digest %s does not match MEMORY_EMBED_REVISION sha256:%s", digest, want)
	}
	o.Info = ProviderInfo{ModelPath: "ollama:" + cfg.Model, ModelSHA256: digest, BuildInfo: "ollama " + ver.Version,
		DocPrefix: o.docPrefix, QueryPrefix: o.qPrefix, TokenizerTag: o.Tokenizer()}
	vecs, err := o.embedRaw(ctx, []string{o.docPrefix + "dimension probe"})
	if err != nil {
		return nil, err
	}
	o.Info.Dim = len(vecs[0])
	if cfg.Dim != 0 && uint32(len(vecs[0])) != cfg.Dim {
		return nil, fmt.Errorf("provider returns %d-dim vectors, MEMORY_EMBED_DIM=%d", len(vecs[0]), cfg.Dim)
	}
	return o, nil
}

// Tokenizer identifies the pinned Go tokenizer and its vocabulary.
func (o *Ollama) Tokenizer() string {
	return "wordpiece-go:nomic-bert@sha256:" + o.tok.VocabSHA256()
}

func (o *Ollama) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(o.cfg.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: provider returned HTTP %d", method, path, resp.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: malformed provider response", method, path)
	}
	return nil
}

// Embed embeds texts in bounded batches, applying the task prefix.
func (o *Ollama) Embed(ctx context.Context, kind Kind, texts []string) ([][]float32, error) {
	prefix := o.docPrefix
	if kind == Query {
		prefix = o.qPrefix
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += o.cfg.BatchSize {
		end := min(start+o.cfg.BatchSize, len(texts))
		in := make([]string, 0, end-start)
		for _, t := range texts[start:end] {
			in = append(in, prefix+t)
		}
		vecs, err := o.embedRaw(ctx, in)
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (o *Ollama) embedRaw(ctx context.Context, inputs []string) ([][]float32, error) {
	var resp struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := o.call(ctx, http.MethodPost, "/api/embed",
		map[string]any{"model": o.cfg.Model, "input": inputs, "truncate": false}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Embeddings) != len(inputs) {
		return nil, fmt.Errorf("provider returned %d embeddings for %d inputs", len(resp.Embeddings), len(inputs))
	}
	for i, v := range resp.Embeddings {
		if len(v) == 0 || (o.cfg.Dim != 0 && uint32(len(v)) != o.cfg.Dim) {
			return nil, fmt.Errorf("provider returned malformed embedding %d (dim %d)", i, len(v))
		}
	}
	return resp.Embeddings, nil
}

// CountTokens counts model tokens (no special tokens) with the pinned tokenizer.
func (o *Ollama) CountTokens(_ context.Context, text string) (int, error) {
	return o.tok.Count(text), nil
}

// Chunk implements Embedder.
func (o *Ollama) Chunk(ctx context.Context, text string, maxTokens int) ([]Span, error) {
	return ChunkText(ctx, text, maxTokens, o.CountTokens)
}
