package service

import (
	"context"
	"strings"
	"testing"

	"github.com/greenthread-ai/memorydb/internal/embed"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// fakeEmbedder: one token per word; vector = bag of 4 hashed buckets.
type fakeEmbedder struct{ kinds []embed.Kind }

func (f *fakeEmbedder) Embed(_ context.Context, k embed.Kind, texts []string) ([][]float32, error) {
	f.kinds = append(f.kinds, k)
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, 4)
		for _, w := range strings.Fields(strings.ToLower(t)) {
			v[len(w)%4]++
		}
		v[3] += 0.01
		out[i] = v
	}
	return out, nil
}

func (f *fakeEmbedder) Chunk(ctx context.Context, text string, max int) ([]embed.Span, error) {
	return embed.ChunkText(ctx, text, max, func(_ context.Context, s string) (int, error) { return len(strings.Fields(s)), nil })
}

func (f *fakeEmbedder) Tokenizer() string { return "fake-words" }

func TestTextAppendAndSearch(t *testing.T) {
	fe := &fakeEmbedder{}
	s := newTestService(t, Options{Embedder: fe})
	ctx := context.Background()
	long := strings.Repeat("word ", 600) + "tail"
	resp, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{
		{EventId: "short", ConversationId: "c", Role: "user", Text: "hello there"},
		{EventId: "long", ConversationId: "c", Role: "user", Text: long},
		{EventId: "empty", ConversationId: "c", Role: "system", Text: ""},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(resp.Results[1].ChunkIds); n != 3 { // 601 words -> 256+256+89
		t.Fatalf("long event chunks = %d", n)
	}
	if len(resp.Results[2].ChunkIds) != 0 {
		t.Fatal("empty event must have no chunks")
	}
	if fe.kinds[0] != embed.Document {
		t.Fatal("documents must use document embeddings")
	}
	sr, err := s.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 10, Query: &pb.SearchRequest_Text{Text: "hello there"}})
	if err != nil {
		t.Fatal(err)
	}
	if fe.kinds[len(fe.kinds)-1] != embed.Query || len(sr.Hits) != 4 || sr.Timings.EmbedNs == 0 {
		t.Fatalf("text search: %+v", sr)
	}
	// Raw bytes preserved across chunk boundaries.
	var got strings.Builder
	for _, h := range sr.Hits {
		if h.EventId == "long" {
			if long[h.ByteStart:h.ByteEnd] != h.Text {
				t.Fatalf("span mismatch")
			}
			got.WriteString(h.Text)
		}
	}
	if got.Len() != len(long) {
		t.Fatalf("chunks do not cover the text: %d vs %d", got.Len(), len(long))
	}
	st, _ := s.db.Stats()
	if st.Vectors != 4 {
		t.Fatalf("vectors %d", st.Vectors)
	}
}
