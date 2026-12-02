// Package service holds the business logic shared by HTTP, gRPC and the
// CLI: validation, provider orchestration, bounded admission and the call
// into the native engine. Transports only decode, call and encode.
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/greenthread-ai/memorydb/bindings/go/memory"
	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/embed"
	"github.com/greenthread-ai/memorydb/internal/rerank"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// authorize checks the caller's identity when auth is required: it must be
// authenticated, may only use its own namespaces, and must not be read-only
// for writes. With auth off it allows everything (single trust domain).
func (s *Service) authorize(ctx context.Context, namespace string, write bool) error {
	if !s.authReq {
		return nil
	}
	id := auth.FromContext(ctx)
	if id == nil {
		return errf(KindUnauthenticated, "a bearer token is required (Authorization: Bearer <token>)")
	}
	if write && id.ReadOnly {
		return errf(KindPermissionDenied, "agent %s is read-only", id.Agent)
	}
	if namespace != "" && !id.CanAccess(namespace) {
		return errf(KindPermissionDenied, "agent %s may not access namespace %q", id.Agent, namespace)
	}
	return nil
}

// AuthRequired reports whether calls need an authenticated identity.
func (s *Service) AuthRequired() bool { return s.authReq }

// MaxEventsPerAppend bounds one Append batch.
const MaxEventsPerAppend = 10000

// Options configures a Service.
type Options struct {
	Embedder embed.Embedder  // nil = precomputed vectors only
	Reranker rerank.Reranker // nil = no reranking
	// AuthRequired: every call must carry an auth.Identity in its context
	// (set by the HTTP/gRPC front ends from a bearer token); namespaces are
	// authorised per identity. False keeps the single-trust-domain behaviour.
	AuthRequired bool
	// RerankCandidates is the default number of top candidates reranked (30).
	RerankCandidates int
	Logger           *slog.Logger
	MaxInFlight      int    // concurrent native calls admitted
	MaxQueue         int    // callers allowed to wait for a slot
	BackupDir        string // "" disables the Backup RPC
	Now              func() time.Time
	// Per-agent quota defaults (0 = unlimited); a token entry's non-zero
	// max_events / max_bytes_per_day override them. They apply to writes
	// with a known agent: the token's (auth on) or WithWriter (MCP).
	QuotaMaxEvents   uint64
	QuotaBytesPerDay uint64
}

// Service is safe for concurrent use.
type Service struct {
	db          *memory.DB
	emb         embed.Embedder
	rr          rerank.Reranker
	rerankCands int
	authReq     bool
	log         *slog.Logger
	sem         chan struct{}
	waiting     atomic.Int64
	maxQueue    int64
	draining    atomic.Bool
	inflight    sync.WaitGroup
	mu          sync.Mutex // guards inflight.Add against Drain
	backup      string
	now         func() time.Time
	quotaEvents uint64
	quotaBytes  uint64
	expMu       sync.Mutex   // serialises sweeps with noteExpiry
	nextExp     atomic.Int64 // earliest stored expiry (ms); 0 none; expiryUnknown before the first sweep
}

// New wraps an open database.
func New(db *memory.DB, o Options) *Service {
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if o.MaxInFlight <= 0 {
		o.MaxInFlight = 4
	}
	if o.MaxQueue < 0 {
		o.MaxQueue = 0
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.RerankCandidates <= 0 {
		o.RerankCandidates = 30
	}
	s := &Service{db: db, emb: o.Embedder, rr: o.Reranker, authReq: o.AuthRequired, rerankCands: o.RerankCandidates, log: o.Logger, sem: make(chan struct{}, o.MaxInFlight),
		maxQueue: int64(o.MaxQueue), backup: o.BackupDir, now: o.Now, quotaEvents: o.QuotaMaxEvents, quotaBytes: o.QuotaBytesPerDay}
	s.nextExp.Store(expiryUnknown)
	return s
}

// admit applies bounded admission: at most MaxInFlight concurrent calls and
// MaxQueue waiters; anything beyond is rejected with RESOURCE_EXHAUSTED.
func (s *Service) admit(ctx context.Context) (func(), error) {
	s.mu.Lock()
	if s.draining.Load() {
		s.mu.Unlock()
		return nil, errf(KindUnavailable, "server is shutting down")
	}
	s.inflight.Add(1)
	s.mu.Unlock()
	done := func() { s.inflight.Done() }
	select {
	case s.sem <- struct{}{}:
	default:
		if s.waiting.Add(1) > s.maxQueue {
			s.waiting.Add(-1)
			done()
			return nil, errf(KindResource, "too many concurrent requests")
		}
		select {
		case s.sem <- struct{}{}:
			s.waiting.Add(-1)
		case <-ctx.Done():
			s.waiting.Add(-1)
			done()
			return nil, Classify(ctx.Err())
		}
	}
	return func() { <-s.sem; done() }, nil
}

// Drain stops admission and waits for in-flight calls (or ctx expiry).
func (s *Service) Drain(ctx context.Context) error {
	s.mu.Lock()
	s.draining.Store(true)
	s.mu.Unlock()
	ch := make(chan struct{})
	go func() { s.inflight.Wait(); close(ch) }()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ready reports whether storage and the configured backend are usable.
func (s *Service) Ready(ctx context.Context) error {
	if s.draining.Load() {
		return errf(KindUnavailable, "draining")
	}
	return Classify(s.db.Ready())
}

// observe logs one operation without request content.
func (s *Service) observe(op, reqID string, start time.Time, err error, attrs ...any) {
	lvl := slog.LevelInfo
	code := "OK"
	if err != nil {
		code = KindOf(err).String()
		if KindOf(err) == KindInternal {
			lvl = slog.LevelError
		} else {
			lvl = slog.LevelWarn
		}
	}
	base := []any{"op", op, "request_id", reqID, "code", code,
		"duration_ms", float64(time.Since(start).Microseconds()) / 1000}
	s.log.Log(context.Background(), lvl, "request", append(base, attrs...)...)
}

func checkID(field, v string) error {
	if v == "" {
		return errf(KindInvalid, "%s is required", field)
	}
	if len(v) > memory.MaxIDBytes || !utf8.ValidString(v) {
		return errf(KindInvalid, "%s must be 1..%d bytes of valid UTF-8", field, memory.MaxIDBytes)
	}
	return nil
}

// Append validates, optionally chunks+embeds (before the transaction) and
// appends a batch atomically.
func (s *Service) Append(ctx context.Context, req *pb.AppendRequest) (resp *pb.AppendResponse, err error) {
	start := time.Now()
	defer func() {
		err = Classify(err)
		s.observe("Append", req.GetRequestId(), start, err, "events", len(req.GetEvents()))
	}()
	if err := s.authorize(ctx, req.GetNamespace(), true); err != nil {
		return nil, err
	}
	if err := checkID("namespace", req.GetNamespace()); err != nil {
		return nil, err
	}
	if n := len(req.GetEvents()); n == 0 || n > MaxEventsPerAppend {
		return nil, errf(KindInvalid, "events must contain 1..%d events", MaxEventsPerAppend)
	}
	dbProfile, dim := s.db.Profile()
	if dbProfile == "" {
		return nil, errf(KindInvalid, "database has no embedding profile (set MEMORY_EMBED_DIM)")
	}
	profile := req.GetProfileId()
	if profile == "" {
		profile = dbProfile
	}
	if profile != dbProfile {
		return nil, errf(KindInvalid, "profile_id %q does not match database profile %q", profile, dbProfile)
	}
	nowMs := s.now().UnixMilli()
	evs := make([]memory.Event, len(req.GetEvents()))
	for i, e := range req.GetEvents() {
		if err := checkID("event_id", e.GetEventId()); err != nil {
			return nil, errf(KindInvalid, "event %d: %v", i, err.(*Error).Msg)
		}
		if err := checkID("conversation_id", e.GetConversationId()); err != nil {
			return nil, errf(KindInvalid, "event %d: %v", i, err.(*Error).Msg)
		}
		if err := checkID("role", e.GetRole()); err != nil {
			return nil, errf(KindInvalid, "event %d: %v", i, err.(*Error).Msg)
		}
		if len(e.GetText()) > memory.MaxTextBytes {
			return nil, errf(KindInvalid, "event %d: text exceeds %d bytes", i, memory.MaxTextBytes)
		}
		if m := e.GetMetadataJson(); m != "" && (len(m) > memory.MaxMetadataBytes || !json.Valid([]byte(m))) {
			return nil, errf(KindInvalid, "event %d: metadata_json must be valid JSON <= %d bytes", i, memory.MaxMetadataBytes)
		}
		created := nowMs
		if e.CreatedAtMs != nil {
			created = e.GetCreatedAtMs()
		}
		ev := memory.Event{
			Namespace: req.GetNamespace(), EventID: e.GetEventId(), ConversationID: e.GetConversationId(),
			Ordinal: e.GetOrdinal(), Role: e.GetRole(), Text: []byte(e.GetText()), CreatedAtMs: created,
			Tokenizer: e.GetTokenizer(), ProfileID: profile,
		}
		if m := e.GetMetadataJson(); m != "" {
			ev.Metadata = []byte(m)
		}
		if len(e.GetSupersedes()) > memory.MaxSupersedes {
			return nil, errf(KindInvalid, "event %d: at most %d supersedes", i, memory.MaxSupersedes)
		}
		for _, id := range e.GetSupersedes() {
			if err := checkID("supersedes", id); err != nil {
				return nil, errf(KindInvalid, "event %d: %v", i, err.(*Error).Msg)
			}
		}
		ev.Supersedes = e.GetSupersedes()
		if ttl := e.GetTtlSeconds(); ttl > 0 {
			if ttl > MaxTTLSeconds {
				return nil, errf(KindInvalid, "event %d: ttl_seconds exceeds %d", i, MaxTTLSeconds)
			}
			ev.ExpiresAtMs = nowMs + int64(ttl)*1000
		}
		if len(e.GetChunks()) > memory.MaxChunksPerEvent {
			return nil, errf(KindInvalid, "event %d: too many chunks", i)
		}
		for j, c := range e.GetChunks() {
			if uint32(len(c.GetVector())) != dim {
				return nil, errf(KindInvalid, "event %d chunk %d: vector has %d dims, profile has %d", i, j, len(c.GetVector()), dim)
			}
			ev.Chunks = append(ev.Chunks, memory.Chunk{ByteStart: c.GetByteStart(), ByteEnd: c.GetByteEnd(),
				TokenCount: c.GetTokenCount(), Vector: c.GetVector()})
		}
		if len(ev.Chunks) > 0 && ev.Tokenizer == "" {
			ev.Tokenizer = "external"
		}
		evs[i] = ev
	}
	if err := s.embedEvents(ctx, evs, dim); err != nil {
		return nil, err
	}
	for i := range evs {
		if evs[i].Tokenizer == "" { // events without chunks still record a tokenizer label
			evs[i].Tokenizer = "none"
		}
	}
	release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := ctx.Err(); err != nil { // checked before native dispatch
		return nil, err
	}
	res, err := s.db.AppendWith(evs, s.appendOptions(ctx, nowMs, req.GetDedupe()))
	if err != nil {
		return nil, err
	}
	out := &pb.AppendResponse{ProfileId: profile}
	for i, r := range res {
		out.Results = append(out.Results, &pb.AppendResult{EventId: evs[i].EventID, EventPk: r.EventPK,
			ChunkIds: r.ChunkIDs(), Replayed: r.Replayed, Duplicate: r.Duplicate, DuplicateOf: r.DuplicateOf})
		if evs[i].ExpiresAtMs > 0 && !r.Duplicate && !r.Replayed {
			s.noteExpiry(evs[i].ExpiresAtMs)
		}
	}
	return out, nil
}

// embedEvents chunks and embeds events that have text but no precomputed
// chunks, using the configured provider. Runs before the transaction.
func (s *Service) embedEvents(ctx context.Context, evs []memory.Event, dim uint32) error {
	var texts []string
	type ref struct{ ev, ch int }
	var refs []ref
	for i := range evs {
		if len(evs[i].Chunks) > 0 || len(evs[i].Text) == 0 {
			continue
		}
		if s.emb == nil {
			return errf(KindUnavailable, "event %d has no chunks and no embedding provider is configured (MEMORY_EMBED_PROVIDER)", i)
		}
		spans, err := s.emb.Chunk(ctx, string(evs[i].Text), memory.MaxChunkTokens)
		if err != nil {
			return providerErr(err)
		}
		evs[i].Tokenizer = s.emb.Tokenizer()
		for _, sp := range spans {
			evs[i].Chunks = append(evs[i].Chunks, memory.Chunk{ByteStart: sp.Start, ByteEnd: sp.End, TokenCount: sp.Tokens})
			refs = append(refs, ref{i, len(evs[i].Chunks) - 1})
			texts = append(texts, string(evs[i].Text[sp.Start:sp.End]))
		}
	}
	if len(texts) == 0 {
		return nil
	}
	vecs, err := s.emb.Embed(ctx, embed.Document, texts)
	if err != nil {
		return providerErr(err)
	}
	if len(vecs) != len(texts) {
		return errf(KindUnavailable, "embedding provider returned %d vectors for %d inputs", len(vecs), len(texts))
	}
	for k, r := range refs {
		if uint32(len(vecs[k])) != dim {
			return errf(KindUnavailable, "embedding provider returned dim %d, profile has %d", len(vecs[k]), dim)
		}
		evs[r.ev].Chunks[r.ch].Vector = vecs[k]
	}
	return nil
}

// providerErrNamed classifies a provider failure as UNAVAILABLE (unless it is
// already classified, a deadline or a cancellation), naming the provider.
func providerErrNamed(name string, err error) error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if k := KindOf(err); k == KindDeadline || k == KindCanceled {
		return Classify(err)
	}
	return errf(KindUnavailable, "%s: %v", name, err)
}

// providerErr classifies embedding-provider failures as UNAVAILABLE unless
// they are already classified (or a deadline/cancellation).
func providerErr(err error) error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if k := KindOf(err); k == KindDeadline || k == KindCanceled {
		return Classify(err)
	}
	return errf(KindUnavailable, "embedding provider: %v", err)
}

// Search runs an exact search with a vector or text query.
func (s *Service) Search(ctx context.Context, req *pb.SearchRequest) (resp *pb.SearchResponse, err error) {
	start := time.Now()
	defer func() {
		err = Classify(err)
		s.observe("Search", req.GetRequestId(), start, err, "top_k", req.GetTopK())
	}()
	if err := s.authorize(ctx, req.GetNamespace(), false); err != nil {
		return nil, err
	}
	if err := checkID("namespace", req.GetNamespace()); err != nil {
		return nil, err
	}
	if req.ConversationId != nil {
		if err := checkID("conversation_id", req.GetConversationId()); err != nil {
			return nil, err
		}
	}
	if k := req.GetTopK(); k < 1 || k > uint32(memory.MaxTopK) {
		return nil, errf(KindInvalid, "top_k must be in 1..%d", memory.MaxTopK)
	}
	var q []float32
	var text string
	var embedNs time.Duration
	switch v := req.GetQuery().(type) {
	case *pb.SearchRequest_Vector:
		q = v.Vector.GetValues()
		if len(q) == 0 || len(q) > memory.MaxDim {
			return nil, errf(KindInvalid, "query vector must have 1..%d values", memory.MaxDim)
		}
		text = req.GetQueryText()
	case *pb.SearchRequest_Text:
		if v.Text == "" {
			return nil, errf(KindInvalid, "query text is empty")
		}
		text = v.Text
	default:
		return nil, errf(KindInvalid, "query must set exactly one of text or vector")
	}
	mode, err := searchMode(req.GetMode(), q != nil, text)
	if err != nil {
		return nil, err
	}
	if mode != memory.ModeLexical && q == nil { // needs a vector: embed the text
		if s.emb == nil {
			return nil, errf(KindUnavailable, "%s search of a text query requires an embedding provider "+
				"(MEMORY_EMBED_PROVIDER); mode \"lexical\" needs none", mode)
		}
		t0 := time.Now()
		vecs, err := s.emb.Embed(ctx, embed.Query, []string{text})
		if err != nil {
			return nil, providerErr(err)
		}
		if len(vecs) != 1 {
			return nil, errf(KindUnavailable, "embedding provider returned %d vectors", len(vecs))
		}
		q = vecs[0]
		embedNs = time.Since(t0)
	}
	if mode == memory.ModeLexical {
		q = nil
	}
	rerankText := text // the reranker scores against the query text, whatever the mode
	if mode == memory.ModeDense {
		text = ""
	}
	halfLife := req.GetRecencyHalfLifeDays()
	if halfLife < 0 || halfLife != halfLife || halfLife > 1e6 {
		return nil, errf(KindInvalid, "recency_half_life_days must be in 0..1e6")
	}
	if req.GetContext() > uint32(memory.MaxContext) {
		return nil, errf(KindInvalid, "context must be in 0..%d", memory.MaxContext)
	}
	k := int(req.GetTopK())
	// Reranking: on by default when a reranker is configured and the query
	// has text; an explicit request without a reranker or text is an error.
	doRerank := s.rr != nil && rerankText != ""
	if req.Rerank != nil {
		if req.GetRerank() && s.rr == nil {
			return nil, errf(KindUnavailable, "rerank requested but no reranker is configured (MEMORY_RERANK_PROVIDER)")
		}
		if req.GetRerank() && rerankText == "" {
			return nil, errf(KindInvalid, "rerank needs query text (text, or query_text with a vector)")
		}
		doRerank = req.GetRerank()
	}
	cands := int(req.GetRerankCandidates())
	if cands == 0 {
		cands = s.rerankCands
	}
	if cands < 1 || cands > memory.MaxTopK {
		return nil, errf(KindInvalid, "rerank_candidates must be in 1..%d", memory.MaxTopK)
	}
	cands = max(cands, k)
	fetch := k
	if doRerank {
		fetch = cands
	}
	if halfLife > 0 { // over-fetch so recency can reorder beyond the top k
		fetch = max(fetch, min(memory.MaxTopK, max(k*5, 50)))
	}
	release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	if err := s.sweepIfDue(); err != nil { // expired events are deleted before any search sees them
		release()
		return nil, err
	}
	n0 := time.Now()
	r, err := s.db.Search(memory.SearchRequest{Namespace: req.GetNamespace(), ConversationID: req.GetConversationId(),
		Mode: mode, Query: q, Text: text, TopK: fetch, IncludeSuperseded: req.GetIncludeSuperseded()})
	release() // the reranker is a provider round trip: do not hold a native slot during it
	if err != nil {
		return nil, err
	}
	nativeNs := time.Since(n0)
	out := &pb.SearchResponse{Eligible: r.Eligible, Backend: r.Backend, ProfileId: r.ProfileID, Mode: mode.String(),
		Timings: &pb.Timings{
			EmbedNs: uint64(embedNs), NativeNs: uint64(nativeNs), ScoreNs: uint64(r.Timings.Score),
			DispatchNs: uint64(r.Timings.Dispatch), SyncNs: uint64(r.Timings.Sync), TopkNs: uint64(r.Timings.TopK),
			HydrateNs: uint64(r.Timings.Hydrate), RebuildNs: uint64(r.Timings.Rebuild), GpuNs: uint64(r.Timings.GPU),
			BatchSize: r.Timings.BatchSize, LexicalNs: uint64(r.Timings.Lexical),
		}}
	for _, h := range r.Hits {
		out.Hits = append(out.Hits, &pb.Hit{ChunkId: h.ChunkID, EventPk: h.EventPK, EventId: h.EventID,
			Namespace: h.Namespace, ConversationId: h.ConversationID, Role: h.Role, Ordinal: h.Ordinal,
			CreatedAtMs: h.CreatedAtMs, ByteStart: h.ByteStart, ByteEnd: h.ByteEnd, Text: string(h.Span), Score: h.Score,
			DenseRank: h.DenseRank, LexicalRank: h.LexicalRank, DenseScore: h.DenseScore, LexicalScore: h.LexicalScore,
			SupersededBy: h.SupersededBy, Relevance: h.Score})
	}
	if doRerank && len(out.Hits) > 0 {
		t0 := time.Now()
		if err := s.rerankHits(ctx, rerankText, out, cands); err != nil {
			return nil, err
		}
		out.Timings.RerankNs = uint64(time.Since(t0))
	}
	if halfLife > 0 {
		applyRecency(out.Hits, halfLife, s.now())
	}
	if len(out.Hits) > k {
		out.Hits = out.Hits[:k]
	}
	if n := int(req.GetContext()); n > 0 && len(out.Hits) > 0 {
		release, err := s.admit(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		windows := map[string][]*pb.ContextEvent{}
		for _, h := range out.Hits {
			w, ok := windows[h.EventId]
			if !ok {
				evs, err := s.db.ConversationWindow(req.GetNamespace(), h.EventId, n, n, req.GetIncludeSuperseded())
				if err != nil && memory.StatusOf(err) != memory.StatusNotFound { // deleted concurrently: no context
					return nil, err
				}
				for _, e := range evs {
					w = append(w, &pb.ContextEvent{EventId: e.EventID, Role: e.Role, Ordinal: e.Ordinal,
						CreatedAtMs: e.CreatedAtMs, Position: e.Position, Text: string(e.Text), SupersededBy: e.SupersededBy})
				}
				windows[h.EventId] = w
			}
			h.Context = w
		}
	}
	out.Timings.TotalNs = uint64(time.Since(start))
	return out, nil
}

// rerankHits scores the top candidates with the cross-encoder and reorders
// them. Hits beyond the candidate depth are dropped (they were not scored).
// relevance = sigmoid(logit): monotonic in the reranker's score and always
// positive, so a later recency multiplication stays meaningful.
func (s *Service) rerankHits(ctx context.Context, query string, out *pb.SearchResponse, cands int) error {
	hits := out.Hits
	if len(hits) > cands {
		hits = hits[:cands]
	}
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.Text
	}
	scores, err := s.rr.Rerank(ctx, query, docs)
	if err != nil {
		return providerErrNamed("reranker", err)
	}
	if len(scores) != len(hits) {
		return errf(KindUnavailable, "reranker returned %d scores for %d candidates", len(scores), len(hits))
	}
	for i, h := range hits {
		h.RerankScore = scores[i]
		h.Relevance = float32(1 / (1 + math.Exp(-float64(scores[i]))))
		h.Score = h.Relevance
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].RerankScore != hits[j].RerankScore {
			return hits[i].RerankScore > hits[j].RerankScore
		}
		return hits[i].ChunkId < hits[j].ChunkId
	})
	out.Hits = hits
	out.Reranked = true
	return nil
}

// applyRecency rescales each hit's relevance by 2^(-age/half-life) using the
// event's created_at, then re-sorts (score desc, chunk id asc).
func applyRecency(hits []*pb.Hit, halfLifeDays float64, now time.Time) {
	nowMs := now.UnixMilli()
	for _, h := range hits {
		ageDays := float64(nowMs-h.CreatedAtMs) / 86400000
		if ageDays < 0 {
			ageDays = 0 // future timestamps get no boost
		}
		h.Score = float32(float64(h.Relevance) * math.Exp2(-ageDays/halfLifeDays))
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].ChunkId < hits[j].ChunkId
	})
}

// searchMode resolves the requested mode. The default is dense for every
// query (hybrid lost recall on small memories, see docs/decision.md H3);
// lexical and hybrid need text (the query text, or query_text beside a vector).
func searchMode(m string, haveVector bool, text string) (memory.Mode, error) {
	if m == "" {
		return memory.ModeDense, nil
	}
	mode, err := memory.ParseMode(m)
	if err != nil {
		return 0, errf(KindInvalid, "mode must be dense, lexical or hybrid, got %q", m)
	}
	if mode != memory.ModeDense && text == "" {
		return 0, errf(KindInvalid, "mode %s needs query text (text, or query_text with a vector)", mode)
	}
	if len(text) > memory.MaxQueryTextBytes {
		return 0, errf(KindInvalid, "query text exceeds %d bytes", memory.MaxQueryTextBytes)
	}
	return mode, nil
}

// DeleteEvent removes an event and its chunks/vectors.
func (s *Service) DeleteEvent(ctx context.Context, req *pb.DeleteEventRequest) (resp *pb.DeleteEventResponse, err error) {
	start := time.Now()
	defer func() { err = Classify(err); s.observe("DeleteEvent", req.GetRequestId(), start, err) }()
	if err := s.authorize(ctx, req.GetNamespace(), true); err != nil {
		return nil, err
	}
	if err := checkID("namespace", req.GetNamespace()); err != nil {
		return nil, err
	}
	if err := checkID("event_id", req.GetEventId()); err != nil {
		return nil, err
	}
	release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.db.Delete(req.GetNamespace(), req.GetEventId()); err != nil {
		return nil, err
	}
	return &pb.DeleteEventResponse{}, nil
}

// Stats returns engine counters.
func (s *Service) Stats(ctx context.Context, _ *pb.StatsRequest) (resp *pb.StatsResponse, err error) {
	start := time.Now()
	defer func() { err = Classify(err); s.observe("Stats", "", start, err) }()
	if err := s.authorize(ctx, "", false); err != nil {
		return nil, err
	}
	release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	st, err := s.db.Stats()
	if err != nil {
		return nil, err
	}
	if id := auth.FromContext(ctx); s.authReq && !id.Admin {
		// Database-wide counters span every tenant: admin only.
		return &pb.StatsResponse{Dim: st.Dim, ProfileId: st.ProfileID, Backend: st.Backend,
			BackendReason: st.BackendReason, BackendDevice: st.BackendDevice,
			AbiVersion: memory.ABIVersion(), Redacted: true}, nil
	}
	return &pb.StatsResponse{Events: st.Events, Chunks: st.Chunks, Vectors: st.Vectors, Dim: st.Dim,
		ProfileId: st.ProfileID, Backend: st.Backend, BackendReason: st.BackendReason,
		BackendDevice: st.BackendDevice, IndexDirty: st.IndexDirty, NativeBytes: st.NativeBytes,
		NativeBytesPeak: st.NativeBytesPeak, NativeBytesBudget: st.NativeBudget, NativeAllocs: st.NativeAllocs,
		SnapshotRebuilds: st.SnapshotRebuilds, Searches: st.Searches, BackendDispatches: st.BackendDispatches,
		GpuDispatches: st.GPUDispatches, CpuDispatches: st.CPUDispatches, DbBytes: st.DBBytes,
		AbiVersion: memory.ABIVersion(), DeltaRows: st.DeltaRows, Tombstones: st.Tombstones,
		Compactions: st.Compactions, DeltaPublishes: st.DeltaPublishes,
		Submissions: st.Submissions, BatchedQueries: st.BatchedQueries}, nil
}

// Backup writes a snapshot into the configured backup directory. Clients
// never choose filesystem paths.
func (s *Service) Backup(ctx context.Context, req *pb.BackupRequest) (resp *pb.BackupResponse, err error) {
	start := time.Now()
	defer func() { err = Classify(err); s.observe("Backup", req.GetRequestId(), start, err) }()
	if err := s.authorize(ctx, "", false); err != nil {
		return nil, err
	}
	if id := auth.FromContext(ctx); s.authReq && !id.Admin {
		return nil, errf(KindPermissionDenied, "backup requires an admin token")
	}
	if s.backup == "" {
		return nil, errf(KindUnavailable, "backup over RPC is disabled (set MEMORY_BACKUP_DIR or use memoryctl backup)")
	}
	release, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	name := "memory-" + s.now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(rnd[:]) + ".db"
	if err := s.db.Backup(filepath.Join(s.backup, name)); err != nil {
		return nil, err
	}
	return &pb.BackupResponse{FileName: name}, nil
}

// EmbedQuery embeds a query text with the configured provider (query task
// prefix). Lets a caller embed once and search several namespaces by vector.
func (s *Service) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if err := s.authorize(ctx, "", false); err != nil {
		return nil, err
	}
	if s.emb == nil {
		return nil, errf(KindUnavailable, "text queries require an embedding provider (MEMORY_EMBED_PROVIDER)")
	}
	if text == "" {
		return nil, errf(KindInvalid, "query text is empty")
	}
	vecs, err := s.emb.Embed(ctx, embed.Query, []string{text})
	if err != nil {
		return nil, providerErr(err)
	}
	if len(vecs) != 1 {
		return nil, errf(KindUnavailable, "embedding provider returned %d vectors", len(vecs))
	}
	return vecs[0], nil
}

// HasEmbedder reports whether text appends and text queries are available.
func (s *Service) HasEmbedder() bool { return s.emb != nil }

// NamespaceStats returns event and vector counts for one namespace.
func (s *Service) NamespaceStats(ctx context.Context, namespace string) (events, vectors uint64, err error) {
	if err := checkID("namespace", namespace); err != nil {
		return 0, 0, err
	}
	if err := s.authorize(ctx, namespace, false); err != nil {
		return 0, 0, err
	}
	release, err := s.admit(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer release()
	ev, ve, err := s.db.NamespaceStats(namespace)
	return ev, ve, Classify(err)
}

// BackupTo writes a snapshot to a local path (admin CLI only).
func (s *Service) BackupTo(path string) error { return Classify(s.db.Backup(path)) }
