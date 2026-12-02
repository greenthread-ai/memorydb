package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/service"
)

func setup(t *testing.T, budget uint64, maxBody int64) (*httptest.Server, *service.Service) {
	t.Helper()
	db, err := memory.Open(memory.Options{Path: filepath.Join(t.TempDir(), "h.db"), Backend: memory.BackendAuto,
		MaxNativeBytes: budget,
		Profile:        &memory.Profile{ID: "p", Dim: 4, Provider: "precomputed", Model: "m", Revision: "1", Tokenizer: "t", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	svc := service.New(db, service.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	srv := httptest.NewServer(New(svc, Options{MaxBodyBytes: maxBody}))
	t.Cleanup(srv.Close)
	return srv, svc
}

func do(t *testing.T, method, url, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s %s: non-JSON response %q", method, url, b)
	}
	return resp.StatusCode, m
}

const appendBody = `{"namespace":"ns","events":[
 {"event_id":"e1","conversation_id":"c1","ordinal":1,"role":"user","text":"I like green tea","created_at_ms":1700000000000,
  "metadata_json":"{\"src\":\"test\"}","tokenizer":"t",
  "chunks":[{"byte_start":0,"byte_end":6,"token_count":2,"vector":[1,0,0,0]},{"byte_start":7,"byte_end":16,"token_count":3,"vector":[0,1,0,0]}]},
 {"event_id":"e2","conversation_id":"c2","ordinal":2,"role":"assistant","text":"Noted.","created_at_ms":1700000000001,
  "chunks":[{"byte_start":0,"byte_end":6,"token_count":2,"vector":[0,0,1,0]}]}]}`

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestEndToEnd(t *testing.T) {
	srv, _ := setup(t, 0, 0)
	u := srv.URL

	if c, m := do(t, "GET", u+"/healthz", ""); c != 200 || m["status"] != "ok" {
		t.Fatalf("healthz %d %v", c, m)
	}
	if c, _ := do(t, "GET", u+"/readyz", ""); c != 200 {
		t.Fatalf("readyz %d", c)
	}
	c, m := do(t, "POST", u+"/v1/events", appendBody)
	if c != 200 {
		t.Fatalf("append %d %v", c, m)
	}
	res := m["results"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["replayed"] != false {
		t.Fatalf("append results %v", res)
	}
	// Idempotent replay.
	if c, m := do(t, "POST", u+"/v1/events", appendBody); c != 200 || m["results"].([]any)[0].(map[string]any)["replayed"] != true {
		t.Fatalf("replay %d %v", c, m)
	}
	// Conflicting replay -> 409.
	conflict := strings.Replace(appendBody, "I like green tea", "I like black tea", 1)
	if c, m := do(t, "POST", u+"/v1/events", conflict); c != 409 || errCode(m) != "ALREADY_EXISTS" {
		t.Fatalf("conflict %d %v", c, m)
	}
	// Search returns raw span + provenance.
	c, m = do(t, "POST", u+"/v1/search", `{"namespace":"ns","vector":{"values":[0,2,0,0]},"top_k":2}`)
	if c != 200 {
		t.Fatalf("search %d %v", c, m)
	}
	hits := m["hits"].([]any)
	top := hits[0].(map[string]any)
	if len(hits) != 2 || top["text"] != "green tea" || top["event_id"] != "e1" || top["namespace"] != "ns" {
		t.Fatalf("hits %v", hits)
	}
	if m["backend"] == "" || m["profile_id"] != "p" {
		t.Fatalf("provenance %v", m)
	}
	// Conversation filter.
	c, m = do(t, "POST", u+"/v1/search", `{"namespace":"ns","conversation_id":"c2","vector":{"values":[1,0,0,0]},"top_k":5}`)
	if c != 200 || len(m["hits"].([]any)) != 1 {
		t.Fatalf("conv filter %d %v", c, m)
	}
	// Other namespace sees nothing.
	c, m = do(t, "POST", u+"/v1/search", `{"namespace":"other","vector":{"values":[1,0,0,0]},"top_k":5}`)
	if c != 200 || len(m["hits"].([]any)) != 0 {
		t.Fatalf("isolation %d %v", c, m)
	}
	// 400s.
	for _, b := range []string{
		`{"namespace":"ns","vector":{"values":[1,0,0,0]},"top_k":0}`,
		`{"namespace":"ns","vector":{"values":[1,0,0,0]},"top_k":101}`,
		`{"vector":{"values":[1,0,0,0]},"top_k":1}`,
		`{"namespace":"ns","top_k":1}`,
		`{"namespace":"ns","vector":{"values":[1,0,0]},"top_k":1}`,
		`{"namespace":"ns","vector":{"values":[0,0,0,0]},"top_k":1}`,
		`not json`,
		`{"namespace":"ns","bogus":1}`,
	} {
		if c, m := do(t, "POST", u+"/v1/search", b); c != 400 || errCode(m) != "INVALID_ARGUMENT" {
			t.Errorf("%s: %d %v", b, c, m)
		}
	}
	badAppend := strings.Replace(appendBody, `"byte_end":6,"token_count":2,"vector":[1,0,0,0]`, `"byte_end":60,"token_count":2,"vector":[1,0,0,0]`, 1)
	if c, m := do(t, "POST", u+"/v1/events", strings.Replace(badAppend, `"e1"`, `"e9"`, 1)); c != 400 {
		t.Errorf("bad offsets: %d %v", c, m)
	}
	// 503: text query without an embedding provider.
	if c, m := do(t, "POST", u+"/v1/search", `{"namespace":"ns","text":"tea","top_k":1}`); c != 503 || errCode(m) != "UNAVAILABLE" {
		t.Errorf("text without provider: %d %v", c, m)
	}
	// Delete: 200 then 404; missing namespace 400.
	if c, _ := do(t, "DELETE", u+"/v1/events/e1?namespace=ns", ""); c != 200 {
		t.Errorf("delete %d", c)
	}
	if c, m := do(t, "DELETE", u+"/v1/events/e1?namespace=ns", ""); c != 404 || errCode(m) != "NOT_FOUND" {
		t.Errorf("delete again %d %v", c, m)
	}
	if c, _ := do(t, "DELETE", u+"/v1/events/e2", ""); c != 400 {
		t.Errorf("delete without namespace %d", c)
	}
	c, m = do(t, "GET", u+"/v1/stats", "")
	if c != 200 || m["events"] != "1" || m["vectors"] != "1" {
		t.Errorf("stats %d %v", c, m)
	}
	if c, _ := do(t, "GET", u+"/nope", ""); c != 404 {
		t.Errorf("unknown route %d", c)
	}
}

func TestResourceLimits(t *testing.T) {
	// Body limit -> 429.
	srv, _ := setup(t, 0, 256)
	big := `{"namespace":"ns","vector":{"values":[` + strings.Repeat("1,", 200) + `1]},"top_k":1}`
	if c, m := do(t, "POST", srv.URL+"/v1/search", big); c != 429 || errCode(m) != "RESOURCE_EXHAUSTED" {
		t.Fatalf("body limit %d %v", c, m)
	}
	// Native budget -> 429, nothing committed.
	// 384 KiB: an empty snapshot reserves ~156 KiB of delta capacity at 4 dims;
	// 10000 vectors need ~450 KiB.
	srv, svc := setup(t, 384<<10, 64<<20)
	var b bytes.Buffer
	b.WriteString(`{"namespace":"ns","events":[`)
	for i := 0; i < 10000; i++ { // service maximum per append
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"event_id":"e` + itoa(i) + `","conversation_id":"c","role":"user","text":"abcd","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":4,"token_count":1,"vector":[1,2,3,4]}]}`)
	}
	b.WriteString(`]}`)
	if c, m := do(t, "POST", srv.URL+"/v1/events", b.String()); c != 429 || errCode(m) != "RESOURCE_EXHAUSTED" {
		t.Fatalf("budget %d %v", c, m)
	}
	_ = svc
	if c, m := do(t, "GET", srv.URL+"/v1/stats", ""); c != 200 || m["events"] != "0" {
		t.Fatalf("stats after rejected append %v", m)
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestSearchModesJSON(t *testing.T) {
	srv, _ := setup(t, 0, 0)
	if c, m := do(t, "POST", srv.URL+"/v1/events", appendBody); c != 200 {
		t.Fatalf("append %d %v", c, m)
	}
	// Lexical over HTTP JSON with the plain-string mode; no embedder configured.
	c, m := do(t, "POST", srv.URL+"/v1/search", `{"namespace":"ns","text":"green tea","mode":"lexical","top_k":5}`)
	if c != 200 || m["mode"] != "lexical" {
		t.Fatalf("lexical %d %v", c, m)
	}
	hits := m["hits"].([]any)
	top := hits[0].(map[string]any)
	if top["text"] != "green tea" || top["lexical_rank"].(float64) != 1 || top["dense_rank"].(float64) != 0 {
		t.Fatalf("lexical hits %v", hits)
	}
	// Hybrid with a precomputed vector plus query_text.
	c, m = do(t, "POST", srv.URL+"/v1/search", `{"namespace":"ns","vector":{"values":[0,1,0,0]},"query_text":"green tea","mode":"hybrid","top_k":3}`)
	if c != 200 || m["mode"] != "hybrid" {
		t.Fatalf("hybrid %d %v", c, m)
	}
	top = m["hits"].([]any)[0].(map[string]any)
	if top["text"] != "green tea" || top["dense_rank"].(float64) != 1 || top["lexical_rank"].(float64) != 1 {
		t.Fatalf("hybrid top %v", top)
	}
	// Errors: unknown mode 400; text default (hybrid) without embedder 503.
	if c, m := do(t, "POST", srv.URL+"/v1/search", `{"namespace":"ns","text":"tea","mode":"fuzzy","top_k":1}`); c != 400 || errCode(m) != "INVALID_ARGUMENT" {
		t.Fatalf("bad mode %d %v", c, m)
	}
	if c, m := do(t, "POST", srv.URL+"/v1/search", `{"namespace":"ns","text":"tea","top_k":1}`); c != 503 || errCode(m) != "UNAVAILABLE" {
		t.Fatalf("hybrid without embedder %d %v", c, m)
	}
}
