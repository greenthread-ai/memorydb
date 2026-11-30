// Package embed defines the text-to-vector provider interface used by the
// service for text appends and text queries. Providers are separately
// started local services; the engine never calls generative models.
package embed

import (
	"context"
	"fmt"
	"time"
)

// Config configures the optional text embedding provider.
type Config struct {
	Provider  string // "none" | "llamacpp" | "ollama"
	URL       string
	Model     string
	Dim       uint32
	Revision  string
	ProfileID string
	BatchSize int
	Timeout   time.Duration
}

// New builds the configured provider; it returns (nil, nil) for "none".
func New(c Config) (Embedder, error) {
	switch c.Provider {
	case "", "none":
		return nil, nil
	case "llamacpp":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return NewLlamaCpp(ctx, c)
	case "ollama":
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return NewOllama(ctx, c)
	}
	return nil, fmt.Errorf("MEMORY_EMBED_PROVIDER=%s is not supported (use llamacpp or ollama)", c.Provider)
}

// Kind distinguishes document and query embeddings (some models use
// different task prefixes).
type Kind int

const (
	Document Kind = iota
	Query
)

// Span is a chunk of the original text: [Start, End) bytes and its token
// count under the provider's tokenizer.
type Span struct {
	Start, End, Tokens uint32
}

// Embedder turns text into normalized-or-not FP32 vectors (the engine
// normalizes) and chunks text by model tokens.
type Embedder interface {
	// Embed returns one vector per text, each of the configured dimension.
	Embed(ctx context.Context, kind Kind, texts []string) ([][]float32, error)
	// Chunk splits text into consecutive, non-overlapping spans of at most
	// maxTokens model tokens on UTF-8 boundaries, without rewriting text.
	Chunk(ctx context.Context, text string, maxTokens int) ([]Span, error)
	// Tokenizer identifies the tokenizer version recorded with chunks.
	Tokenizer() string
}
