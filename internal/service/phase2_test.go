package service

import (
	"context"
	"testing"
	"time"

	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func TestRecencySupersedeContext(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s := newTestService(t, Options{Now: func() time.Time { return now }})
	ctx := context.Background()
	at := func(days int) *int64 { v := now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli(); return &v }
	ev := func(id, text string, ord int64, days int, v []float32, sup ...string) *pb.Event {
		return &pb.Event{EventId: id, ConversationId: "c", Ordinal: ord, Role: "user", Text: text, CreatedAtMs: at(days),
			Chunks: []*pb.Chunk{{ByteStart: 0, ByteEnd: uint32(len(text)), TokenCount: 1, Vector: v}}, Supersedes: sup}
	}
	// "old" matches the query slightly better than "new", but is 300 days older.
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{
		ev("old", "deploy window is Monday", 1, 300, []float32{1, 0.05, 0, 0}),
		ev("mid", "unrelated lunch order", 2, 100, []float32{0, 0, 1, 0}),
		ev("new", "deploy window is Thursday", 3, 1, []float32{1, 0.2, 0, 0}),
	}}); err != nil {
		t.Fatal(err)
	}
	q := func(r *pb.SearchRequest) *pb.SearchResponse {
		t.Helper()
		r.Namespace, r.TopK = "ns", 3
		if r.Query == nil {
			r.Query = &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}
		}
		resp, err := s.Search(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	plain := q(&pb.SearchRequest{})
	if plain.Hits[0].EventId != "old" || plain.Hits[0].Relevance != plain.Hits[0].Score {
		t.Fatalf("without recency the closer match wins: %v", plain.Hits)
	}
	rec := q(&pb.SearchRequest{RecencyHalfLifeDays: 30})
	if rec.Hits[0].EventId != "new" {
		t.Fatalf("recency should prefer the newer note: %v", rec.Hits)
	}
	for _, h := range rec.Hits {
		if h.EventId == "old" && !(h.Score < h.Relevance*0.01) { // 300 days = 10 half-lives
			t.Fatalf("old decay: score %v relevance %v", h.Score, h.Relevance)
		}
	}
	// Supersede: the newer decision replaces the old one.
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{
		ev("final", "deploy window is Friday (final)", 4, 0, []float32{1, 0.1, 0, 0}, "new", "old"),
	}}); err != nil {
		t.Fatal(err)
	}
	cur := q(&pb.SearchRequest{})
	for _, h := range cur.Hits {
		if h.EventId == "old" || h.EventId == "new" {
			t.Fatalf("superseded returned: %v", cur.Hits)
		}
	}
	all := q(&pb.SearchRequest{IncludeSuperseded: true, Query: nil})
	sup := 0
	for _, h := range all.Hits {
		if h.SupersededBy == "final" {
			sup++
		}
	}
	if sup != 2 {
		t.Fatalf("include_superseded: %v", all.Hits)
	}
	// Context: neighbours of "mid" in the conversation (superseded skipped by default).
	c := q(&pb.SearchRequest{Context: 2, Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{0, 0, 1, 0}}}})
	if c.Hits[0].EventId != "mid" || len(c.Hits[0].Context) != 1 || c.Hits[0].Context[0].EventId != "final" ||
		c.Hits[0].Context[0].Position != 1 {
		t.Fatalf("context: %+v", c.Hits[0].Context)
	}
	// Validation.
	for _, bad := range []*pb.SearchRequest{{RecencyHalfLifeDays: -1}, {Context: 11}} {
		bad.Namespace, bad.TopK = "ns", 1
		bad.Query = &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}
		if _, err := s.Search(ctx, bad); KindOf(err) != KindInvalid {
			t.Errorf("want INVALID: %v", err)
		}
	}
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{ev("x", "y", 9, 0, []float32{1, 1, 1, 1}, "missing")}}); KindOf(err) != KindNotFound {
		t.Fatalf("unknown supersedes: %v", err)
	}
}
