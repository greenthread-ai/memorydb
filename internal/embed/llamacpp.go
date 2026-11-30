package embed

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
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// LlamaCpp talks to a separately started llama.cpp `llama-server
// --embeddings` instance: POST /v1/embeddings for vectors and POST
// /tokenize for exact model token counts. For nomic-embed-text it applies
// the model card's task prefixes ("search_document: " / "search_query: ").
type LlamaCpp struct {
	cfg       Config
	http      *http.Client
	docPrefix string
	qPrefix   string
	// Info observed from the provider at startup (recorded in reports).
	Info ProviderInfo
}

// ProviderInfo describes the running provider.
type ProviderInfo struct {
	ModelPath    string `json:"model_path"`
	ModelSHA256  string `json:"model_sha256,omitempty"`
	BuildInfo    string `json:"build_info"`
	Dim          int    `json:"dim"`
	DocPrefix    string `json:"doc_prefix"`
	QueryPrefix  string `json:"query_prefix"`
	TokenizerTag string `json:"tokenizer"`
}

// NewLlamaCpp connects to the provider and verifies it: the served model's
// file hash must match cfg.Revision when it has the form "sha256:<hex>" and
// the file is readable locally, and a probe embedding must have cfg.Dim
// values. It never sends generative requests.
func NewLlamaCpp(ctx context.Context, cfg Config) (*LlamaCpp, error) {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 32
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	l := &LlamaCpp{cfg: cfg, http: &http.Client{Timeout: cfg.Timeout}}
	l.docPrefix, l.qPrefix = TaskPrefixes(cfg.Model)
	var props struct {
		ModelPath string `json:"model_path"`
		BuildInfo string `json:"build_info"`
	}
	if err := l.call(ctx, http.MethodGet, "/props", nil, &props); err != nil {
		return nil, fmt.Errorf("llama-server at %s not reachable: %w", cfg.URL, err)
	}
	l.Info = ProviderInfo{ModelPath: props.ModelPath, BuildInfo: props.BuildInfo, DocPrefix: l.docPrefix,
		QueryPrefix: l.qPrefix, TokenizerTag: l.Tokenizer()}
	if want, ok := strings.CutPrefix(cfg.Revision, "sha256:"); ok {
		got, err := fileSHA256(props.ModelPath)
		if err != nil {
			return nil, fmt.Errorf("cannot verify model revision (served file %s): %w", props.ModelPath, err)
		}
		if got != want {
			return nil, fmt.Errorf("served model sha256 %s does not match MEMORY_EMBED_REVISION sha256:%s", got, want)
		}
		l.Info.ModelSHA256 = got
	}
	vecs, err := l.embedRaw(ctx, []string{l.docPrefix + "dimension probe"})
	if err != nil {
		return nil, err
	}
	l.Info.Dim = len(vecs[0])
	if cfg.Dim != 0 && uint32(len(vecs[0])) != cfg.Dim {
		return nil, fmt.Errorf("provider returns %d-dim vectors, MEMORY_EMBED_DIM=%d", len(vecs[0]), cfg.Dim)
	}
	return l, nil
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

// TaskPrefixes returns the document and query prefixes required by the
// model card: nomic-embed uses "search_document: " / "search_query: ";
// BGE v1.5 English models prefix queries only.
func TaskPrefixes(model string) (doc, query string) {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "nomic-embed"):
		return "search_document: ", "search_query: "
	case strings.Contains(m, "bge-") && strings.Contains(m, "-en-v1.5"):
		return "", "Represent this sentence for searching relevant passages: "
	}
	return "", ""
}

// Tokenizer identifies the tokenizer used for token counts.
func (l *LlamaCpp) Tokenizer() string {
	return "llamacpp-tokenize:" + l.cfg.Model + "@" + l.cfg.Revision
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		// Report only the status: provider error bodies may echo input text.
		return fmt.Errorf("%s %s: provider returned HTTP %d", method, path, resp.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: malformed provider response", method, path)
	}
	return nil
}

// Embed embeds texts in bounded batches, applying the task prefix.
func (l *LlamaCpp) Embed(ctx context.Context, kind Kind, texts []string) ([][]float32, error) {
	prefix := l.docPrefix
	if kind == Query {
		prefix = l.qPrefix
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += l.cfg.BatchSize {
		end := min(start+l.cfg.BatchSize, len(texts))
		in := make([]string, 0, end-start)
		for _, t := range texts[start:end] {
			in = append(in, prefix+t)
		}
		vecs, err := l.embedRaw(ctx, in)
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (l *LlamaCpp) embedRaw(ctx context.Context, inputs []string) ([][]float32, error) {
	var resp struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := l.call(ctx, http.MethodPost, "/v1/embeddings", map[string]any{"input": inputs, "encoding_format": "float"}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Data) != len(inputs) {
		return nil, fmt.Errorf("provider returned %d embeddings for %d inputs", len(resp.Data), len(inputs))
	}
	sort.Slice(resp.Data, func(i, j int) bool { return resp.Data[i].Index < resp.Data[j].Index })
	out := make([][]float32, len(inputs))
	for i, d := range resp.Data {
		if d.Index != i || len(d.Embedding) == 0 {
			return nil, fmt.Errorf("provider returned malformed embedding %d", i)
		}
		if l.cfg.Dim != 0 && uint32(len(d.Embedding)) != l.cfg.Dim {
			return nil, fmt.Errorf("provider returned %d-dim vector, expected %d", len(d.Embedding), l.cfg.Dim)
		}
		out[i] = d.Embedding
	}
	return out, nil
}

// CountTokens returns the number of model tokens in text (no special tokens).
func (l *LlamaCpp) CountTokens(ctx context.Context, text string) (int, error) {
	var resp struct {
		Tokens []json.RawMessage `json:"tokens"`
	}
	if err := l.call(ctx, http.MethodPost, "/tokenize", map[string]any{"content": text, "add_special": false}, &resp); err != nil {
		return 0, err
	}
	return len(resp.Tokens), nil
}

// Chunk implements Embedder using exact model token counts.
func (l *LlamaCpp) Chunk(ctx context.Context, text string, maxTokens int) ([]Span, error) {
	return ChunkText(ctx, text, maxTokens, l.CountTokens)
}

// ChunkText greedily splits text into consecutive non-overlapping spans of
// at most maxTokens tokens, preferring whitespace word boundaries and
// falling back to rune boundaries for over-long words. Offsets index the
// original bytes; text is never rewritten. Whitespace-only tails are
// dropped (they carry no tokens). count must be the model tokenizer.
func ChunkText(ctx context.Context, text string, maxTokens int, count func(context.Context, string) (int, error)) ([]Span, error) {
	if !utf8.ValidString(text) {
		return nil, fmt.Errorf("text is not valid UTF-8")
	}
	if maxTokens < 1 {
		return nil, fmt.Errorf("maxTokens must be >= 1")
	}
	// Candidate boundaries: the start of each word (after whitespace) and len.
	var words []int
	prevSpace := false
	for i, r := range text {
		sp := unicode.IsSpace(r)
		if !sp && prevSpace {
			words = append(words, i)
		}
		prevSpace = sp
	}
	words = append(words, len(text))

	var spans []Span
	start := 0
	for start < len(text) {
		n, err := count(ctx, text[start:])
		if err != nil {
			return nil, err
		}
		if n == 0 {
			break
		}
		if n <= maxTokens {
			spans = append(spans, Span{Start: uint32(start), End: uint32(len(text)), Tokens: uint32(n)})
			break
		}
		// Largest word boundary b > start with count(text[start:b]) <= max.
		cands := words[sort.SearchInts(words, start+1):]
		best, bestN := -1, 0
		lo, hi := 0, len(cands)-1
		for lo <= hi {
			mid := (lo + hi) / 2
			c, err := count(ctx, text[start:cands[mid]])
			if err != nil {
				return nil, err
			}
			if c <= maxTokens {
				best, bestN = cands[mid], c
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if best < 0 || bestN == 0 {
			// First word alone is too long: split on rune boundaries.
			var runes []int
			for i := range text[start:] {
				if i > 0 {
					runes = append(runes, start+i)
				}
			}
			runes = append(runes, len(text))
			lo, hi = 0, len(runes)-1
			for lo <= hi {
				mid := (lo + hi) / 2
				c, err := count(ctx, text[start:runes[mid]])
				if err != nil {
					return nil, err
				}
				if c <= maxTokens {
					best, bestN = runes[mid], c
					lo = mid + 1
				} else {
					hi = mid - 1
				}
			}
			if best < 0 || bestN == 0 {
				return nil, fmt.Errorf("cannot chunk: a single character exceeds %d tokens", maxTokens)
			}
		}
		spans = append(spans, Span{Start: uint32(start), End: uint32(best), Tokens: uint32(bestN)})
		start = best
	}
	return spans, nil
}
