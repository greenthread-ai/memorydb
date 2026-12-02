package service

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func TestGRPC(t *testing.T) {
	s := newTestService(t, Options{})
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	pb.RegisterMemoryServiceServer(srv, &GRPC{S: s})
	go srv.Serve(lis)
	defer srv.Stop()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := pb.NewMemoryServiceClient(conn)
	ctx := context.Background()
	created := int64(5)
	ev := &pb.Event{EventId: "e1", ConversationId: "c", Role: "user", Text: "hello world", CreatedAtMs: &created,
		Chunks: []*pb.Chunk{{ByteStart: 0, ByteEnd: 5, TokenCount: 1, Vector: []float32{1, 0, 0, 0}}}}
	ar, err := c.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{ev}})
	if err != nil || len(ar.Results) != 1 || len(ar.Results[0].ChunkIds) != 1 {
		t.Fatalf("append %v %v", ar, err)
	}
	sr, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 3,
		Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}})
	if err != nil || len(sr.Hits) != 1 || sr.Hits[0].Text != "hello" || sr.Hits[0].ChunkId != ar.Results[0].ChunkIds[0] {
		t.Fatalf("search %v %v", sr, err)
	}
	codeOf := func(err error) codes.Code { return status.Code(err) }
	ev2 := proto.Clone(ev).(*pb.Event)
	ev2.Text = "HELLO world"
	if _, err := c.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{ev2}}); codeOf(err) != codes.AlreadyExists {
		t.Errorf("conflict: %v", err)
	}
	if _, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 0,
		Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}}); codeOf(err) != codes.InvalidArgument {
		t.Errorf("invalid: %v", err)
	}
	if _, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 1, Query: &pb.SearchRequest_Text{Text: "hi"}}); codeOf(err) != codes.Unavailable {
		t.Errorf("text without provider: %v", err)
	}
	lr, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 3, Mode: "lexical", Query: &pb.SearchRequest_Text{Text: "hello"}})
	if err != nil || lr.Mode != "lexical" || len(lr.Hits) != 1 || lr.Hits[0].LexicalRank != 1 || lr.Hits[0].Text != "hello" {
		t.Fatalf("grpc lexical %v %v", lr, err)
	}
	if _, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 1, Mode: "fuzzy", Query: &pb.SearchRequest_Text{Text: "hi"}}); codeOf(err) != codes.InvalidArgument {
		t.Errorf("bad mode: %v", err)
	}
	// Phase 2 over gRPC: supersede, include_superseded, context, recency.
	created2 := int64(6)
	ev3 := &pb.Event{EventId: "e3", ConversationId: "c", Ordinal: 2, Role: "user", Text: "hello again", CreatedAtMs: &created2,
		Supersedes: []string{"e1"}, Chunks: []*pb.Chunk{{ByteStart: 0, ByteEnd: 5, TokenCount: 1, Vector: []float32{1, 0.1, 0, 0}}}}
	if _, err := c.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{ev3}}); err != nil {
		t.Fatal(err)
	}
	vq := &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}
	sr2, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 5, Query: vq})
	if err != nil || len(sr2.Hits) != 1 || sr2.Hits[0].EventId != "e3" {
		t.Fatalf("grpc supersede hides e1: %v %v", sr2, err)
	}
	sr3, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 5, Query: vq, IncludeSuperseded: true, Context: 1,
		RecencyHalfLifeDays: 7})
	if err != nil || len(sr3.Hits) != 2 {
		t.Fatalf("grpc include_superseded: %v %v", sr3, err)
	}
	for _, h := range sr3.Hits {
		if h.EventId == "e1" && (h.SupersededBy != "e3" || len(h.Context) != 1 || h.Context[0].EventId != "e3") {
			t.Fatalf("grpc e1 hit: %v", h)
		}
	}
	if _, err := c.Search(ctx, &pb.SearchRequest{Namespace: "ns", TopK: 1, Query: vq, Context: 11}); codeOf(err) != codes.InvalidArgument {
		t.Errorf("context limit: %v", err)
	}
	if _, err := c.DeleteEvent(ctx, &pb.DeleteEventRequest{Namespace: "ns", EventId: "e3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeleteEvent(ctx, &pb.DeleteEventRequest{Namespace: "ns", EventId: "nope"}); codeOf(err) != codes.NotFound {
		t.Errorf("not found: %v", err)
	}
	if _, err := c.Backup(ctx, &pb.BackupRequest{}); codeOf(err) != codes.Unavailable {
		t.Errorf("backup disabled: %v", err)
	}
	st, err := c.Stats(ctx, &pb.StatsRequest{})
	if err != nil || st.Events != 1 || st.AbiVersion != 7 {
		t.Fatalf("stats %v %v", st, err)
	}
	if _, err := c.DeleteEvent(ctx, &pb.DeleteEventRequest{Namespace: "ns", EventId: "e1"}); err != nil {
		t.Fatal(err)
	}
}

func TestGRPCBackupDir(t *testing.T) {
	dir := t.TempDir()
	s := newTestService(t, Options{BackupDir: dir})
	r, err := s.Backup(context.Background(), &pb.BackupRequest{})
	if err != nil || r.FileName == "" {
		t.Fatalf("backup %v %v", r, err)
	}
}
