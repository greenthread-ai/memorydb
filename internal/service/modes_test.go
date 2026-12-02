package service

import (
	"context"
	"strings"
	"testing"

	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func TestSearchModeResolution(t *testing.T) {
	ctx := context.Background()
	withEmb := newTestService(t, Options{Embedder: &fakeEmbedder{}})
	noEmb := newTestService(t, Options{})
	for _, s := range []*Service{withEmb, noEmb} {
		created := int64(1)
		_, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{{
			EventId: "e1", ConversationId: "c", Role: "user", Text: "deploy token QX-4417 rotated", CreatedAtMs: &created,
			Chunks: []*pb.Chunk{{ByteStart: 0, ByteEnd: 28, TokenCount: 4, Vector: []float32{1, 2, 3, 4}}}}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	text := func(q, mode string) *pb.SearchRequest {
		return &pb.SearchRequest{Namespace: "ns", TopK: 5, Mode: mode, Query: &pb.SearchRequest_Text{Text: q}}
	}
	vector := func(mode, qt string) *pb.SearchRequest {
		return &pb.SearchRequest{Namespace: "ns", TopK: 5, Mode: mode, QueryText: qt,
			Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 2, 3, 4}}}}
	}
	cases := []struct {
		name     string
		svc      *Service
		req      *pb.SearchRequest
		wantMode string
		wantKind Kind
	}{
		{"text defaults to dense", withEmb, text("QX-4417", ""), "dense", -1},
		{"text hybrid on request", withEmb, text("QX-4417", "hybrid"), "hybrid", -1},
		{"vector defaults to dense", withEmb, vector("", ""), "dense", -1},
		{"vector + query_text defaults to dense", withEmb, vector("", "token"), "dense", -1},
		{"lexical needs no embedder", noEmb, text("QX-4417", "lexical"), "lexical", -1},
		{"lexical with vector + query_text", noEmb, vector("lexical", "rotated"), "lexical", -1},
		{"hybrid vector + text needs no embedder", noEmb, vector("hybrid", "token"), "hybrid", -1},
		{"text default without embedder", noEmb, text("token", ""), "", KindUnavailable},
		{"dense text without embedder", noEmb, text("token", "dense"), "", KindUnavailable},
		{"lexical vector without query_text", noEmb, vector("lexical", ""), "", KindInvalid},
		{"unknown mode", withEmb, text("x", "fuzzy"), "", KindInvalid},
		{"oversized text", withEmb, text(strings.Repeat("a ", 3000), "lexical"), "", KindInvalid},
	}
	for _, c := range cases {
		resp, err := c.svc.Search(ctx, c.req)
		if c.wantKind >= 0 {
			if KindOf(err) != c.wantKind {
				t.Errorf("%s: want %s, got %v", c.name, c.wantKind, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if resp.Mode != c.wantMode || len(resp.Hits) != 1 || resp.Hits[0].EventId != "e1" {
			t.Errorf("%s: mode %q hits %v", c.name, resp.Mode, resp.Hits)
			continue
		}
		h := resp.Hits[0]
		switch c.wantMode {
		case "lexical":
			if h.LexicalRank != 1 || h.DenseRank != 0 || resp.Timings.LexicalNs == 0 {
				t.Errorf("%s: ranks %+v", c.name, h)
			}
		case "hybrid":
			if h.LexicalRank != 1 || h.DenseRank != 1 {
				t.Errorf("%s: ranks %+v", c.name, h)
			}
		case "dense":
			if h.DenseRank != 1 || h.LexicalRank != 0 {
				t.Errorf("%s: ranks %+v", c.name, h)
			}
		}
	}
	// The unavailable message points at the lexical mode.
	_, err := noEmb.Search(ctx, text("token", ""))
	if err == nil || !strings.Contains(err.Error(), "lexical") {
		t.Errorf("unavailable message should suggest lexical: %v", err)
	}
}
