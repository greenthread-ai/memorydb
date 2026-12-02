package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/greenthread-ai/memorydb/internal/auth"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func hev(id, role, text string, ttl uint64) *pb.Event {
	return &pb.Event{EventId: id, ConversationId: "c", Role: role, Text: text, TtlSeconds: ttl,
		Chunks: []*pb.Chunk{{ByteStart: 0, ByteEnd: uint32(len(text)), TokenCount: 1, Vector: []float32{1, 0, 0, 0}}}}
}

func ids(t *testing.T, s *Service, ctx context.Context, ns string) map[string]bool {
	t.Helper()
	r, err := s.Search(ctx, &pb.SearchRequest{Namespace: ns, TopK: 50,
		Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	m := map[string]bool{}
	for _, h := range r.Hits {
		m[h.EventId] = true
	}
	return m
}

func TestTTLNeverReturnedAfterExpiry(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	s := newTestService(t, Options{Now: clk.Now})
	ctx := context.Background()
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{
		hev("short", "user", "short lived", 60), hev("long", "user", "long lived", 3600), hev("forever", "user", "kept", 0)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{hev("x", "user", "x", MaxTTLSeconds+1)}}); KindOf(err) != KindInvalid {
		t.Fatalf("ttl bound: %v", err)
	}
	if got := ids(t, s, ctx, "ns"); !got["short"] || !got["long"] || !got["forever"] {
		t.Fatalf("before expiry: %v", got)
	}
	clk.Advance(59 * time.Second)
	if got := ids(t, s, ctx, "ns"); !got["short"] {
		t.Fatalf("one second before expiry: %v", got)
	}
	clk.Advance(time.Second) // exactly at expiry: gone, with no background sweeper running
	if got := ids(t, s, ctx, "ns"); got["short"] || !got["long"] || !got["forever"] {
		t.Fatalf("at expiry: %v", got)
	}
	// A later append with an earlier expiry than the known next one is honoured.
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{hev("blink", "user", "blink", 1)}}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if got := ids(t, s, ctx, "ns"); got["blink"] || !got["long"] {
		t.Fatalf("earlier expiry: %v", got)
	}
	clk.Advance(time.Hour)
	if got := ids(t, s, ctx, "ns"); got["long"] || !got["forever"] {
		t.Fatalf("after long expiry: %v", got)
	}
	st, err := s.Stats(ctx, &pb.StatsRequest{})
	if err != nil || st.Events != 1 {
		t.Fatalf("stats after expiry: %v %v", st, err)
	}
}

func TestSweeperDeletesInBackground(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	s := newTestService(t, Options{Now: clk.Now})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{hev("a", "user", "a", 10)}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.RunSweeper(ctx, 5*time.Millisecond); close(done) }()
	clk.Advance(10 * time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := s.Stats(ctx, &pb.StatsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if st.Events == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sweeper did not delete the expired event")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestDedupeService(t *testing.T) {
	s := newTestService(t, Options{})
	ctx := context.Background()
	r, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Dedupe: true, Events: []*pb.Event{hev("a", "alice", "same", 0)}})
	if err != nil || r.Results[0].Duplicate {
		t.Fatalf("%v %v", r, err)
	}
	r, err = s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Dedupe: true, Events: []*pb.Event{hev("b", "alice", "same", 0)}})
	if err != nil || !r.Results[0].Duplicate || r.Results[0].DuplicateOf != "a" {
		t.Fatalf("duplicate: %v %v", r, err)
	}
	r, err = s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{hev("c", "alice", "same", 0)}})
	if err != nil || r.Results[0].Duplicate {
		t.Fatalf("dedupe off stores: %v %v", r, err)
	}
}

func TestQuotas(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 23, 59, 0, 0, time.UTC)}
	s := newTestService(t, Options{Now: clk.Now, QuotaMaxEvents: 2, QuotaBytesPerDay: 10})
	ctx := context.Background()
	put := func(ctx context.Context, id, text string) error {
		_, err := s.Append(ctx, &pb.AppendRequest{Namespace: "ns", Events: []*pb.Event{hev(id, "user", text, 0)}})
		return err
	}
	// Raw API with auth off: no writer, no quota.
	for i, id := range []string{"r1", "r2", "r3"} {
		if err := put(ctx, id, "0123456789ab"); err != nil {
			t.Fatalf("anonymous write %d: %v", i, err)
		}
	}
	alice := WithWriter(ctx, "alice")
	if err := put(alice, "a1", "01234567"); err != nil {
		t.Fatal(err)
	}
	if err := put(alice, "a2", "0123"); KindOf(err) != KindResource {
		t.Fatalf("byte quota: %v", err)
	}
	if err := put(WithWriter(ctx, "bob"), "b1", "01234567"); err != nil {
		t.Fatalf("other agent: %v", err)
	}
	clk.Advance(2 * time.Minute) // next UTC day: bytes reset, event count holds
	if err := put(alice, "a2", "0123"); err != nil {
		t.Fatal(err)
	}
	if err := put(alice, "a3", "0"); KindOf(err) != KindResource {
		t.Fatalf("event quota: %v", err)
	}

	// Auth on: the token's agent is the writer (WithWriter is ignored) and
	// the token entry's limits override the defaults.
	sa := newTestService(t, Options{Now: clk.Now, AuthRequired: true, QuotaMaxEvents: 1})
	big := auth.WithIdentity(WithWriter(ctx, "alice"), &auth.Identity{Agent: "carol", Entry: auth.Entry{Agent: "carol", MaxEvents: 3}})
	small := auth.WithIdentity(ctx, &auth.Identity{Agent: "dan", Entry: auth.Entry{Agent: "dan"}})
	for i, id := range []string{"c1", "c2", "c3"} {
		if _, err := sa.Append(big, &pb.AppendRequest{Namespace: "agent/carol", Events: []*pb.Event{hev(id, "user", id, 0)}}); err != nil {
			t.Fatalf("carol %d: %v", i, err)
		}
	}
	if _, err := sa.Append(big, &pb.AppendRequest{Namespace: "agent/carol", Events: []*pb.Event{hev("c4", "user", "c4", 0)}}); KindOf(err) != KindResource {
		t.Fatalf("token override limit: %v", err)
	}
	if _, err := sa.Append(small, &pb.AppendRequest{Namespace: "agent/dan", Events: []*pb.Event{hev("d1", "user", "d1", 0)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Append(small, &pb.AppendRequest{Namespace: "agent/dan", Events: []*pb.Event{hev("d2", "user", "d2", 0)}}); KindOf(err) != KindResource {
		t.Fatalf("default limit with auth: %v", err)
	}
}
