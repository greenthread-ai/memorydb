// Package wordpiece is a pinned Go implementation of the BERT uncased
// WordPiece tokenizer used by nomic-embed-text-v1.5 (vocabulary checked in
// as vocab.txt, see VERSION). Pipeline: BertNormalizer-style normalization
// (clean text, CJK spacing, accent stripping, lowercase) -> whitespace and
// punctuation split -> WordPiece (greedy longest match, "##" continuation,
// [UNK] when a word has no full match). It counts model tokens for chunking
// when the embedding provider (e.g. Ollama) has no tokenize API.
//
// It matches the ggml runtimes that actually serve the model (llama.cpp
// /tokenize IDs and Ollama prompt_eval_count, verified by tests) rather than
// the Hugging Face reference where the two differ: all combining marks
// (Mn, Mc, Me) are stripped after NFD, and there is no 100-character
// per-word [UNK] limit.
package wordpiece

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

//go:embed vocab.txt
var vocabFile []byte

const (
	unkToken     = "[UNK]"
	prefix       = "##"
	maxWordChars = 100
	clsID, sepID = 101, 102
)

// Tokenizer is immutable and safe for concurrent use.
type Tokenizer struct {
	vocab  map[string]int
	unkID  int
	sha256 string
}

// NomicBERT returns the tokenizer for the checked-in nomic-embed-text-v1.5
// vocabulary.
func NomicBERT() *Tokenizer {
	t := &Tokenizer{vocab: make(map[string]int, 30522)}
	sc := bufio.NewScanner(bytes.NewReader(vocabFile))
	id := 0
	for sc.Scan() {
		t.vocab[sc.Text()] = id
		id++
	}
	t.unkID = t.vocab[unkToken]
	sum := sha256.Sum256(vocabFile)
	t.sha256 = hex.EncodeToString(sum[:])
	return t
}

// VocabSHA256 identifies the vocabulary (recorded as the tokenizer version).
func (t *Tokenizer) VocabSHA256() string { return t.sha256 }

// Encode returns token IDs without special tokens.
func (t *Tokenizer) Encode(text string) []int {
	var ids []int
	for _, w := range preTokenize(normalize(text)) {
		ids = t.wordPiece(w, ids)
	}
	return ids
}

// EncodeWithSpecial wraps Encode with [CLS] ... [SEP].
func (t *Tokenizer) EncodeWithSpecial(text string) []int {
	return append(append([]int{clsID}, t.Encode(text)...), sepID)
}

// Count returns the number of tokens without special tokens.
func (t *Tokenizer) Count(text string) int {
	n := 0
	var buf []int
	for _, w := range preTokenize(normalize(text)) {
		buf = t.wordPiece(w, buf[:0])
		n += len(buf)
	}
	return n
}

func isControl(r rune) bool {
	switch r {
	case '\t', '\n', '\r':
		return false
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs) || !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.C)
}

func isWhitespace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r':
		return true
	}
	return unicode.Is(unicode.White_Space, r)
}

func isChinese(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x20000 && r <= 0x2A6DF) ||
		(r >= 0x2A700 && r <= 0x2B73F) || (r >= 0x2B740 && r <= 0x2B81F) || (r >= 0x2B820 && r <= 0x2CEAF) ||
		(r >= 0xF900 && r <= 0xFAFF) || (r >= 0x2F800 && r <= 0x2FA1F)
}

func isPunct(r rune) bool {
	if r < 128 {
		return (r >= 33 && r <= 47) || (r >= 58 && r <= 64) || (r >= 91 && r <= 96) || (r >= 123 && r <= 126)
	}
	return unicode.IsPunct(r)
}

// normalize implements BertNormalizer(clean_text, handle_chinese_chars,
// strip_accents (implied by lowercase), lowercase), in that order.
func normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == 0 || r == 0xFFFD || isControl(r):
			continue
		case isWhitespace(r):
			b.WriteByte(' ')
		case isChinese(r):
			b.WriteByte(' ')
			b.WriteRune(r)
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	// Strip accents: NFD, drop all combining marks (as the ggml runtimes do).
	d := norm.NFD.String(b.String())
	var out strings.Builder
	out.Grow(len(d))
	for _, r := range d {
		if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
			continue
		}
		out.WriteString(strings.ToLower(string(r)))
	}
	return out.String()
}

// preTokenize splits on whitespace (dropped) and isolates punctuation.
func preTokenize(s string) []string {
	var words []string
	start := -1
	for i, r := range s {
		switch {
		case r == ' ' || isWhitespace(r):
			if start >= 0 {
				words = append(words, s[start:i])
				start = -1
			}
		case isPunct(r):
			if start >= 0 {
				words = append(words, s[start:i])
				start = -1
			}
			words = append(words, string(r))
		default:
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		words = append(words, s[start:])
	}
	return words
}

func (t *Tokenizer) wordPiece(w string, out []int) []int {
	runes := []rune(w)
	mark := len(out)
	start := 0
	for start < len(runes) {
		end := len(runes)
		found := -1
		for end > start {
			sub := string(runes[start:end])
			if start > 0 {
				sub = prefix + sub
			}
			if id, ok := t.vocab[sub]; ok {
				found = id
				break
			}
			end--
		}
		if found < 0 {
			return append(out[:mark], t.unkID)
		}
		out = append(out, found)
		start = end
	}
	return out
}
