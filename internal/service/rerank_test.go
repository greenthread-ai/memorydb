package service

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// fakeReranker: score = (#query words in doc) - 2, so logits can be negative.
type fakeReranker struct {
	calls int
	docs  int
	fail  bool
}

func (f *fakeReranker) Name() string { return "fake" }

func (f *fakeReranker) Rerank(_ context.Context, q string, docs []string) ([]float32, error) {
	f.calls++
	f.docs = len(docs)
	if f.fail {
		return nil, errors.New("connection refused")
	}
	out := make([]float32, len(docs))
	for i, d := range docs {
		n := 0
		for _, w := range strings.Fields(strings.ToLower(q)) {
			if strings.Contains(strings.ToLower(d), w) {
				n++
			}
		}
		out[i] = float32(n) - 2
	}
	return out, nil
}

func TestRerank(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	fr := &fakeReranker{}
	s := newTestService(t, Options{Embedder: &fakeEmbedder{}, Reranker: fr, RerankCandidates: 4, Now: func() time.Time { return now }})
	plain := newTestService(t, Options{Embedder: &fakeEmbedder{}})
	docs := []string{"alpha beta gamma delta", "billing uses postgres database", "lunch pizza friday", "postgres", "beta"}
	for _, svc := range []*Service{s, plain} {
		var evs []*pb.Event
		for i, d := range docs {
			c := now.Add(-time.Duration(i) * time.Hour).UnixMilli()
			evs = append(evs, &pb.Event{EventId: string(rune('a' + i)), ConversationId: "c", Role: "user", Text: d, CreatedAtMs: &c})
		}
		if _, err := svc.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: evs}); err != nil {
			t.Fatal(err)
		}
	}
	q := func(svc *Service, r *pb.SearchRequest) (*pb.SearchResponse, error) {
		r.Namespace = "ns"
		if r.TopK == 0 {
			r.TopK = 3
		}
		if r.Query == nil {
			r.Query = &pb.SearchRequest_Text{Text: "billing postgres database"}
		}
		return svc.Search(ctx, r)
	}
	// Default: on with a configured reranker and a text query.
	r, err := q(s, &pb.SearchRequest{})
	if err != nil || !r.Reranked || r.Hits[0].EventId != "b" || fr.docs != 4 {
		t.Fatalf("default rerank: %v %v docs=%d", r, err, fr.docs)
	}
	h := r.Hits[0]
	if h.RerankScore != 1 || math.Abs(float64(h.Relevance)-1/(1+math.Exp(-1))) > 1e-6 || h.Score != h.Relevance || r.Timings.RerankNs == 0 {
		t.Fatalf("scores: %+v", h)
	}
	for i := 1; i < len(r.Hits); i++ {
		if r.Hits[i-1].RerankScore < r.Hits[i].RerankScore || r.Hits[i].Relevance <= 0 {
			t.Fatalf("order/positivity: %v", r.Hits)
		}
	}
	// Explicit off; vector-only queries are not reranked by default.
	if r, _ := q(s, &pb.SearchRequest{Rerank: boolp(false)}); r.Reranked {
		t.Fatal("rerank=false still reranked")
	}
	vec := &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 1, 1, 1}}}
	if r, err := q(s, &pb.SearchRequest{Query: vec}); err != nil || r.Reranked {
		t.Fatalf("vector-only default: %v %v", r, err)
	}
	// Vector + query_text reranks against the text.
	if r, err := q(s, &pb.SearchRequest{Query: vec, QueryText: "lunch pizza friday", Mode: "dense"}); err != nil || !r.Reranked || r.Hits[0].EventId != "c" {
		t.Fatalf("vector+query_text: %v %v", r, err)
	}
	// Candidates: at least top_k; explicit value honoured; bounds.
	if _, err := q(s, &pb.SearchRequest{TopK: 5}); err != nil || fr.docs != 5 {
		t.Fatalf("candidates >= k: docs=%d %v", fr.docs, err)
	}
	if _, err := q(s, &pb.SearchRequest{RerankCandidates: 2, TopK: 1}); err != nil || fr.docs != 2 {
		t.Fatalf("explicit candidates: docs=%d %v", fr.docs, err)
	}
	if _, err := q(s, &pb.SearchRequest{RerankCandidates: 101}); KindOf(err) != KindInvalid {
		t.Fatalf("candidates bound: %v", err)
	}
	// Recency applies after reranking, on the positive relevance.
	r, _ = q(s, &pb.SearchRequest{RecencyHalfLifeDays: 1.0 / 24}) // halves every hour
	for _, h := range r.Hits {
		if h.Score > h.Relevance || h.Score <= 0 {
			t.Fatalf("recency after rerank: %+v", h)
		}
	}
	// Errors: explicit rerank without a reranker; explicit without text; provider failure.
	if _, err := q(plain, &pb.SearchRequest{Rerank: boolp(true)}); KindOf(err) != KindUnavailable ||
		!strings.Contains(err.Error(), "MEMORY_RERANK_PROVIDER") {
		t.Fatalf("no reranker: %v", err)
	}
	if r, err := q(plain, &pb.SearchRequest{}); err != nil || r.Reranked {
		t.Fatalf("plain default: %v %v", r, err)
	}
	if _, err := q(s, &pb.SearchRequest{Query: vec, Rerank: boolp(true)}); KindOf(err) != KindInvalid {
		t.Fatalf("rerank without text: %v", err)
	}
	fr.fail = true
	if _, err := q(s, &pb.SearchRequest{}); KindOf(err) != KindUnavailable || !strings.Contains(err.Error(), "reranker") {
		t.Fatalf("provider failure must not be skipped: %v", err)
	}
}

func boolp(b bool) *bool { return &b }
