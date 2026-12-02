package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

func newTestService(t *testing.T, o Options) *Service {
	t.Helper()
	db, err := memory.Open(memory.Options{Path: filepath.Join(t.TempDir(), "s.db"), Backend: memory.BackendCPU,
		Profile: &memory.Profile{ID: "p", Dim: 4, Provider: "precomputed", Model: "m", Revision: "1", Tokenizer: "t", Normalization: "l2-fp32"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return New(db, o)
}

func TestKindTable(t *testing.T) {
	want := map[Kind]struct {
		h int
		g codes.Code
	}{
		KindInvalid: {400, codes.InvalidArgument}, KindConflict: {409, codes.AlreadyExists},
		KindNotFound: {404, codes.NotFound}, KindResource: {429, codes.ResourceExhausted},
		KindUnavailable: {503, codes.Unavailable}, KindInternal: {500, codes.Internal},
	}
	for k, w := range want {
		if k.HTTPStatus() != w.h || k.GRPCCode() != w.g {
			t.Errorf("%s: http %d grpc %s", k, k.HTTPStatus(), k.GRPCCode())
		}
	}
	native := map[memory.Status]Kind{
		memory.StatusInvalid: KindInvalid, memory.StatusConflict: KindConflict, memory.StatusNotFound: KindNotFound,
		memory.StatusResource: KindResource, memory.StatusUnavailable: KindUnavailable, memory.StatusIO: KindInternal,
		memory.StatusCorrupt: KindInternal, memory.StatusInternal: KindInternal,
	}
	for st, k := range native {
		if got := KindOf(Classify(&memory.Error{Status: st, Message: "x"})); got != k {
			t.Errorf("%s -> %s, want %s", st, got, k)
		}
	}
	if KindOf(Classify(errors.New("boom"))) != KindInternal || KindOf(Classify(context.DeadlineExceeded)) != KindDeadline {
		t.Error("generic classification")
	}
	if http.StatusText(KindInternal.HTTPStatus()) == "" {
		t.Error("status text")
	}
}

func TestAdmissionAndDrain(t *testing.T) {
	s := newTestService(t, Options{MaxInFlight: 1, MaxQueue: 1})
	ctx := context.Background()
	rel1, err := s.admit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Second caller queues; third is rejected.
	got := make(chan error, 1)
	go func() {
		rel, err := s.admit(ctx)
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := s.admit(ctx); KindOf(err) != KindResource {
		t.Fatalf("want RESOURCE, got %v", err)
	}
	// Drain waits for in-flight work.
	drained := make(chan error, 1)
	go func() { drained <- s.Drain(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-drained:
		t.Fatal("drain returned with work in flight")
	default:
	}
	if _, err := s.admit(ctx); KindOf(err) != KindUnavailable {
		t.Fatalf("want UNAVAILABLE while draining, got %v", err)
	}
	if err := s.Ready(ctx); KindOf(err) != KindUnavailable {
		t.Fatalf("readiness while draining: %v", err)
	}
	rel1()
	if err := <-got; err != nil {
		t.Fatalf("queued caller: %v", err)
	}
	select {
	case err := <-drained:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("drain did not finish")
	}
}

func TestCancelBeforeNativeDispatch(t *testing.T) {
	s := newTestService(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Search(ctx, &pb.SearchRequest{Namespace: "n", TopK: 1,
		Query: &pb.SearchRequest_Vector{Vector: &pb.Vector{Values: []float32{1, 0, 0, 0}}}})
	if KindOf(err) != KindCanceled {
		t.Fatalf("want CANCELLED, got %v", err)
	}
	st, _ := s.db.Stats()
	if st.Searches != 0 {
		t.Fatalf("native search ran after cancellation")
	}
}
