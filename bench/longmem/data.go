package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/greenthread-ai/memorydb/internal/embed"
)

// ---- LongMemEval (cleaned, S) ----

type turn struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	HasAnswer bool   `json:"has_answer"`
}

type lmeQuestion struct {
	QuestionID         string   `json:"question_id"`
	QuestionType       string   `json:"question_type"`
	Question           string   `json:"question"`
	QuestionDate       string   `json:"question_date"`
	AnswerSessionIDs   []string `json:"answer_session_ids"`
	HaystackDates      []string `json:"haystack_dates"`
	HaystackSessionIDs []string `json:"haystack_session_ids"`
	HaystackSessions   [][]turn `json:"haystack_sessions"`
}

// streamQuestions decodes the top-level JSON array one element at a time.
func streamQuestions(path string, fn func(*lmeQuestion) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReaderSize(f, 1<<20))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return fmt.Errorf("%s: expected a JSON array", path)
	}
	for dec.More() {
		var q lmeQuestion
		if err := dec.Decode(&q); err != nil {
			return err
		}
		if err := fn(&q); err != nil {
			return err
		}
	}
	return nil
}

// selectSubset applies the fixed design: exclude abstention questions and
// questions without answer sessions; per question type, order by
// sha256(seed + question_id) and keep the first perType.
func selectSubset(path, seed string, perType int) (map[string]bool, []string, error) {
	type cand struct{ id, key string }
	byType := map[string][]cand{}
	err := streamQuestions(path, func(q *lmeQuestion) error {
		if strings.HasSuffix(q.QuestionID, "_abs") || len(q.AnswerSessionIDs) == 0 {
			return nil
		}
		h := sha256.Sum256([]byte(seed + q.QuestionID))
		byType[q.QuestionType] = append(byType[q.QuestionType], cand{q.QuestionID, hex.EncodeToString(h[:])})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sel := map[string]bool{}
	var ids []string
	types := make([]string, 0, len(byType))
	for t := range byType {
		types = append(types, t)
	}
	sort.Strings(types)
	for _, t := range types {
		c := byType[t]
		sort.Slice(c, func(i, j int) bool { return c[i].key < c[j].key })
		for i := 0; i < perType && i < len(c); i++ {
			sel[c[i].id] = true
			ids = append(ids, c[i].id)
		}
	}
	return sel, ids, nil
}

// parseLMEDate parses "2023/05/20 (Sat) 02:21" as UTC.
func parseLMEDate(s string) (time.Time, error) {
	if i := strings.Index(s, " ("); i > 0 {
		if j := strings.Index(s, ") "); j > i {
			s = s[:i] + " " + s[j+2:]
		}
	}
	return time.Parse("2006/01/02 15:04", s)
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

// ---- caching embedder (cost only: identical inputs give identical vectors) ----

// cachedEmbedder wraps the real provider. Document embeddings and chunk
// spans are cached by sha256(model + kind + text) in an append-only file,
// so repeated sessions (LongMemEval haystacks overlap) and reruns are cheap.
type cachedEmbedder struct {
	inner        embed.Embedder
	tag          string
	mu           sync.Mutex
	vecs         map[[32]byte][]float32
	spans        map[[32]byte][]embed.Span
	f            *os.File
	w            *bufio.Writer
	hits, misses int
}

const (
	recVec  = 1
	recSpan = 2
)

func openCache(path, tag string, inner embed.Embedder) (*cachedEmbedder, error) {
	c := &cachedEmbedder{inner: inner, tag: tag, vecs: map[[32]byte][]float32{}, spans: map[[32]byte][]embed.Span{}}
	if f, err := os.Open(path); err == nil {
		r := bufio.NewReaderSize(f, 1<<20)
		for {
			var hdr [1 + 32 + 4]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					break
				}
				f.Close()
				return nil, err
			}
			var key [32]byte
			copy(key[:], hdr[1:33])
			n := binary.LittleEndian.Uint32(hdr[33:])
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				break // torn tail write: ignore
			}
			switch hdr[0] {
			case recVec:
				v := make([]float32, n/4)
				for i := range v {
					v[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[4*i:]))
				}
				c.vecs[key] = v
			case recSpan:
				sp := make([]embed.Span, n/12)
				for i := range sp {
					sp[i] = embed.Span{Start: binary.LittleEndian.Uint32(buf[12*i:]), End: binary.LittleEndian.Uint32(buf[12*i+4:]),
						Tokens: binary.LittleEndian.Uint32(buf[12*i+8:])}
				}
				c.spans[key] = sp
			}
		}
		f.Close()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	c.f, c.w = f, bufio.NewWriterSize(f, 1<<20)
	return c, nil
}

func (c *cachedEmbedder) key(kind string, text string) [32]byte {
	return sha256.Sum256([]byte(c.tag + "\x00" + kind + "\x00" + text))
}

func (c *cachedEmbedder) put(typ byte, key [32]byte, payload []byte) {
	var hdr [1 + 32 + 4]byte
	hdr[0] = typ
	copy(hdr[1:33], key[:])
	binary.LittleEndian.PutUint32(hdr[33:], uint32(len(payload)))
	c.w.Write(hdr[:])
	c.w.Write(payload)
}

func (c *cachedEmbedder) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.w.Flush(); err != nil {
		return err
	}
	return c.f.Close()
}

func (c *cachedEmbedder) Tokenizer() string { return c.inner.Tokenizer() }

func (c *cachedEmbedder) Chunk(ctx context.Context, text string, maxTokens int) ([]embed.Span, error) {
	k := c.key(fmt.Sprintf("span%d", maxTokens), text)
	c.mu.Lock()
	if sp, ok := c.spans[k]; ok {
		c.mu.Unlock()
		return sp, nil
	}
	c.mu.Unlock()
	sp, err := c.inner.Chunk(ctx, text, maxTokens)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 12*len(sp))
	for i, s := range sp {
		binary.LittleEndian.PutUint32(buf[12*i:], s.Start)
		binary.LittleEndian.PutUint32(buf[12*i+4:], s.End)
		binary.LittleEndian.PutUint32(buf[12*i+8:], s.Tokens)
	}
	c.mu.Lock()
	c.spans[k] = sp
	c.put(recSpan, k, buf)
	c.mu.Unlock()
	return sp, nil
}

// Embed caches document embeddings; queries pass through (60 per run).
func (c *cachedEmbedder) Embed(ctx context.Context, kind embed.Kind, texts []string) ([][]float32, error) {
	if kind != embed.Document {
		return c.inner.Embed(ctx, kind, texts)
	}
	out := make([][]float32, len(texts))
	var missIdx []int
	var missTxt []string
	c.mu.Lock()
	for i, t := range texts {
		if v, ok := c.vecs[c.key("doc", t)]; ok {
			out[i] = v
			c.hits++
		} else {
			missIdx = append(missIdx, i)
			missTxt = append(missTxt, t)
		}
	}
	c.misses += len(missIdx)
	c.mu.Unlock()
	if len(missTxt) > 0 {
		vecs, err := c.inner.Embed(ctx, kind, missTxt)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		for j, i := range missIdx {
			out[i] = vecs[j]
			k := c.key("doc", missTxt[j])
			c.vecs[k] = vecs[j]
			buf := make([]byte, 4*len(vecs[j]))
			for d, x := range vecs[j] {
				binary.LittleEndian.PutUint32(buf[4*d:], math.Float32bits(x))
			}
			c.put(recVec, k, buf)
		}
		c.mu.Unlock()
	}
	return out, nil
}
