package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ctl(t *testing.T, env map[string]string, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(stdin), &out, &errb, func(k string) string { return env[k] })
	return code, out.String(), errb.String()
}

const jsonl = `{"namespace":"ns","event":{"event_id":"e1","conversation_id":"c","ordinal":1,"role":"user","text":"I moved to Lisbon","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":17,"token_count":4,"vector":[1,0,0]}]}}
{"namespace":"ns","event":{"event_id":"e2","conversation_id":"c","ordinal":2,"role":"assistant","text":"Nice city","created_at_ms":2,"chunks":[{"byte_start":0,"byte_end":9,"token_count":2,"vector":[0,1,0]}]}}

{"namespace":"other","event":{"event_id":"e1","conversation_id":"c","ordinal":1,"role":"user","text":"secret","created_at_ms":3,"chunks":[{"byte_start":0,"byte_end":6,"token_count":1,"vector":[1,0,0]}]}}
`

func TestCLI(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{"MEMORY_DB_PATH": filepath.Join(dir, "c.db"), "MEMORY_EMBED_DIM": "3", "MEMORY_BACKEND": "cpu"}

	code, out, errs := ctl(t, env, jsonl, "ingest", "-batch", "1")
	if code != 0 {
		t.Fatalf("ingest: %d %s", code, errs)
	}
	var sum map[string]int
	json.Unmarshal([]byte(out), &sum)
	if sum["events"] != 3 || sum["batches"] != 3 || sum["replayed"] != 0 {
		t.Fatalf("ingest summary %s", out)
	}
	if code, out, _ := ctl(t, env, jsonl, "ingest"); code != 0 || !strings.Contains(out, `"replayed":3`) || !strings.Contains(out, `"batches":2`) {
		t.Fatalf("re-ingest: %d %s", code, out)
	}
	code, out, errs = ctl(t, env, "", "search", "-namespace", "ns", "-vector", "[1,0.1,0]", "-top-k", "5")
	if code != 0 {
		t.Fatalf("search: %s", errs)
	}
	var sr struct {
		Hits []struct {
			EventID   string `json:"event_id"`
			Namespace string `json:"namespace"`
			Text      string `json:"text"`
		} `json:"hits"`
	}
	if err := json.Unmarshal([]byte(out), &sr); err != nil || len(sr.Hits) != 2 || sr.Hits[0].Text != "I moved to Lisbon" || sr.Hits[1].Namespace != "ns" {
		t.Fatalf("search output %s", out)
	}
	if code, _, errs := ctl(t, env, "", "search", "-namespace", "ns", "-vector", "[1,0]"); code != 1 || !strings.Contains(errs, "INVALID_ARGUMENT") {
		t.Fatalf("bad dim: %d %s", code, errs)
	}
	if code, _, errs := ctl(t, env, "", "search", "-namespace", "ns", "-text", "where"); code != 1 || !strings.Contains(errs, "UNAVAILABLE") {
		t.Fatalf("text without provider: %d %s", code, errs)
	}
	if code, _, _ := ctl(t, env, "", "delete", "-namespace", "ns", "-event-id", "e2"); code != 0 {
		t.Fatal("delete")
	}
	if code, _, errs := ctl(t, env, "", "delete", "-namespace", "ns", "-event-id", "e2"); code != 1 || !strings.Contains(errs, "NOT_FOUND") {
		t.Fatalf("delete missing: %s", errs)
	}
	code, out, _ = ctl(t, env, "", "stats")
	if code != 0 || !strings.Contains(out, `"events":"2"`) {
		t.Fatalf("stats %s", out)
	}
	dest := filepath.Join(dir, "b.db")
	if code, _, errs := ctl(t, env, "", "backup", "-out", dest); code != 0 {
		t.Fatalf("backup %s", errs)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := ctl(t, env, "", "backup", "-out", dest); code != 1 {
		t.Fatal("backup over existing file must fail")
	}
	if code, _, _ := ctl(t, env, "not json\n", "ingest"); code != 1 {
		t.Fatal("bad jsonl must fail")
	}
	if code, _, _ := ctl(t, env, "", "bogus"); code != 2 {
		t.Fatal("unknown command")
	}
}
