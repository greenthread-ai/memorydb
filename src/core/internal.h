#ifndef MEM_INTERNAL_H
#define MEM_INTERNAL_H

#include <pthread.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "memory.h"
#include "sqlite3.h"
#include "../backends/backend.h"

#define MEM_APPLICATION_ID 0x4D454D31 /* "MEM1" */

/* ---- checked arithmetic ---- */
static inline bool mem_mul_size(size_t a, size_t b, size_t *out) {
    return !__builtin_mul_overflow(a, b, out);
}
static inline bool mem_add_size(size_t a, size_t b, size_t *out) {
    return !__builtin_add_overflow(a, b, out);
}

/* ---- errors ---- */
void mem_set_err(mem_error *err, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
mem_status mem_fail(mem_error *err, mem_status st, const char *fmt, ...)
    __attribute__((format(printf, 3, 4)));
mem_status mem_sqlite_status(int rc);

/* ---- misc utils ---- */
uint64_t mem_now_ns(void);
bool mem_utf8_valid(const uint8_t *s, size_t len);
bool mem_utf8_boundary(const uint8_t *s, size_t len, size_t off);
/* Validates a required identifier: non-NULL, 1..max bytes, valid UTF-8. */
bool mem_id_valid(const char *s, size_t max);
size_t mem_page_size(void);
size_t mem_round_page(size_t n);
/* Validates finiteness/non-zero norm and writes the normalized vector. */
bool mem_normalize(const float *in, uint32_t dim, float *out);
void mem_store_le_f32(const float *in, size_t n, uint8_t *out);
void mem_load_le_f32(const uint8_t *in, size_t n, float *out);

/* ---- tracked native allocations (per handle, no global state) ---- */
typedef struct mem_allocator {
    uint64_t current;
    uint64_t peak;
    uint64_t budget;
    uint64_t count;
} mem_allocator;

/* Page-aligned, zeroed allocation counted against the budget. */
void *mem_talloc_pages(mem_allocator *a, size_t bytes, size_t *alloc_bytes);
void *mem_talloc(mem_allocator *a, size_t bytes);
void mem_tfree(mem_allocator *a, void *p, size_t bytes);

/* ---- snapshot ---- */
typedef struct mem_conv_range {
    const char *name;
    uint64_t lo, hi;
} mem_conv_range;

typedef struct mem_ns_range {
    const char *name;
    uint64_t lo, hi;
    uint32_t conv_first, conv_count;
} mem_ns_range;

/* An append-only run of delta rows [lo, hi) for one (namespace,
 * conversation). Chunk IDs increase across and within runs. */
typedef struct mem_delta_run {
    char *ns;   /* tracked allocation holding "ns\0conv\0" */
    char *conv; /* points into the same allocation */
    size_t names_alloc;
    uint64_t lo, hi;
} mem_delta_run;

#define MEM_DELTA_MIN_ROWS 4096u
#define MEM_DELTA_MAX_RUNS 1024u

/* Snapshot layout: rows [0, rows) are the immutable base sorted by
 * (namespace, conversation, chunk_id) with contiguous ranges; rows
 * [rows, rows + delta_rows) are delta runs appended in commit order;
 * capacity is cap_rows. Deleted rows are marked in `tomb`. */
typedef struct mem_snapshot {
    uint64_t rows;       /* base rows */
    uint64_t delta_rows; /* populated delta rows */
    uint64_t cap_rows;   /* total row capacity (base + delta) */
    uint32_t dim;
    float *matrix; /* cap_rows x dim */
    size_t matrix_alloc;
    int64_t *chunk_ids; /* cap_rows */
    size_t chunk_ids_alloc;
    uint64_t *tomb; /* cap_rows bits */
    size_t tomb_alloc;
    uint64_t tomb_count;
    uint64_t *sup; /* cap_rows bits: event superseded (hidden unless requested) */
    size_t sup_alloc;
    uint64_t sup_count;
    mem_ns_range *ns;
    uint32_t ns_count;
    size_t ns_alloc;
    mem_conv_range *conv;
    uint32_t conv_count;
    size_t conv_alloc;
    char *strings;
    size_t strings_alloc;
    mem_delta_run *runs; /* MEM_DELTA_MAX_RUNS slots */
    uint32_t nruns;
    size_t runs_alloc;
    void *backend_snap[2]; /* per backend slot */
    size_t total_bytes;    /* tracked bytes owned by this snapshot */
    /* Generation lifetime (guarded by mem_db.mu): searches pin the current
     * snapshot; a replaced snapshot is retired and freed when unpinned. */
    uint32_t refs;
    bool retired;
} mem_snapshot;

/* Tombstone words and tomb_count are written under mem_db.mu and read by
 * unlocked searches, hence relaxed atomics. */
static inline bool mem_tomb_get(const mem_snapshot *s, uint64_t row) {
    return (__atomic_load_n(&s->tomb[row >> 6], __ATOMIC_RELAXED) >> (row & 63)) & 1u;
}
static inline uint64_t mem_tomb_count(const mem_snapshot *s) {
    return __atomic_load_n(&s->tomb_count, __ATOMIC_RELAXED);
}
static inline bool mem_sup_get(const mem_snapshot *s, uint64_t row) {
    return (__atomic_load_n(&s->sup[row >> 6], __ATOMIC_RELAXED) >> (row & 63)) & 1u;
}
static inline uint64_t mem_sup_count(const mem_snapshot *s) {
    return __atomic_load_n(&s->sup_count, __ATOMIC_RELAXED);
}

/* Delta capacity reserved beyond `live` rows when (re)building. */
static inline uint64_t mem_delta_capacity(uint64_t live) {
    uint64_t c = live / 8;
    return c < MEM_DELTA_MIN_ROWS ? MEM_DELTA_MIN_ROWS : c;
}

/* Upper bound on bytes a snapshot with `rows` live rows (plus its delta
 * capacity) needs. */
bool mem_snapshot_estimate(uint64_t rows, uint32_t dim, uint64_t groups, uint64_t string_bytes,
                           size_t *out);

/* ---- handle ---- */
typedef struct mem_profile_owned {
    bool present;
    char id[MEM_MAX_ID_BYTES + 1];
    uint32_t dim;
} mem_profile_owned;

/* Pooled page-aligned score output buffer (one per in-flight search). */
typedef struct mem_scratch {
    float *buf;
    size_t alloc;
} mem_scratch;

#define MEM_SCRATCH_POOL 16u
#define MEM_READERS_MAX 8u

/* Read-only SQLite connection used for hit hydration by searches. */
typedef struct mem_reader {
    sqlite3 *sql;
    sqlite3_stmt *hydrate;
    sqlite3_stmt *lexical; /* BM25 candidates within a namespace (and conversation) */
} mem_reader;

/* ------------------------------------------------------------ batching */

/* One search waiting to be scored as part of a batch. Lives on the
 * searching thread's stack until that thread returns. */
typedef struct mem_batch_member {
    const float *q; /* normalized query, dim floats */
    const mem_row_range *ranges;
    uint32_t nranges;
    /* Filled by the batch leader before `done` is set: */
    const float *scores;   /* this member's row of the batch output */
    const size_t *offs;    /* union offset of each of this member's ranges */
    mem_status st;
    char msg[200];
    mem_backend_timing bt;
    uint32_t batch_size;
    bool include_sup;
    bool done;
} mem_batch_member;

/* A batch of compatible searches: same pinned snapshot, ranges that share
 * starts (a member may lack rows that later delta appends added). Owned by
 * its leader's stack; the leader waits for every member before returning. */
typedef struct mem_batch {
    mem_snapshot *snap;
    mem_batch_member *m[MEM_BATCH_MAX];
    uint32_t n;
    mem_row_range uni[1 + MEM_DELTA_MAX_RUNS]; /* union of member ranges */
    uint32_t nuni;
    uint32_t remaining; /* members that have not finished top-k */
} mem_batch;

/* Per backend slot. Up to `lanes` submissions run concurrently; a search
 * that arrives when all lanes are busy joins (or starts) the pending batch,
 * which runs as soon as a lane frees. No timer: an idle system never waits. */
typedef struct mem_batcher {
    pthread_mutex_t mu;
    pthread_cond_t cv;
    uint32_t lanes;
    uint32_t running;
    mem_batch *pending;
} mem_batcher;

/* Lock order: `mu`, `rmu` and the batcher locks are never held together. Backend
 * score() calls and hydration run with no engine lock held. */
struct mem_db {
    pthread_mutex_t mu; /* writer/engine lock: everything below except the reader pool */
    sqlite3 *sql;       /* writer connection (appends, deletes, rebuilds, stats, backup) */
    char *path;
    mem_profile_owned profile;
    mem_allocator alloc;

    /* slot 0: primary backend; slot 1: optimized CPU used by auto for small
     * scans when slot 0 is a GPU backend. */
    struct mem_backend_slot {
        const mem_backend_ops *ops;
        void *state;
        mem_backend_caps caps;
    } slots[2];
    uint32_t nslots;
    uint64_t auto_gpu_min_rows; /* 0 = never route to slot 1 */
    char backend_reason[192];

    mem_snapshot *snap; /* NULL when dirty */
    bool dirty;
    uint64_t snap_groups;       /* (namespace, conversation) groups in snap */
    uint64_t snap_string_bytes; /* names arena size in snap */

    uint32_t debug_flags;
    uint64_t rebuilds;
    uint64_t searches;
    uint64_t dispatches;
    uint64_t gpu_dispatches;
    uint64_t cpu_dispatches;
    uint64_t compactions;
    uint64_t delta_publishes;

    uint32_t batch_max;        /* 1 disables batching */
    mem_batcher batchers[2];   /* per backend slot */
    uint32_t nbatchers;
    uint64_t submissions;      /* backend scoring submissions (guarded by mu) */
    uint64_t batched_queries;  /* queries scored in a submission of >= 2 */

    mem_scratch scratch[MEM_SCRATCH_POOL]; /* idle score buffers (guarded by mu) */
    uint32_t nscratch;

    pthread_mutex_t rmu; /* guards the reader pool */
    pthread_cond_t rcv;
    mem_reader *readers_idle[MEM_READERS_MAX];
    mem_reader readers[MEM_READERS_MAX];
    uint32_t nreaders, nidle;
};

mem_status mem_schema_open(mem_db *db, const mem_open_options *opts, mem_error *err);
mem_status mem_snapshot_rebuild(mem_db *db, mem_error *err);
void mem_snapshot_drop(mem_db *db);
/* Releases a pinned snapshot (caller holds mu); frees it if retired. */
void mem_snapshot_unpin(mem_db *db, mem_snapshot *s);
/* Publishes committed new events as delta rows (compacting or rebuilding
 * first if capacity is exhausted). On failure the snapshot is dropped
 * (index dirty) and the caller reports a publication failure. */
mem_status mem_snapshot_append(mem_db *db, const mem_event_input *events, uint32_t count,
                               const mem_append_result *res, mem_error *err);
/* Marks a deleted event's chunks as tombstones (compacting past threshold). */
mem_status mem_snapshot_tombstone(mem_db *db, const char *ns, const char *conv,
                                  const int64_t *chunk_ids, uint32_t n, mem_error *err);
/* Sets or clears the superseded flag of an event's chunks (caller holds
 * mu). Rows not in the snapshot are ignored only if the index is dirty. */
mem_status mem_snapshot_set_superseded(mem_db *db, const char *ns, const char *conv,
                                       const int64_t *chunk_ids, uint32_t n, bool on,
                                       mem_error *err);
/* Collects the row ranges eligible for a filter into out (capacity
 * 1 + MEM_DELTA_MAX_RUNS); returns the count and the total rows. */
uint32_t mem_snapshot_ranges(const mem_snapshot *s, const char *ns, const char *conv,
                             mem_row_range *out, uint64_t *rows);

/* Top-k selection over the scored rows of the given ranges, skipping
 * tombstoned rows: best by score desc, chunk id asc. Row i of range r is at
 * scores[offs[r] + (i - lo)], or, if offs is NULL, at the cumulative
 * position across ranges. *live receives the non-tombstoned row count. */
typedef struct mem_topk_item {
    float score;
    int64_t chunk_id;
} mem_topk_item;
uint32_t mem_topk(const mem_snapshot *s, const float *scores, const mem_row_range *ranges,
                  uint32_t nranges, const size_t *offs, uint32_t k, bool include_sup,
                  mem_topk_item *out, uint64_t *live);

#endif
