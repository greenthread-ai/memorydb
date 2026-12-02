package memory

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testDim = 8

func testProfile() *Profile {
	return &Profile{ID: "p1", Dim: testDim, Provider: "synthetic", Model: "m", Revision: "1",
		Tokenizer: "t", Normalization: "l2-fp32"}
}

func openTest(t *testing.T, b Backend) *DB {
	t.Helper()
	db, err := Open(Options{Path: filepath.Join(t.TempDir(), "m.db"), Backend: b, Profile: testProfile()})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func vec(seed int) []float32 {
	v := make([]float32, testDim)
	for i := range v {
		v[i] = float32(math.Sin(float64(seed*testDim + i + 1)))
	}
	return v
}

func event(ns, id string, seed int) Event {
	text := []byte("héllo wörld, raw text")
	return Event{Namespace: ns, EventID: id, ConversationID: "c", Ordinal: int64(seed), Role: "user",
		Text: text, CreatedAtMs: 1, Tokenizer: "t", ProfileID: "p1",
		Chunks: []Chunk{{0, 6, 2, vec(seed)}, {7, uint32(len(text)), 3, vec(seed + 1000)}}}
}

func backends(t *testing.T) []Backend {
	bs := []Backend{BackendCPURef, BackendCPU, BackendAuto}
	if db, err := Open(Options{Path: filepath.Join(t.TempDir(), "probe.db"), Backend: BackendMetal, Profile: testProfile()}); err == nil {
		db.Close()
		bs = append(bs, BackendMetal)
	}
	return bs
}

func TestRoundTrip(t *testing.T) {
	for _, b := range backends(t) {
		db := openTest(t, b)
		res, err := db.Append([]Event{event("ns", "e1", 1), event("ns", "e2", 2), event("other", "e1", 3)})
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		if len(res) != 3 || res[0].ChunkCount != 2 || res[0].Replayed {
			t.Fatalf("bad results %+v", res)
		}
		r, err := db.Search(SearchRequest{Namespace: "ns", Query: vec(1001), TopK: 10})
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		if len(r.Hits) != 4 || r.Eligible != 4 {
			t.Fatalf("hits=%d eligible=%d", len(r.Hits), r.Eligible)
		}
		h := r.Hits[0]
		if h.ChunkID != res[0].FirstChunkID+1 || h.EventID != "e1" || h.Namespace != "ns" || string(h.Span) != "wörld, raw text" {
			t.Fatalf("bad top hit %+v", h)
		}
		if math.Abs(float64(h.Score)-1) > 1e-5 {
			t.Fatalf("score %v", h.Score)
		}
		for _, h := range r.Hits {
			if h.Namespace != "ns" {
				t.Fatalf("namespace leak: %+v", h)
			}
		}
		// Replay and conflict.
		again, err := db.Append([]Event{event("ns", "e1", 1)})
		if err != nil || !again[0].Replayed || again[0].EventPK != res[0].EventPK {
			t.Fatalf("replay: %v %+v", err, again)
		}
		bad := event("ns", "e1", 1)
		bad.Text = []byte("héllo wörld, RAW text")
		if _, err := db.Append([]Event{bad}); StatusOf(err) != StatusConflict {
			t.Fatalf("want conflict, got %v", err)
		}
		if err := db.Delete("ns", "e2"); err != nil {
			t.Fatal(err)
		}
		if err := db.Delete("ns", "e2"); StatusOf(err) != StatusNotFound {
			t.Fatalf("want not found, got %v", err)
		}
		st, err := db.Stats()
		if err != nil || st.Events != 2 || st.Vectors != 4 || st.Dim != testDim {
			t.Fatalf("stats %v %+v", err, st)
		}
		t.Logf("backend=%s effective=%s reason=%q", st.Backend, r.Backend, st.BackendReason)
	}
}

func TestValidation(t *testing.T) {
	db := openTest(t, BackendCPU)
	cases := []func() error{
		func() error { _, err := db.Search(SearchRequest{Namespace: "ns", Query: vec(1), TopK: 0}); return err },
		func() error {
			_, err := db.Search(SearchRequest{Namespace: "ns", Query: vec(1), TopK: 101})
			return err
		},
		func() error { _, err := db.Search(SearchRequest{Namespace: "", Query: vec(1), TopK: 1}); return err },
		func() error {
			_, err := db.Search(SearchRequest{Namespace: "n\x00s", Query: vec(1), TopK: 1})
			return err
		},
		func() error {
			_, err := db.Search(SearchRequest{Namespace: "ns", Query: vec(1)[:3], TopK: 1})
			return err
		},
		func() error {
			e := event("ns", "x", 1)
			e.Chunks[0].Vector = vec(1)[:3]
			_, err := db.Append([]Event{e})
			return err
		},
		func() error {
			e := event("ns", "x", 1)
			e.Chunks[0].Vector = make([]float32, testDim)
			_, err := db.Append([]Event{e})
			return err
		},
		func() error {
			e := event("ns", "x", 1)
			e.Text = []byte{0xff}
			_, err := db.Append([]Event{e})
			return err
		},
		func() error { _, err := db.Append(nil); return err },
	}
	for i, c := range cases {
		if st := StatusOf(c()); st != StatusInvalid {
			t.Errorf("case %d: want INVALID, got %s", i, st)
		}
	}
}

func TestBudgetAndBackupAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "b.db")
	// 512 KiB: an empty snapshot reserves ~220 KiB of delta capacity at 8 dims.
	db, err := Open(Options{Path: path, Backend: BackendCPU, Profile: testProfile(), MaxNativeBytes: 512 << 10})
	if err != nil {
		t.Fatal(err)
	}
	var evs []Event
	for i := 0; i < 10000; i++ { // 20000 vectors: well over the budget
		e := event("ns", fmt.Sprintf("e%d", i), i)
		evs = append(evs, e)
	}
	if _, err := db.Append(evs); StatusOf(err) != StatusResource {
		t.Fatalf("want RESOURCE, got %v", err)
	}
	if _, err := db.Append(evs[:2]); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "backup.db")
	if err := db.Backup(dest); err != nil {
		t.Fatal(err)
	}
	if err := db.Backup(dest); StatusOf(err) != StatusConflict {
		t.Fatalf("want conflict, got %v", err)
	}
	db.Close()
	if _, err := db.Stats(); !errors.Is(err, ErrClosed) {
		t.Fatalf("want closed, got %v", err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal(err)
	}
	b, err := Open(Options{Path: dest})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	st, _ := b.Stats()
	if st.Events != 2 || st.ProfileID != "p1" {
		t.Fatalf("backup stats %+v", st)
	}
}

func TestSearchModes(t *testing.T) {
	for _, b := range backends(t) {
		db := openTest(t, b)
		if _, err := db.Append([]Event{event("ns", "e1", 1), event("ns", "e2", 2), event("other", "e3", 3)}); err != nil {
			t.Fatal(err)
		}
		// Lexical: exact words, no vector needed; "wörld" matches via accent folding.
		r, err := db.Search(SearchRequest{Namespace: "ns", Mode: ModeLexical, Text: "world", TopK: 10})
		if err != nil {
			t.Fatalf("%v lexical: %v", b, err)
		}
		if len(r.Hits) != 2 || r.Backend != "lexical" || r.Hits[0].LexicalRank != 1 || r.Hits[0].DenseRank != 0 {
			t.Fatalf("%v lexical hits %+v backend %s", b, r.Hits, r.Backend)
		}
		for _, h := range r.Hits {
			if h.Namespace != "ns" || !strings.Contains(string(h.Span), "wörld") {
				t.Fatalf("lexical hit %+v", h)
			}
		}
		// Hybrid: fused ranking; the exact-vector chunk that also matches the text ranks first.
		r, err = db.Search(SearchRequest{Namespace: "ns", Mode: ModeHybrid, Query: vec(1001), Text: "raw text", TopK: 4})
		if err != nil {
			t.Fatalf("%v hybrid: %v", b, err)
		}
		if len(r.Hits) == 0 || r.Hits[0].DenseRank != 1 || r.Hits[0].LexicalRank == 0 || string(r.Hits[0].Span) != "wörld, raw text" {
			t.Fatalf("%v hybrid top %+v", b, r.Hits)
		}
		if r.Timings.Lexical <= 0 {
			t.Fatal("lexical timing missing")
		}
	}
	db := openTest(t, BackendCPU)
	for _, req := range []SearchRequest{
		{Namespace: "ns", Mode: ModeLexical, TopK: 1},                       // no text
		{Namespace: "ns", Mode: ModeHybrid, Text: "x", TopK: 1},             // no vector
		{Namespace: "ns", Mode: ModeLexical, Text: "a\x00b", TopK: 1},       // NUL
		{Namespace: "ns", Mode: ModeLexical, Text: "!!! ???", TopK: 1},      // no searchable words
		{Namespace: "ns", Mode: Mode(9), Query: vec(1), Text: "x", TopK: 1}, // unknown mode
	} {
		if _, err := db.Search(req); StatusOf(err) != StatusInvalid {
			t.Errorf("%+v: want INVALID, got %v", req, err)
		}
	}
	if m, err := ParseMode("hybrid"); err != nil || m != ModeHybrid || m.String() != "hybrid" {
		t.Fatal("ParseMode")
	}
	if _, err := ParseMode("fuzzy"); StatusOf(err) != StatusInvalid {
		t.Fatal("ParseMode accepted fuzzy")
	}
}

func TestSupersedeAndWindow(t *testing.T) {
	db := openTest(t, BackendCPU)
	mk := func(id string, ord int64, text string, seed int, sup ...string) Event {
		b := []byte(text)
		return Event{Namespace: "ns", EventID: id, ConversationID: "c", Ordinal: ord, Role: "user", Text: b, CreatedAtMs: ord,
			Tokenizer: "t", ProfileID: "p1", Chunks: []Chunk{{0, uint32(len(b)), 2, vec(seed)}}, Supersedes: sup}
	}
	if _, err := db.Append([]Event{mk("a", 1, "prefers tea", 1), mk("b", 2, "meeting notes", 2), mk("c", 3, "prefers coffee", 3, "a")}); err != nil {
		t.Fatal(err)
	}
	r, err := db.Search(SearchRequest{Namespace: "ns", Mode: ModeLexical, Text: "prefers", TopK: 10})
	if err != nil || len(r.Hits) != 1 || r.Hits[0].EventID != "c" {
		t.Fatalf("superseded not hidden: %+v %v", r, err)
	}
	r, _ = db.Search(SearchRequest{Namespace: "ns", Mode: ModeLexical, Text: "prefers", TopK: 10, IncludeSuperseded: true})
	if len(r.Hits) != 2 {
		t.Fatalf("include_superseded: %+v", r.Hits)
	}
	for _, h := range r.Hits {
		if (h.EventID == "a") != (h.SupersededBy == "c") {
			t.Fatalf("superseded_by %+v", h)
		}
	}
	if _, err := db.Append([]Event{mk("d", 4, "x", 4, "nope")}); StatusOf(err) != StatusNotFound {
		t.Fatalf("unknown supersedes: %v", err)
	}
	w, err := db.ConversationWindow("ns", "b", 1, 1, false)
	if err != nil || len(w) != 1 || w[0].EventID != "c" || w[0].Position != 1 || string(w[0].Text) != "prefers coffee" {
		t.Fatalf("window (a hidden) %+v %v", w, err)
	}
	w, _ = db.ConversationWindow("ns", "b", 1, 1, true)
	if len(w) != 2 || w[0].EventID != "a" || w[0].Position != -1 || w[0].SupersededBy != "c" {
		t.Fatalf("window incl. superseded %+v", w)
	}
	if _, err := db.ConversationWindow("ns", "b", 11, 0, false); StatusOf(err) != StatusInvalid {
		t.Fatal("window limit")
	}
	if _, err := db.ConversationWindow("ns", "zzz", 1, 1, false); StatusOf(err) != StatusNotFound {
		t.Fatal("window not found")
	}
}

func TestHygiene(t *testing.T) {
	db := openTest(t, BackendCPU)
	const t0 = int64(1767225600000)
	o := AppendOptions{Writer: "alice", NowMs: t0, MaxEvents: 2, MaxBytesPerDay: 1 << 20, Dedupe: true}
	a := event("ns", "a", 1)
	a.ExpiresAtMs = t0 + 100
	res, err := db.AppendWith([]Event{a}, o)
	if err != nil || res[0].Duplicate {
		t.Fatalf("append: %+v %v", res, err)
	}
	b := event("ns", "b", 2) // same role and text as a
	res, err = db.AppendWith([]Event{b}, o)
	if err != nil || !res[0].Duplicate || res[0].DuplicateOf != "a" || res[0].EventPK != 1 || res[0].ChunkCount != 2 {
		t.Fatalf("dedupe: %+v %v", res, err)
	}
	c := event("ns", "c", 3)
	c.Text = []byte("different text entirely")
	c.Chunks[1].ByteEnd = uint32(len(c.Text))
	if _, err := db.AppendWith([]Event{c}, o); err != nil {
		t.Fatal(err)
	}
	d := event("ns", "d", 4)
	d.Text = []byte("third text, over quota")
	d.Chunks[1].ByteEnd = uint32(len(d.Text))
	if _, err := db.AppendWith([]Event{d}, o); StatusOf(err) != StatusResource || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("quota: %v", err)
	}
	if n, by, err := db.WriterUsage("alice", t0); err != nil || n != 2 || by == 0 {
		t.Fatalf("usage %d %d %v", n, by, err)
	}
	if _, _, err := db.WriterUsage("", t0); StatusOf(err) != StatusInvalid {
		t.Fatalf("empty writer: %v", err)
	}
	if _, err := db.AppendWith([]Event{d}, AppendOptions{MaxEvents: 1}); StatusOf(err) != StatusInvalid {
		t.Fatalf("quota without writer: %v", err)
	}
	n, next, err := db.DeleteExpired(t0+100, 0)
	if err != nil || n != 1 || next != 0 {
		t.Fatalf("expire: %d %d %v", n, next, err)
	}
	r, err := db.Search(SearchRequest{Namespace: "ns", Query: vec(1), TopK: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range r.Hits {
		if h.EventID == "a" {
			t.Fatal("expired event returned")
		}
	}
}
