/* Exact-search backend interface. Backends are synchronous: score() returns
 * only after all device work referencing the snapshot or query completes.
 * The core owns the matrix and score buffers and keeps them alive until
 * release_snapshot() returns. Backends never retain caller query pointers. */
#ifndef MEM_BACKEND_H
#define MEM_BACKEND_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#include "memory.h"

typedef struct mem_backend_caps {
    const char *name;       /* effective backend name, e.g. "cpu-ref" */
    bool gpu;
    uint32_t max_dim;
    char device[64];        /* hardware description, e.g. "Apple M2" */
} mem_backend_caps;

typedef struct mem_backend_timing {
    uint64_t dispatch_ns;   /* encode + commit */
    uint64_t sync_ns;       /* wait for completion */
    uint64_t gpu_ns;        /* device-reported execution time (supplementary) */
    uint32_t gpu_completed; /* 1 if a GPU command buffer completed */
} mem_backend_timing;

/* Snapshot view handed to a backend. The matrix is page aligned and its
 * allocation size is a multiple of the page size so that GPU backends may
 * wrap it without copying. `rows` is the row capacity: rows beyond those a
 * search scores may be appended in place by the core concurrently with
 * score() calls (never rows inside a range being scored), so backends must
 * not cache matrix contents. */
typedef struct mem_snapshot_view {
    const float *matrix;    /* rows x dim, row-major, normalized */
    size_t matrix_alloc_bytes;
    uint64_t rows;
    uint32_t dim;
} mem_snapshot_view;

typedef struct mem_backend mem_backend;

/* Half-open row range [lo, hi) into the snapshot. */
typedef struct mem_row_range {
    uint64_t lo, hi;
} mem_row_range;

typedef struct mem_backend_ops {
    mem_status (*create)(void **state, char *msg, size_t msg_len);
    void (*destroy)(void *state);
    void (*capabilities)(void *state, mem_backend_caps *out);
    mem_status (*load_snapshot)(void *state, const mem_snapshot_view *view, void **snap,
                                char *msg, size_t msg_len);
    /* Scores every row of every range in order into `out`: the k-th scored
     * row (counting across ranges) gets out[k] = dot(matrix[row], query).
     * `out` is page aligned with `out_alloc` bytes (a page multiple) so GPU
     * backends can wrap it. Thread-safe: concurrent calls on the same
     * snapshot with different `out` buffers are allowed. GPU backends score
     * all ranges in one submission and wait once. */
    mem_status (*score)(void *state, void *snap, const float *query, const mem_row_range *ranges,
                        uint32_t nranges, float *out, size_t out_alloc,
                        mem_backend_timing *timing, char *msg, size_t msg_len);
    /* Batched form of score() for nq queries (row-major nq x dim): scores
     * every row of every range in order; query j's k-th scored row goes to
     * out[j * stride + k]. Results must equal nq separate score() calls.
     * Reads each matrix row once for the whole batch (CPU: row blocks
     * reused from cache; GPU: one submission). */
    mem_status (*score_batch)(void *state, void *snap, const float *queries, uint32_t nq,
                              const mem_row_range *ranges, uint32_t nranges, float *out,
                              size_t out_alloc, uint64_t stride, mem_backend_timing *timing,
                              char *msg, size_t msg_len);
    void (*release_snapshot)(void *state, void *snap);
} mem_backend_ops;

#define MEM_BATCH_MAX 16u

extern const mem_backend_ops mem_backend_cpu_ref_ops;
extern const mem_backend_ops mem_backend_cpu_opt_ops;
#ifdef MEM_HAVE_METAL
extern const mem_backend_ops mem_backend_metal_ops;
#endif

#endif
