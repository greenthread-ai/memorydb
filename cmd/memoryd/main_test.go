package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/greenthread-ai/memorydb/internal/config"
	"github.com/greenthread-ai/memorydb/internal/lockfile"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	env := map[string]string{
		"MEMORY_DB_PATH":   filepath.Join(dir, "d.db"),
		"MEMORY_HTTP_ADDR": "127.0.0.1:0",
		"MEMORY_GRPC_ADDR": "127.0.0.1:0",
		"MEMORY_EMBED_DIM": "4",
		"MEMORY_BACKEND":   "cpu",
	}
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestServeAndGracefulShutdown(t *testing.T) {
	cfg := testConfig(t)
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan Listening, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, log, ready) }()
	var l Listening
	select {
	case l = <-ready:
	case err := <-done:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for listeners")
	}
	if !strings.HasPrefix(l.HTTP, "127.0.0.1:") || !strings.HasPrefix(l.GRPC, "127.0.0.1:") {
		t.Fatalf("not loopback: %+v", l)
	}
	// The daemon holds the database lock: the admin CLI must be refused.
	if _, err := lockfile.Acquire(cfg.DBPath); err == nil {
		t.Fatal("lock not held by memoryd")
	}
	body := `{"namespace":"ns","events":[{"event_id":"e1","conversation_id":"c","role":"user","text":"hello","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":5,"token_count":1,"vector":[1,0,0,0]}]}]}`
	resp, err := http.Post("http://"+l.HTTP+"/v1/events", "application/json", strings.NewReader(body))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("append over HTTP: %v %v", err, resp)
	}
	resp.Body.Close()
	conn, err := grpc.NewClient(l.GRPC, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	sr, err := pb.NewMemoryServiceClient(conn).Search(context.Background(), &pb.SearchRequest{Namespace: "ns", TopK: 1,
		Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}})
	if err != nil || len(sr.Hits) != 1 || sr.Hits[0].Text != "hello" {
		t.Fatalf("grpc search: %v %v", sr, err)
	}

	cancel() // SIGINT/SIGTERM path
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("shutdown did not complete")
	}
	if _, err := http.Get("http://" + l.HTTP + "/healthz"); err == nil {
		t.Fatal("http still serving after shutdown")
	}
	lk, err := lockfile.Acquire(cfg.DBPath)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	lk.Release()
}

func TestRejectsSecondInstance(t *testing.T) {
	cfg := testConfig(t)
	lk, err := lockfile.Acquire(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lk.Release()
	err = run(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("want lock error, got %v", err)
	}
}
