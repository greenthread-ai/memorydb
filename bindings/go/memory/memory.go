// Package memory is the Go binding for libmemory (C17). All data crossing
// the ABI is copied into C-allocated memory for the duration of each call;
// no Go pointer is retained by native code and native code never calls back
// into Go. Build libmemory first: `make build` (produces build/release/libmemory.a).
package memory

/*
#cgo CFLAGS: -I${SRCDIR}/../../../include
#cgo LDFLAGS: ${SRCDIR}/../../../build/release/libmemory.a -lm -lpthread
#cgo darwin LDFLAGS: -framework Metal -framework Foundation
#include <stdlib.h>
#include <string.h>
#include "memory.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// Limits mirrored from memory.h.
const (
	MaxTopK           = int(C.MEM_MAX_TOP_K)
	MaxQueryTextBytes = int(C.MEM_MAX_QUERY_TEXT_BYTES)
	MaxSupersedes     = int(C.MEM_MAX_SUPERSEDES)
	MaxContext        = int(C.MEM_MAX_CONTEXT)
	MaxDim            = int(C.MEM_MAX_DIM)
	MaxChunkTokens    = int(C.MEM_MAX_CHUNK_TOKENS)
	MaxChunksPerEvent = int(C.MEM_MAX_CHUNKS_PER_EVENT)
	MaxTextBytes      = int(C.MEM_MAX_TEXT_BYTES)
	MaxMetadataBytes  = int(C.MEM_MAX_METADATA_BYTES)
	MaxIDBytes        = int(C.MEM_MAX_ID_BYTES)
)

// nativeBuildID is set by the Makefile (-ldflags -X) to a hash of
// libmemory.a so that Go relinks whenever the native library changes.
var nativeBuildID = "unknown"

// NativeBuildID identifies the linked libmemory.a build.
func NativeBuildID() string { return nativeBuildID }

// ABIVersion returns the native library ABI version.
func ABIVersion() uint32 { return uint32(C.mem_abi_version()) }

// Status is a native status code.
type Status int

const (
	StatusOK          Status = C.MEM_OK
	StatusInvalid     Status = C.MEM_ERR_INVALID
	StatusConflict    Status = C.MEM_ERR_CONFLICT
	StatusNotFound    Status = C.MEM_ERR_NOT_FOUND
	StatusResource    Status = C.MEM_ERR_RESOURCE
	StatusUnavailable Status = C.MEM_ERR_UNAVAILABLE
	StatusIO          Status = C.MEM_ERR_IO
	StatusCorrupt     Status = C.MEM_ERR_CORRUPT
	StatusInternal    Status = C.MEM_ERR_INTERNAL
)

func (s Status) String() string { return C.GoString(C.mem_status_name(C.mem_status(s))) }

// Error is a native error. Messages never contain event text or vectors.
type Error struct {
	Status  Status
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("memory: %s: %s", e.Status, e.Message) }

// Is allows errors.Is(err, &memory.Error{Status: memory.StatusConflict}).
func (e *Error) Is(target error) bool {
	var t *Error
	return errors.As(target, &t) && t.Status == e.Status && t.Message == ""
}

// StatusOf returns the native status of err, or StatusInternal for
// non-native errors and StatusOK for nil.
func StatusOf(err error) Status {
	if err == nil {
		return StatusOK
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	return StatusInternal
}

// ErrClosed is returned when using a closed DB.
var ErrClosed = &Error{Status: StatusUnavailable, Message: "database is closed"}

func nativeErr(st C.mem_status, cerr *C.mem_error) error {
	if st == C.MEM_OK {
		return nil
	}
	return &Error{Status: Status(st), Message: C.GoString(&cerr.message[0])}
}

// Backend selects the scoring backend.
type Backend int

const (
	BackendAuto   Backend = C.MEM_BACKEND_AUTO
	BackendCPU    Backend = C.MEM_BACKEND_CPU
	BackendCPURef Backend = C.MEM_BACKEND_CPU_REF
	BackendMetal  Backend = C.MEM_BACKEND_METAL
)

// ParseBackend parses "auto", "cpu", "cpu-ref" or "metal".
func ParseBackend(s string) (Backend, error) {
	switch s {
	case "auto", "":
		return BackendAuto, nil
	case "cpu":
		return BackendCPU, nil
	case "cpu-ref":
		return BackendCPURef, nil
	case "metal":
		return BackendMetal, nil
	}
	return 0, fmt.Errorf("unknown backend %q (want auto|cpu|cpu-ref|metal)", s)
}

// Profile describes the embedding space. One profile per database.
type Profile struct {
	ID            string
	Dim           uint32
	Provider      string
	Model         string
	Revision      string
	Tokenizer     string
	Normalization string
}

// Options configures Open.
type Options struct {
	Path              string
	Backend           Backend
	MaxNativeBytes    uint64 // 0 = 2 GiB default
	BusyTimeout       time.Duration
	SynchronousNormal bool
	Profile           *Profile // nil = use the profile stored in the database
	AutoGPUMinRows    uint64   // 0 = library default
	BatchMax          uint32   // searches coalesced per backend submission; 0 = default (16), 1 = off
}

// DB is a handle to an open memory database. Safe for concurrent use; the
// native engine serializes calls internally.
type DB struct {
	mu sync.RWMutex // guards p against concurrent Close
	p  *C.mem_db
	// The embedding profile is fixed once a database is open (one profile
	// per database), so it is read once at Open instead of per call.
	profileID  string
	profileDim uint32
}

// checkStrings rejects identifiers containing NUL, which C would truncate.
func checkStrings(kv ...string) error {
	for i := 0; i+1 < len(kv); i += 2 {
		if strings.IndexByte(kv[i+1], 0) >= 0 {
			return &Error{Status: StatusInvalid, Message: kv[i] + " contains a NUL byte"}
		}
	}
	return nil
}

// cArena owns C allocations made for one call.
type cArena struct{ ptrs []unsafe.Pointer }

func (a *cArena) alloc(n int) unsafe.Pointer {
	if n <= 0 {
		n = 1
	}
	p := C.calloc(1, C.size_t(n))
	if p == nil {
		panic("memory: C allocation failed")
	}
	a.ptrs = append(a.ptrs, p)
	return p
}

func (a *cArena) str(s string) *C.char {
	p := a.alloc(len(s) + 1)
	if len(s) > 0 {
		C.memcpy(p, unsafe.Pointer(unsafe.StringData(s)), C.size_t(len(s)))
	}
	return (*C.char)(p)
}

// optStr returns NULL for "".
func (a *cArena) optStr(s string) *C.char {
	if s == "" {
		return nil
	}
	return a.str(s)
}

func (a *cArena) bytes(b []byte) *C.uint8_t {
	p := a.alloc(len(b))
	if len(b) > 0 {
		C.memcpy(p, unsafe.Pointer(&b[0]), C.size_t(len(b)))
	}
	return (*C.uint8_t)(p)
}

func (a *cArena) floats(v []float32) *C.float {
	p := a.alloc(len(v) * 4)
	if len(v) > 0 {
		C.memcpy(p, unsafe.Pointer(&v[0]), C.size_t(len(v)*4))
	}
	return (*C.float)(p)
}

func (a *cArena) free() {
	for _, p := range a.ptrs {
		C.free(p)
	}
	a.ptrs = nil
}

// Open opens or creates a database.
func Open(o Options) (*DB, error) {
	if err := checkStrings("path", o.Path); err != nil {
		return nil, err
	}
	if p := o.Profile; p != nil {
		if err := checkStrings("profile.id", p.ID, "profile.provider", p.Provider, "profile.model", p.Model,
			"profile.revision", p.Revision, "profile.tokenizer", p.Tokenizer,
			"profile.normalization", p.Normalization); err != nil {
			return nil, err
		}
	}
	var a cArena
	defer a.free()
	opts := (*C.mem_open_options)(a.alloc(int(unsafe.Sizeof(C.mem_open_options{}))))
	opts.struct_size = C.size_t(unsafe.Sizeof(C.mem_open_options{}))
	opts.path = a.str(o.Path)
	opts.backend = C.mem_backend_kind(o.Backend)
	opts.max_native_bytes = C.uint64_t(o.MaxNativeBytes)
	opts.busy_timeout_ms = C.uint32_t(o.BusyTimeout / time.Millisecond)
	opts.synchronous_normal = C.bool(o.SynchronousNormal)
	opts.auto_gpu_min_rows = C.uint64_t(o.AutoGPUMinRows)
	opts.batch_max = C.uint32_t(o.BatchMax)
	if o.Profile != nil {
		p := (*C.mem_profile)(a.alloc(int(unsafe.Sizeof(C.mem_profile{}))))
		p.id = a.str(o.Profile.ID)
		p.dim = C.uint32_t(o.Profile.Dim)
		p.provider = a.str(o.Profile.Provider)
		p.model = a.str(o.Profile.Model)
		p.revision = a.str(o.Profile.Revision)
		p.tokenizer = a.str(o.Profile.Tokenizer)
		p.normalization = a.str(o.Profile.Normalization)
		opts.profile = p
	}
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	var db *C.mem_db
	if err := nativeErr(C.mem_open(opts, &db, cerr), cerr); err != nil {
		return nil, err
	}
	d := &DB{p: db}
	st, err := d.Stats()
	if err != nil {
		C.mem_close(db)
		return nil, err
	}
	d.profileID, d.profileDim = st.ProfileID, st.Dim
	return d, nil
}

// Close closes the database, waiting for in-flight calls on this handle.
func (d *DB) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.p != nil {
		C.mem_close(d.p)
		d.p = nil
	}
	return nil
}

// Chunk is a byte range of an event's text and its embedding vector.
type Chunk struct {
	ByteStart  uint32
	ByteEnd    uint32
	TokenCount uint32
	Vector     []float32
}

// Event is one raw conversation event.
type Event struct {
	Namespace      string
	EventID        string
	ConversationID string
	Ordinal        int64
	Role           string
	Text           []byte
	CreatedAtMs    int64
	Metadata       []byte
	Tokenizer      string
	ProfileID      string
	Chunks         []Chunk
	// Supersedes lists event IDs in the same namespace that this event
	// replaces: they stay stored but are hidden from search by default.
	Supersedes []string
	// ExpiresAtMs is the absolute expiry (UTC ms); 0 = never. Expired events
	// are removed by DeleteExpired.
	ExpiresAtMs int64
}

// AppendResult reports the stable IDs of an appended (or replayed) event.
type AppendResult struct {
	EventPK      int64
	FirstChunkID int64
	ChunkCount   uint32
	Replayed     bool
	// Duplicate: with AppendOptions.Dedupe the event was not stored because
	// a live event with the same namespace, role and text exists. The other
	// fields describe that event; DuplicateOf is its event ID.
	Duplicate   bool
	DuplicateOf string
}

// AppendOptions control hygiene for one batch. Quotas are enforced inside
// the append transaction and need a Writer; exceeding one fails the whole
// batch with StatusResource.
type AppendOptions struct {
	Writer         string // identity recorded on new events; "" = none
	NowMs          int64  // UTC ms for the quota day and dedupe expiry; 0 = wall clock
	MaxEvents      uint64 // writer's stored events after the batch; 0 = unlimited
	MaxBytesPerDay uint64 // writer's text bytes in NowMs's UTC day; 0 = unlimited
	Dedupe         bool
}

// ChunkIDs returns the event's chunk IDs.
func (r AppendResult) ChunkIDs() []int64 {
	ids := make([]int64, r.ChunkCount)
	for i := range ids {
		ids[i] = r.FirstChunkID + int64(i)
	}
	return ids
}

// Append atomically appends a batch of events. It returns only after commit
// and snapshot publication. A StatusUnavailable error whose message starts
// with "committed" means the data is durable but the index will be rebuilt
// before the next search; an identical retry then succeeds as a replay.
func (d *DB) Append(events []Event) ([]AppendResult, error) {
	return d.AppendWith(events, AppendOptions{})
}

// AppendWith is Append with hygiene options.
func (d *DB) AppendWith(events []Event, o AppendOptions) ([]AppendResult, error) {
	if len(events) == 0 {
		return nil, &Error{Status: StatusInvalid, Message: "no events"}
	}
	if len(events) > 1<<20 {
		return nil, &Error{Status: StatusInvalid, Message: "too many events in one batch"}
	}
	var a cArena
	defer a.free()
	evSize := int(unsafe.Sizeof(C.mem_event_input{}))
	cevs := unsafe.Slice((*C.mem_event_input)(a.alloc(evSize*len(events))), len(events))
	for i := range events {
		e := &events[i]
		if err := checkStrings("namespace", e.Namespace, "event_id", e.EventID,
			"conversation_id", e.ConversationID, "role", e.Role, "tokenizer", e.Tokenizer,
			"profile_id", e.ProfileID); err != nil {
			return nil, err
		}
		ce := &cevs[i]
		ce.namespace_ = a.str(e.Namespace)
		ce.event_id = a.str(e.EventID)
		ce.conversation_id = a.str(e.ConversationID)
		ce.ordinal = C.int64_t(e.Ordinal)
		ce.role = a.str(e.Role)
		ce.text = a.bytes(e.Text)
		ce.text_len = C.size_t(len(e.Text))
		ce.created_at_ms = C.int64_t(e.CreatedAtMs)
		if len(e.Metadata) > 0 {
			ce.metadata = a.bytes(e.Metadata)
			ce.metadata_len = C.size_t(len(e.Metadata))
		}
		ce.tokenizer = a.str(e.Tokenizer)
		ce.profile_id = a.str(e.ProfileID)
		ce.expires_at_ms = C.int64_t(e.ExpiresAtMs)
		if len(e.Supersedes) > MaxSupersedes {
			return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("event %d: at most %d supersedes", i, MaxSupersedes)}
		}
		if n := len(e.Supersedes); n > 0 {
			arr := unsafe.Slice((**C.char)(a.alloc(n*int(unsafe.Sizeof((*C.char)(nil))))), n)
			for k, id := range e.Supersedes {
				if err := checkStrings("supersedes", id); err != nil {
					return nil, err
				}
				arr[k] = a.str(id)
			}
			ce.supersedes = &arr[0]
			ce.supersedes_count = C.uint32_t(n)
		}
		if len(e.Chunks) > MaxChunksPerEvent {
			return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("event %d: too many chunks", i)}
		}
		if n := len(e.Chunks); n > 0 {
			chSize := int(unsafe.Sizeof(C.mem_chunk_input{}))
			cch := unsafe.Slice((*C.mem_chunk_input)(a.alloc(chSize*n)), n)
			for j, ch := range e.Chunks {
				cch[j].byte_start = C.uint32_t(ch.ByteStart)
				cch[j].byte_end = C.uint32_t(ch.ByteEnd)
				cch[j].token_count = C.uint32_t(ch.TokenCount)
				if len(ch.Vector) == 0 {
					return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("event %d chunk %d: vector missing", i, j)}
				}
				if len(ch.Vector) > MaxDim {
					return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("event %d chunk %d: vector too long", i, j)}
				}
				cch[j].vector = a.floats(ch.Vector)
			}
			ce.chunks = &cch[0]
			ce.chunk_count = C.uint32_t(n)
		}
	}
	// Vector dimensions are checked against the profile natively; guard
	// against short vectors (native reads profile-dim floats).
	dim, err := d.dim()
	if err != nil {
		return nil, err
	}
	for i := range events {
		for j, ch := range events[i].Chunks {
			if uint32(len(ch.Vector)) != dim {
				return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf(
					"event %d chunk %d: vector has %d dims, profile has %d", i, j, len(ch.Vector), dim)}
			}
		}
	}
	resSize := int(unsafe.Sizeof(C.mem_append_result{}))
	cres := unsafe.Slice((*C.mem_append_result)(a.alloc(resSize*len(events))), len(events))
	if o.Writer != "" {
		if err := checkStrings("writer", o.Writer); err != nil {
			return nil, err
		}
	}
	copts := (*C.mem_append_options)(a.alloc(int(unsafe.Sizeof(C.mem_append_options{}))))
	copts.struct_size = C.size_t(unsafe.Sizeof(C.mem_append_options{}))
	copts.writer = a.optStr(o.Writer)
	copts.now_ms = C.int64_t(o.NowMs)
	copts.max_events = C.uint64_t(o.MaxEvents)
	copts.max_bytes_per_day = C.uint64_t(o.MaxBytesPerDay)
	copts.dedupe = C.bool(o.Dedupe)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))

	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return nil, ErrClosed
	}
	st := C.mem_append_ex(d.p, &cevs[0], C.uint32_t(len(events)), copts, &cres[0], cerr)
	if err := nativeErr(st, cerr); err != nil {
		return nil, err
	}
	out := make([]AppendResult, len(events))
	for i := range out {
		out[i] = AppendResult{
			EventPK:      int64(cres[i].event_pk),
			FirstChunkID: int64(cres[i].first_chunk_id),
			ChunkCount:   uint32(cres[i].chunk_count),
			Replayed:     bool(cres[i].replayed),
			Duplicate:    bool(cres[i].duplicate),
			DuplicateOf:  C.GoString(&cres[i].duplicate_of[0]),
		}
	}
	return out, nil
}

func (d *DB) dim() (uint32, error) {
	if d.profileDim == 0 {
		return 0, &Error{Status: StatusInvalid, Message: "no embedding profile configured"}
	}
	return d.profileDim, nil
}

// Profile returns the database's embedding profile ID and dimension ("" and
// 0 if none is configured). Cheap: cached at Open.
func (d *DB) Profile() (id string, dim uint32) { return d.profileID, d.profileDim }

// Mode selects the ranking signal.
type Mode int

const (
	ModeDense   Mode = C.MEM_SEARCH_DENSE   // exact dot product (needs Query)
	ModeLexical Mode = C.MEM_SEARCH_LEXICAL // BM25 over chunk text (needs Text)
	ModeHybrid  Mode = C.MEM_SEARCH_HYBRID  // reciprocal rank fusion of both (needs Query and Text)
)

func (m Mode) String() string {
	switch m {
	case ModeDense:
		return "dense"
	case ModeLexical:
		return "lexical"
	case ModeHybrid:
		return "hybrid"
	}
	return fmt.Sprintf("mode(%d)", int(m))
}

// ParseMode parses "dense", "lexical" or "hybrid".
func ParseMode(s string) (Mode, error) {
	switch s {
	case "dense":
		return ModeDense, nil
	case "lexical":
		return ModeLexical, nil
	case "hybrid":
		return ModeHybrid, nil
	}
	return 0, &Error{Status: StatusInvalid, Message: fmt.Sprintf("unknown search mode %q (want dense|lexical|hybrid)", s)}
}

// SearchRequest is an exact search within one namespace.
type SearchRequest struct {
	Namespace      string
	ConversationID string // "" = all conversations
	Mode           Mode   // default ModeDense
	Query          []float32
	Text           string // lexical/hybrid query text
	TopK           int
	// IncludeSuperseded also returns events that newer events superseded.
	IncludeSuperseded bool
}

// Hit is one result with its raw source span.
type Hit struct {
	ChunkID        int64
	EventPK        int64
	EventID        string
	Namespace      string
	ConversationID string
	Role           string
	Ordinal        int64
	CreatedAtMs    int64
	ByteStart      uint32
	ByteEnd        uint32
	Span           []byte
	Score          float32 // dense: cosine; lexical: -bm25; hybrid: fused (RRF) score
	DenseRank      uint32  // 1-based rank in the dense candidates (0 = absent)
	LexicalRank    uint32  // 1-based rank in the lexical candidates (0 = absent)
	DenseScore     float32 // valid when DenseRank > 0
	LexicalScore   float32 // -bm25, valid when LexicalRank > 0
	SupersededBy   string  // event ID that superseded this one ("" = current)
}

// Timings are native durations for one search.
type Timings struct {
	Total, Score, Dispatch, Sync, TopK, Hydrate, Rebuild, GPU, Lexical time.Duration
	BatchSize                                                          uint32 // searches sharing the submission
}

// Results of a search, best first (score desc, chunk ID asc).
type Results struct {
	Hits      []Hit
	Eligible  uint64
	Backend   string
	ProfileID string
	Timings   Timings
}

// Search runs an exact search. The query is copied into C memory.
func (d *DB) Search(r SearchRequest) (*Results, error) {
	if r.TopK < 1 || r.TopK > MaxTopK {
		return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("top_k must be in 1..%d", MaxTopK)}
	}
	if r.Mode != ModeLexical && (len(r.Query) == 0 || len(r.Query) > MaxDim) {
		return nil, &Error{Status: StatusInvalid, Message: "query vector is required for dense/hybrid search"}
	}
	if r.Mode != ModeDense && r.Text == "" {
		return nil, &Error{Status: StatusInvalid, Message: "query text is required for lexical/hybrid search"}
	}
	if err := checkStrings("namespace", r.Namespace, "conversation_id", r.ConversationID, "query text", r.Text); err != nil {
		return nil, err
	}
	var a cArena
	defer a.free()
	req := (*C.mem_search_request)(a.alloc(int(unsafe.Sizeof(C.mem_search_request{}))))
	req.struct_size = C.size_t(unsafe.Sizeof(C.mem_search_request{}))
	req.namespace_ = a.str(r.Namespace)
	req.conversation_id = a.optStr(r.ConversationID)
	if len(r.Query) > 0 {
		req.query = a.floats(r.Query)
		req.dim = C.uint32_t(len(r.Query))
	}
	req.top_k = C.uint32_t(r.TopK)
	req.mode = C.mem_search_mode(r.Mode)
	req.query_text = a.optStr(r.Text)
	req.include_superseded = C.bool(r.IncludeSuperseded)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))

	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return nil, ErrClosed
	}
	var res *C.mem_results
	if err := nativeErr(C.mem_search(d.p, req, &res, cerr), cerr); err != nil {
		return nil, err
	}
	defer C.mem_free_results(res)
	out := &Results{
		Eligible:  uint64(res.eligible),
		Backend:   C.GoString(res.backend),
		ProfileID: C.GoString(res.profile_id),
		Timings: Timings{
			Total:     time.Duration(res.timings.total_ns),
			Score:     time.Duration(res.timings.score_ns),
			Dispatch:  time.Duration(res.timings.dispatch_ns),
			Sync:      time.Duration(res.timings.sync_ns),
			TopK:      time.Duration(res.timings.topk_ns),
			Hydrate:   time.Duration(res.timings.hydrate_ns),
			Rebuild:   time.Duration(res.timings.rebuild_ns),
			GPU:       time.Duration(res.timings.gpu_ns),
			Lexical:   time.Duration(res.timings.lexical_ns),
			BatchSize: uint32(res.timings.batch_size),
		},
	}
	if res.count > 0 {
		hits := unsafe.Slice(res.hits, int(res.count))
		out.Hits = make([]Hit, len(hits))
		for i := range hits {
			h := &hits[i]
			out.Hits[i] = Hit{
				ChunkID:        int64(h.chunk_id),
				EventPK:        int64(h.event_pk),
				EventID:        C.GoString(h.event_id),
				Namespace:      C.GoString(h.namespace_),
				ConversationID: C.GoString(h.conversation_id),
				Role:           C.GoString(h.role),
				Ordinal:        int64(h.ordinal),
				CreatedAtMs:    int64(h.created_at_ms),
				ByteStart:      uint32(h.byte_start),
				ByteEnd:        uint32(h.byte_end),
				Span:           C.GoBytes(unsafe.Pointer(h.span), C.int(h.span_len)),
				Score:          float32(h.score),
				DenseRank:      uint32(h.dense_rank),
				LexicalRank:    uint32(h.lexical_rank),
				DenseScore:     float32(h.dense_score),
				LexicalScore:   float32(h.lexical_score),
				SupersededBy:   goStrOrEmpty(h.superseded_by),
			}
		}
	}
	return out, nil
}

func goStrOrEmpty(p *C.char) string {
	if p == nil {
		return ""
	}
	return C.GoString(p)
}

// ContextEvent is one neighbouring event of a conversation.
type ContextEvent struct {
	EventID      string
	Role         string
	Ordinal      int64
	CreatedAtMs  int64
	Position     int32 // -before..-1 preceding, 1..after following
	Text         []byte
	SupersededBy string
}

// ConversationWindow returns up to before/after neighbouring events of
// eventID in its conversation, in conversation order.
func (d *DB) ConversationWindow(namespace, eventID string, before, after int, includeSuperseded bool) ([]ContextEvent, error) {
	if before < 0 || after < 0 || before > MaxContext || after > MaxContext {
		return nil, &Error{Status: StatusInvalid, Message: fmt.Sprintf("context window is limited to %d events each side", MaxContext)}
	}
	if err := checkStrings("namespace", namespace, "event_id", eventID); err != nil {
		return nil, err
	}
	var a cArena
	defer a.free()
	ns, id := a.str(namespace), a.str(eventID)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return nil, ErrClosed
	}
	var ctx *C.mem_context
	if err := nativeErr(C.mem_conversation_window(d.p, ns, id, C.uint32_t(before), C.uint32_t(after),
		C.bool(includeSuperseded), &ctx, cerr), cerr); err != nil {
		return nil, err
	}
	defer C.mem_free_context(ctx)
	out := make([]ContextEvent, int(ctx.count))
	if ctx.count > 0 {
		evs := unsafe.Slice(ctx.events, int(ctx.count))
		for i := range evs {
			e := &evs[i]
			out[i] = ContextEvent{EventID: C.GoString(e.event_id), Role: C.GoString(e.role), Ordinal: int64(e.ordinal),
				CreatedAtMs: int64(e.created_at_ms), Position: int32(e.position),
				Text: C.GoBytes(unsafe.Pointer(e.text), C.int(e.text_len)), SupersededBy: goStrOrEmpty(e.superseded_by)}
		}
	}
	return out, nil
}

// Delete removes an event with its chunks and vectors.
func (d *DB) Delete(namespace, eventID string) error {
	if err := checkStrings("namespace", namespace, "event_id", eventID); err != nil {
		return err
	}
	var a cArena
	defer a.free()
	ns, id := a.str(namespace), a.str(eventID)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return ErrClosed
	}
	return nativeErr(C.mem_delete(d.p, ns, id, cerr), cerr)
}

// DeleteExpired deletes events whose expiry is <= nowMs (0 = wall clock)
// through the normal delete path, at most max (0 = all). It returns the number
// deleted and the earliest remaining expiry (0 = none).
func (d *DB) DeleteExpired(nowMs int64, max uint32) (deleted uint64, nextExpiryMs int64, err error) {
	var cerr C.mem_error
	var n C.uint64_t
	var next C.int64_t
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return 0, 0, ErrClosed
	}
	err = nativeErr(C.mem_delete_expired(d.p, C.int64_t(nowMs), C.uint32_t(max), &n, &next, &cerr), &cerr)
	return uint64(n), int64(next), err
}

// WriterUsage reports a writer's stored events and the text bytes it wrote in
// nowMs's UTC day (0 = wall clock).
func (d *DB) WriterUsage(writer string, nowMs int64) (events, bytesToday uint64, err error) {
	if err := checkStrings("writer", writer); err != nil {
		return 0, 0, err
	}
	var a cArena
	defer a.free()
	w := a.str(writer)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	var ev, b C.uint64_t
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return 0, 0, ErrClosed
	}
	err = nativeErr(C.mem_writer_usage(d.p, w, C.int64_t(nowMs), &ev, &b, cerr), cerr)
	return uint64(ev), uint64(b), err
}

// Stats is a snapshot of engine counters.
type Stats struct {
	Events, Chunks, Vectors                    uint64
	Dim                                        uint32
	ProfileID                                  string
	Backend, BackendReason, BackendDevice      string
	IndexDirty                                 bool
	NativeBytes, NativeBytesPeak, NativeBudget uint64
	NativeAllocs, SnapshotRebuilds, Searches   uint64
	BackendDispatches, GPUDispatches           uint64
	CPUDispatches, DBBytes                     uint64
	DeltaRows, Tombstones, Compactions         uint64
	DeltaPublishes                             uint64
	Submissions, BatchedQueries                uint64
}

// Stats returns engine counters.
func (d *DB) Stats() (*Stats, error) {
	var a cArena
	defer a.free()
	s := (*C.mem_stats_out)(a.alloc(int(unsafe.Sizeof(C.mem_stats_out{}))))
	s.struct_size = C.size_t(unsafe.Sizeof(C.mem_stats_out{}))
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return nil, ErrClosed
	}
	if err := nativeErr(C.mem_stats(d.p, s, cerr), cerr); err != nil {
		return nil, err
	}
	return &Stats{
		Events: uint64(s.events), Chunks: uint64(s.chunks), Vectors: uint64(s.vectors),
		Dim:               uint32(s.dim),
		ProfileID:         C.GoString(&s.profile_id[0]),
		Backend:           C.GoString(&s.backend[0]),
		BackendReason:     C.GoString(&s.backend_reason[0]),
		BackendDevice:     C.GoString(&s.backend_device[0]),
		IndexDirty:        bool(s.index_dirty),
		NativeBytes:       uint64(s.native_bytes),
		NativeBytesPeak:   uint64(s.native_bytes_peak),
		NativeBudget:      uint64(s.native_bytes_budget),
		NativeAllocs:      uint64(s.native_allocs),
		SnapshotRebuilds:  uint64(s.snapshot_rebuilds),
		Searches:          uint64(s.searches),
		BackendDispatches: uint64(s.backend_dispatches),
		GPUDispatches:     uint64(s.gpu_dispatches),
		CPUDispatches:     uint64(s.cpu_dispatches),
		DBBytes:           uint64(s.db_bytes),
		DeltaRows:         uint64(s.delta_rows),
		Tombstones:        uint64(s.tombstones),
		Compactions:       uint64(s.compactions),
		DeltaPublishes:    uint64(s.delta_publishes),
		Submissions:       uint64(s.submissions),
		BatchedQueries:    uint64(s.batched_queries),
	}, nil
}

// NamespaceStats returns the number of events and stored vectors in one namespace.
func (d *DB) NamespaceStats(namespace string) (events, vectors uint64, err error) {
	if err := checkStrings("namespace", namespace); err != nil {
		return 0, 0, err
	}
	var a cArena
	defer a.free()
	ns := a.str(namespace)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	var ev, ve C.uint64_t
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return 0, 0, ErrClosed
	}
	if err := nativeErr(C.mem_namespace_stats(d.p, ns, &ev, &ve, cerr), cerr); err != nil {
		return 0, 0, err
	}
	return uint64(ev), uint64(ve), nil
}

// Ready is a cheap readiness probe (storage answers, backend initialized).
func (d *DB) Ready() error {
	var a cArena
	defer a.free()
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return ErrClosed
	}
	return nativeErr(C.mem_ready(d.p, cerr), cerr)
}

// Backup writes a consistent snapshot to destPath, which must not exist.
func (d *DB) Backup(destPath string) error {
	if err := checkStrings("path", destPath); err != nil {
		return err
	}
	var a cArena
	defer a.free()
	p := a.str(destPath)
	cerr := (*C.mem_error)(a.alloc(int(unsafe.Sizeof(C.mem_error{}))))
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.p == nil {
		return ErrClosed
	}
	return nativeErr(C.mem_backup(d.p, p, cerr), cerr)
}
