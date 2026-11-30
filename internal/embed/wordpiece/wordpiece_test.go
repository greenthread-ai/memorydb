package wordpiece

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestBasics(t *testing.T) {
	tk := NomicBERT()
	if got := tk.Encode("hello world"); !reflect.DeepEqual(got, []int{7592, 2088}) {
		t.Fatalf("hello world -> %v", got)
	}
	if got := tk.EncodeWithSpecial("hello world"); !reflect.DeepEqual(got, []int{101, 7592, 2088, 102}) {
		t.Fatalf("with special -> %v", got)
	}
	if tk.Count("") != 0 || tk.Count("   \n\t") != 0 {
		t.Fatal("blank text must have 0 tokens")
	}
	// Accent stripping + lowercase: "Héllo" == "hello".
	if !reflect.DeepEqual(tk.Encode("HÉLLO"), tk.Encode("hello")) {
		t.Fatal("accents/case not normalized")
	}
	// Punctuation isolated; CJK split per char.
	if tk.Count("a,b") != 3 {
		t.Fatalf("a,b -> %d", tk.Count("a,b"))
	}
	if tk.Count("日本語") != 3 {
		t.Fatalf("CJK -> %d", tk.Count("日本語"))
	}
	// No per-word length limit (matches llama.cpp/Ollama): long words are split into pieces.
	if got := tk.Count(strings.Repeat("a", 101)); got < 2 {
		t.Fatalf("long word -> %d tokens", got)
	}
	// A word without any vocabulary match is a single [UNK].
	if got := tk.Encode("\U0001F642"); !reflect.DeepEqual(got, []int{tk.unkID}) {
		t.Fatalf("emoji -> %v", got)
	}
	if len(tk.VocabSHA256()) != 64 {
		t.Fatal("vocab hash")
	}
}

func corpus() []string {
	texts := []string{
		"hello world", "Héllo, wörld! I moved to Lisbon.", "search_document: We adopted a beagle named Biscuit.",
		"naïve café résumé coöperate", "Ångström Øresund straße İstanbul ǅemal", "日本語のテキストと中文", "emoji 🙂👍🏽 test",
		"tabs\tand\nnewlines\r\nhere", "ctrl\x01\x07chars\u200bzero\u00a0nbsp", "$100 + 5% = <tag> ^caret~ `tick` |pipe|",
		"supercalifragilisticexpialidocious antidisestablishmentarianism", "don't won't it's", "e-mail co-op 3.14159 1,000,000",
		"Ελληνικά Русский العربية עברית हिन्दी ไทย", "x" + strings.Repeat("y", 120) + " z",
	}
	if b, err := os.ReadFile("../../../fixtures/real/conversations.json"); err == nil {
		var fx struct {
			Namespaces []struct {
				Conversations []struct {
					Turns []struct{ Text string } `json:"turns"`
				} `json:"conversations"`
			} `json:"namespaces"`
		}
		if json.Unmarshal(b, &fx) == nil {
			for _, n := range fx.Namespaces {
				for _, c := range n.Conversations {
					for _, tr := range c.Turns {
						texts = append(texts, tr.Text)
					}
				}
			}
		}
	}
	r := rand.New(rand.NewSource(7))
	alphabet := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 .,;:!?'\"()-_/éèüößøåçñ日本中文🙂ΑβΓδЖж\t\n")
	for i := 0; i < 300; i++ {
		var b strings.Builder
		for j := 0; j < 5+r.Intn(120); j++ {
			b.WriteRune(alphabet[r.Intn(len(alphabet))])
		}
		texts = append(texts, b.String())
	}
	return texts
}

// TestAgainstLlamaCpp compares token IDs with a running llama-server
// serving nomic-embed-text (MEMORY_TOKENIZE_URL, e.g. http://127.0.0.1:8092).
func TestAgainstLlamaCpp(t *testing.T) {
	url := os.Getenv("MEMORY_TOKENIZE_URL")
	if url == "" {
		t.Skip("MEMORY_TOKENIZE_URL not set")
	}
	tk := NomicBERT()
	mism := 0
	texts := corpus()
	for _, s := range texts {
		body, _ := json.Marshal(map[string]any{"content": s, "add_special": false})
		resp, err := http.Post(url+"/tokenize", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Tokens []int `json:"tokens"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if got := tk.Encode(s); !reflect.DeepEqual(got, out.Tokens) && !(len(got) == 0 && len(out.Tokens) == 0) {
			mism++
			if mism <= 5 {
				t.Errorf("mismatch for %q:\n go    %v\n llama %v", s, got, out.Tokens)
			}
		}
	}
	t.Logf("compared %d texts with llama.cpp, %d mismatches", len(texts), mism)
	if mism > 0 {
		t.Fail()
	}
}

// TestAgainstOllama compares token counts with Ollama's prompt_eval_count
// for /api/embed (which includes [CLS] and [SEP]).
func TestAgainstOllama(t *testing.T) {
	url := os.Getenv("MEMORY_OLLAMA_URL")
	if url == "" {
		t.Skip("MEMORY_OLLAMA_URL not set")
	}
	tk := NomicBERT()
	mism := 0
	texts := corpus()
	for _, s := range texts {
		body, _ := json.Marshal(map[string]any{"model": "nomic-embed-text", "input": s, "truncate": false})
		resp, err := http.Post(url+"/api/embed", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Count int `json:"prompt_eval_count"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if got := tk.Count(s) + 2; got != out.Count {
			mism++
			if mism <= 5 {
				t.Errorf("count mismatch for %q: go %d, ollama %d", s, got, out.Count)
			}
		}
	}
	t.Logf("compared %d texts with Ollama, %d count mismatches", len(texts), mism)
}
