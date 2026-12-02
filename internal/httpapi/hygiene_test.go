package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/service"
)

// Quota errors are HTTP 429 RESOURCE_EXHAUSTED; ttl_seconds, dedupe and
// duplicate/duplicate_of round-trip through JSON.
func TestQuotaDedupeTTLJSON(t *testing.T) {
	dir := t.TempDir()
	tok, _ := auth.NewToken()
	file := filepath.Join(dir, "tokens.json")
	if err := auth.WriteFile(file, &auth.File{Tokens: []auth.Entry{{TokenSHA256: auth.Hash(tok), Agent: "alice", MaxEvents: 1}}}); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	db, err := memory.Open(memory.Options{Path: filepath.Join(dir, "q.db"), Backend: memory.BackendCPU,
		Profile: &memory.Profile{ID: "p", Dim: 4, Provider: "precomputed", Model: "m", Revision: "1", Tokenizer: "t", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc := service.New(db, service.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), AuthRequired: true})
	srv := httptest.NewServer(New(svc, Options{Auth: store}))
	t.Cleanup(srv.Close)

	post := func(body string) (int, string) {
		req, _ := http.NewRequest("POST", srv.URL+"/v1/events", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	ev := func(id string) string {
		return `{"namespace":"agent/alice","dedupe":true,"events":[{"event_id":"` + id + `","conversation_id":"c","role":"alice","text":"same words","ttl_seconds":3600,"chunks":[{"byte_start":0,"byte_end":10,"token_count":2,"vector":[1,0,0,0]}]}]}`
	}
	if c, b := post(ev("e1")); c != 200 {
		t.Fatalf("first %d %s", c, b)
	}
	if c, b := post(ev("e2")); c != 200 || !strings.Contains(b, `"duplicate":true`) || !strings.Contains(b, `"duplicate_of":"e1"`) {
		t.Fatalf("duplicate %d %s", c, b)
	}
	other := strings.Replace(ev("e3"), "same words", "new  words", 1)
	if c, b := post(other); c != 429 || !strings.Contains(b, "RESOURCE_EXHAUSTED") || !strings.Contains(b, "quota") {
		t.Fatalf("quota %d %s", c, b)
	}
}
