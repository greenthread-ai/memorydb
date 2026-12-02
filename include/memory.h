/*
 * libmemory — embedded raw-evidence memory for LLMs (C17, opaque ABI).
 *
 * Ownership
 *   - All input pointers are borrowed for the duration of the call only; the
 *     library copies everything it keeps. No pointer passed in is retained.
 *   - Results returned via mem_search are owned by the caller and must be
 *     released exactly once with mem_free_results.
 *   - mem_db handles are process-local and must not be shared across fork().
 *
 * Threading
 *   - A mem_db handle may be used from multiple threads. Calls are
 *     synchronous: native and GPU work completes before the call returns.
 *   - Searches run concurrently with each other and with writes. A search
 *     briefly takes the engine lock to pin the current snapshot generation
 *     and copy its eligible row ranges, then scores, selects top-k and
 *     hydrates without the engine lock, using a per-search score buffer and
 *     a pooled read-only SQLite connection.
 *   - Appends, deletes, compaction, rebuilds, stats and backup are
 *     serialized by the engine lock. Rows a search scores are never modified
 *     while it runs: appends write beyond the pinned ranges, compaction
 *     installs a new generation (the old one is freed when unpinned), and
 *     deletes set atomic tombstone bits.
 *   - Lock order: the engine lock and the reader-pool lock are never held
 *     together; no engine lock is held during backend scoring or hydration.
 *   - Batching: when every scoring lane of a backend is busy, concurrent
 *     searches over the same snapshot generation with compatible filters are
 *     coalesced into one backend submission (up to batch_max queries) that
 *     reads the matrix once. Results equal unbatched scoring. A search never
 *     waits on a timer; with idle lanes it is scored immediately.
 *   - Visibility: a search that starts after an append or delete returns
 *     reflects it. A search concurrent with a delete may omit the deleted
 *     event (it is never returned after the delete is acknowledged).
 *
 * Publication
 *   - Appends and deletes publish incrementally: new vectors go to an
 *     append-only delta segment and deletes become tombstones; a threshold
 *     triggers an in-memory compaction (or a rebuild from SQLite if the
 *     transient copy would exceed the budget). Search results are identical
 *     to a full rebuild.
 *
 * Units
 *   - Byte offsets are into the exact original UTF-8 event text.
 *   - Timestamps are UTC milliseconds since the Unix epoch.
 *   - Durations are nanoseconds from a monotonic clock.
 *   - Vectors are FP32; they are normalized once on input. Scores are dot
 *     products of normalized vectors (cosine similarity), not probabilities.
 *
 * Errors
 *   - Every function returns mem_status. Invalid public input never aborts.
 *   - If err is non-NULL it receives a NUL-terminated message that never
 *     contains event text, vectors or secrets.
 */
#ifndef MEMORY_H
#define MEMORY_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#define MEM_ABI_VERSION 8u /* 8: expiry, writer quotas, dedupe (mem_append_ex) */

#define MEM_MAX_TOP_K 100u
#define MEM_MAX_DIM 4096u
#define MEM_MAX_CHUNK_TOKENS 256u
#define MEM_MAX_CHUNKS_PER_EVENT 4096u
#define MEM_MAX_TEXT_BYTES (16u * 1024u * 1024u)
#define MEM_MAX_METADATA_BYTES (64u * 1024u)
#define MEM_MAX_ID_BYTES 256u
#define MEM_DEFAULT_MAX_NATIVE_BYTES (2ull * 1024ull * 1024ull * 1024ull)
/* auto backend: searches scanning fewer eligible vectors than this use the
 * optimized CPU backend, larger ones use Metal. Provisional default until
 * calibrated by the M2 benchmark; override via mem_open_options. */
#define MEM_DEFAULT_AUTO_GPU_MIN_ROWS 16384u

typedef enum mem_status {
    MEM_OK = 0,
    MEM_ERR_INVALID = 1,     /* invalid argument            -> 400 / INVALID_ARGUMENT */
    MEM_ERR_CONFLICT = 2,    /* conflicting replay/profile  -> 409 / ALREADY_EXISTS */
    MEM_ERR_NOT_FOUND = 3,   /* missing event               -> 404 / NOT_FOUND */
    MEM_ERR_RESOURCE = 4,    /* budget/limit exceeded       -> 429 / RESOURCE_EXHAUSTED */
    MEM_ERR_UNAVAILABLE = 5, /* backend/index unavailable   -> 503 / UNAVAILABLE */
    MEM_ERR_IO = 6,          /* storage I/O failure         -> 500 / INTERNAL */
    MEM_ERR_CORRUPT = 7,     /* malformed persisted data    -> 500 / INTERNAL */
    MEM_ERR_INTERNAL = 8     /* unexpected                  -> 500 / INTERNAL */
} mem_status;

typedef enum mem_backend_kind {
    MEM_BACKEND_AUTO = 0,    /* Metal for large scans, optimized CPU otherwise or if
                                Metal is unavailable; reports reason per call */
    MEM_BACKEND_CPU = 1,     /* optimized CPU */
    MEM_BACKEND_CPU_REF = 2, /* scalar reference */
    MEM_BACKEND_METAL = 3    /* Metal; fails clearly if unavailable */
} mem_backend_kind;

typedef struct mem_error {
    char message[256];
} mem_error;

/* Embedding profile. One profile per database in V0. All strings required. */
typedef struct mem_profile {
    const char *id;
    uint32_t dim;
    const char *provider;
    const char *model;
    const char *revision;
    const char *tokenizer;
    const char *normalization;
} mem_profile;

typedef struct mem_open_options {
    size_t struct_size;            /* sizeof(mem_open_options) */
    const char *path;              /* database file path (required) */
    mem_backend_kind backend;
    uint64_t max_native_bytes;     /* 0 = MEM_DEFAULT_MAX_NATIVE_BYTES */
    uint32_t busy_timeout_ms;      /* 0 = 5000 */
    bool synchronous_normal;       /* false (default) = synchronous FULL */
    const mem_profile *profile;    /* NULL = use the profile stored in the DB */
    uint32_t debug_flags;          /* test hooks; ignored unless built with them */
    uint64_t auto_gpu_min_rows;    /* auto only; 0 = MEM_DEFAULT_AUTO_GPU_MIN_ROWS */
    uint32_t batch_max;            /* max searches coalesced per backend submission;
                                      0 = default (16), 1 = no batching */
} mem_open_options;

/* Test hooks (only honoured when built with MEM_ENABLE_TEST_HOOKS). */
#define MEM_DEBUG_CRASH_BEFORE_COMMIT 0x1u /* _exit(77) mid-transaction */
#define MEM_DEBUG_FAIL_PUBLISH_ONCE 0x2u   /* next snapshot publication fails */
#define MEM_DEBUG_CRASH_IN_COMPACTION 0x4u /* _exit(78) midway through a compaction */

typedef struct mem_chunk_input {
    uint32_t byte_start;      /* inclusive, on a UTF-8 boundary */
    uint32_t byte_end;        /* exclusive, on a UTF-8 boundary */
    uint32_t token_count;     /* 1..MEM_MAX_CHUNK_TOKENS */
    const float *vector;      /* profile dim floats; normalized by the engine */
} mem_chunk_input;

typedef struct mem_event_input {
    const char *namespace_;   /* required, 1..MEM_MAX_ID_BYTES */
    const char *event_id;     /* required, unique within namespace */
    const char *conversation_id; /* required, 1..MEM_MAX_ID_BYTES */
    int64_t ordinal;          /* stable order within the conversation */
    const char *role;         /* required, e.g. "user" */
    const uint8_t *text;      /* exact original UTF-8 bytes (may contain NUL) */
    size_t text_len;
    int64_t created_at_ms;    /* UTC, >= 0 */
    const uint8_t *metadata;  /* optional UTF-8 (JSON by convention) */
    size_t metadata_len;
    const char *tokenizer;    /* tokenizer version used for token_count */
    const char *profile_id;   /* must equal the database profile */
    const mem_chunk_input *chunks; /* sorted, non-overlapping */
    uint32_t chunk_count;
    /* ABI 6: event IDs in the same namespace that this event replaces. They
     * stay stored (exact bytes) but are hidden from search unless a request
     * sets include_superseded. Each must exist (earlier in the database or
     * earlier in the same batch) and differ from this event. NULL/0 = none. */
    const char *const *supersedes;
    uint32_t supersedes_count;    /* <= MEM_MAX_SUPERSEDES */
    /* ABI 8: absolute expiry (UTC ms, > 0); 0 = never. Expired events are
     * removed by mem_delete_expired (the normal delete path). */
    int64_t expires_at_ms;
} mem_event_input;

#define MEM_MAX_SUPERSEDES 64u

typedef struct mem_append_result {
    int64_t event_pk;         /* internal stable event key */
    int64_t first_chunk_id;   /* chunk IDs are first..first+chunk_count-1 */
    uint32_t chunk_count;
    bool replayed;            /* identical replay of an existing event */
    /* ABI 8: with mem_append_options.dedupe, the event was not stored because
     * a live event with the same namespace, role and exact text exists;
     * event_pk/first_chunk_id/chunk_count describe that event. */
    bool duplicate;
    char duplicate_of[MEM_MAX_ID_BYTES + 1]; /* its event_id */
} mem_append_result;

typedef enum mem_search_mode {
    MEM_SEARCH_DENSE = 0,   /* exact dot product over normalized vectors (needs query/dim) */
    MEM_SEARCH_LEXICAL = 1, /* BM25 over each chunk's exact text, FTS5 (needs query_text) */
    MEM_SEARCH_HYBRID = 2   /* reciprocal rank fusion (k = MEM_RRF_K) of dense and lexical
                               top-N, N = max(MEM_HYBRID_MIN_CANDIDATES, 5 * top_k) */
} mem_search_mode;

#define MEM_RRF_K 60u
#define MEM_HYBRID_MIN_CANDIDATES 50u
#define MEM_MAX_QUERY_TEXT_BYTES 4096u

typedef struct mem_search_request {
    size_t struct_size;       /* sizeof(mem_search_request) */
    const char *namespace_;   /* required; applied before scoring */
    const char *conversation_id; /* optional filter; NULL = all */
    const float *query;       /* dense/hybrid: query vector (normalized by the engine) */
    uint32_t dim;
    uint32_t top_k;           /* 1..MEM_MAX_TOP_K */
    /* ABI 5 (callers with a smaller struct_size get MEM_SEARCH_DENSE): */
    mem_search_mode mode;
    const char *query_text;   /* lexical/hybrid: UTF-8, <= MEM_MAX_QUERY_TEXT_BYTES. Each
                                 whitespace-separated word is matched as a quoted FTS5
                                 phrase and words are OR-ed (no FTS query syntax). */
    /* ABI 6 (smaller struct_size = false): also return superseded events. */
    bool include_superseded;
} mem_search_request;

typedef struct mem_hit {
    int64_t chunk_id;
    int64_t event_pk;
    const char *event_id;
    const char *namespace_;
    const char *conversation_id;
    const char *role;
    int64_t ordinal;
    int64_t created_at_ms;
    uint32_t byte_start;
    uint32_t byte_end;
    const uint8_t *span;      /* raw source bytes [byte_start, byte_end) */
    size_t span_len;
    float score;              /* dense: cosine; lexical: -bm25 (higher is better);
                                 hybrid: reciprocal-rank-fusion score */
    /* ABI 5: per-signal provenance (rank 0 = not in that candidate list). */
    uint32_t dense_rank;
    uint32_t lexical_rank;
    float dense_score;        /* cosine, valid when dense_rank > 0 */
    float lexical_score;      /* -bm25, valid when lexical_rank > 0 */
    /* ABI 6: event_id of the event that superseded this one, or NULL. */
    const char *superseded_by;
} mem_hit;

typedef struct mem_timings {
    uint64_t total_ns;
    uint64_t score_ns;        /* backend dot products incl. dispatch/sync */
    uint64_t dispatch_ns;     /* backend-reported submit time (0 on CPU) */
    uint64_t sync_ns;         /* backend-reported wait time (0 on CPU) */
    uint64_t topk_ns;
    uint64_t hydrate_ns;      /* SQLite lookup of hit provenance */
    uint64_t rebuild_ns;      /* dirty-index rebuild performed by this call */
    uint64_t gpu_ns;          /* device-reported GPU execution time (supplementary) */
    uint32_t batch_size;      /* searches that shared this search's submission (1 = alone) */
    uint64_t lexical_ns;      /* FTS5/BM25 candidate query (lexical/hybrid) */
} mem_timings;

typedef struct mem_results {
    uint32_t count;
    mem_hit *hits;            /* sorted by score desc, chunk_id asc */
    uint64_t eligible;        /* dense/hybrid: vectors scanned after filtering;
                                 lexical: lexical candidates considered (<= top_k) */
    const char *backend;      /* effective backend that scored this query */
    const char *profile_id;
    mem_timings timings;
} mem_results;

typedef struct mem_stats_out {
    size_t struct_size;       /* sizeof(mem_stats_out) */
    uint64_t events;
    uint64_t chunks;
    uint64_t vectors;
    uint32_t dim;
    char profile_id[MEM_MAX_ID_BYTES + 1];
    char backend[32];         /* primary backend */
    char backend_reason[192]; /* how it was selected (auto policy, fallbacks) */
    char backend_device[64];  /* hardware the primary backend runs on */
    bool index_dirty;
    uint64_t native_bytes;
    uint64_t native_bytes_peak;
    uint64_t native_bytes_budget;
    uint64_t native_allocs;   /* cumulative allocation count */
    uint64_t snapshot_rebuilds;
    uint64_t searches;
    uint64_t backend_dispatches; /* searches scored by a backend (per query) */
    uint64_t gpu_dispatches;  /* searches scored by a completed GPU submission */
    uint64_t cpu_dispatches;  /* searches scored by a CPU backend */
    uint64_t db_bytes;        /* main database file size (excl. WAL) */
    uint64_t delta_rows;      /* vectors in the append-only delta segment */
    uint64_t tombstones;      /* deleted vectors masked until compaction */
    uint64_t compactions;     /* in-memory base+delta merges */
    uint64_t delta_publishes; /* writes published incrementally (no rebuild) */
    uint64_t submissions;     /* backend scoring submissions (one per batch) */
    uint64_t batched_queries; /* searches that shared a submission with others */
} mem_stats_out;

typedef struct mem_db mem_db;

uint32_t mem_abi_version(void);
const char *mem_status_name(mem_status status);

mem_status mem_open(const mem_open_options *opts, mem_db **out, mem_error *err);
/* Closes and frees the handle. Safe with NULL. */
void mem_close(mem_db *db);

/* Atomically appends a batch of events (all or nothing). out must have
 * room for count results. Returns only after commit and snapshot
 * publication; if publication fails the data is committed, the index is
 * marked dirty (rebuilt before the next successful search) and
 * MEM_ERR_UNAVAILABLE is returned — an identical replay then succeeds. */
mem_status mem_append(mem_db *db, const mem_event_input *events, uint32_t count,
                      mem_append_result *out, mem_error *err);

/* ABI 8: append options. Quotas are checked inside the append transaction
 * against the writer's stored state, so concurrent appends cannot overshoot;
 * an over-quota batch fails with MEM_ERR_RESOURCE and stores nothing. */
typedef struct mem_append_options {
    size_t struct_size;       /* sizeof(mem_append_options) */
    const char *writer;       /* identity recorded on new events; NULL = none */
    int64_t now_ms;           /* UTC ms for the quota day and dedupe expiry; 0 = wall clock */
    uint64_t max_events;      /* writer's stored events after the batch; 0 = unlimited */
    uint64_t max_bytes_per_day; /* writer's text bytes in now's UTC day; 0 = unlimited */
    /* Skip storing a new event whose namespace, role and exact text equal a
     * stored event that is neither superseded nor expired. An event whose
     * event_id already exists takes the replay path as usual; events with
     * supersedes are never deduplicated. */
    bool dedupe;
} mem_append_options;

/* mem_append with options (NULL opts = mem_append). Quotas need a writer. */
mem_status mem_append_ex(mem_db *db, const mem_event_input *events, uint32_t count,
                         const mem_append_options *opts, mem_append_result *out,
                         mem_error *err);

/* Deletes every event with expires_at_ms <= now_ms (0 = wall clock) through
 * the normal delete path, at most max events (0 = all). Reports how many were
 * deleted and the earliest remaining expiry (0 = none). */
mem_status mem_delete_expired(mem_db *db, int64_t now_ms, uint32_t max, uint64_t *deleted,
                              int64_t *next_expiry_ms, mem_error *err);

/* A writer's stored events and text bytes written in now_ms's UTC day. */
mem_status mem_writer_usage(mem_db *db, const char *writer, int64_t now_ms,
                            uint64_t *events, uint64_t *bytes_today, mem_error *err);

mem_status mem_search(mem_db *db, const mem_search_request *req, mem_results **out,
                      mem_error *err);
void mem_free_results(mem_results *results);

/* Conversation context around one event: up to `before` events preceding and
 * `after` events following it in the same namespace and conversation, in
 * conversation order (ordinal, then insertion order), excluding the event
 * itself. Superseded events are skipped unless include_superseded. */
#define MEM_MAX_CONTEXT 10u

typedef struct mem_context_event {
    const char *event_id;
    const char *role;
    int64_t ordinal;
    int64_t created_at_ms;
    int32_t position;         /* -before..-1 preceding, 1..after following */
    const uint8_t *text;      /* exact original bytes */
    size_t text_len;
    const char *superseded_by; /* NULL unless superseded */
} mem_context_event;

typedef struct mem_context {
    uint32_t count;
    mem_context_event *events; /* ordered: preceding (oldest first), then following */
} mem_context;

mem_status mem_conversation_window(mem_db *db, const char *namespace_, const char *event_id,
                                   uint32_t before, uint32_t after, bool include_superseded,
                                   mem_context **out, mem_error *err);
void mem_free_context(mem_context *ctx);

/* Deletes an event and its chunks/vectors. Logical deletion only: data may
 * persist in backups, WAL frames or SSD blocks. */
mem_status mem_delete(mem_db *db, const char *namespace_, const char *event_id,
                      mem_error *err);

mem_status mem_stats(mem_db *db, mem_stats_out *out, mem_error *err);

/* Per-namespace counts: events, and chunks with a stored vector. O(rows in
 * the namespace) via SQLite indexes. A namespace with no events gives 0/0. */
mem_status mem_namespace_stats(mem_db *db, const char *namespace_, uint64_t *events,
                               uint64_t *vectors, mem_error *err);

/* Cheap readiness probe (O(1)): storage answers a query and the backend
 * is initialized. Unlike mem_stats it does not count rows. */
mem_status mem_ready(mem_db *db, mem_error *err);

/* Consistent snapshot via the SQLite backup API. dest_path must not exist. */
mem_status mem_backup(mem_db *db, const char *dest_path, mem_error *err);

#ifdef __cplusplus
}
#endif

#endif /* MEMORY_H */
