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

/* Snapshot view handed to a backend. Both buffers are page aligned and
 * their allocation sizes are multiples of the page size so that GPU backends
 * may wrap them without copying. `rows` is the row capacity: rows beyond the
 * populated count are appended in place by the core (never while a score()
 * call on this snapshot is in flight), so backends must not cache contents. */
typedef struct mem_snapshot_view {
    const float *matrix;    /* rows x dim, row-major, normalized */
    size_t matrix_alloc_bytes;
    float *scores;          /* rows floats, written by score() */
    size_t scores_alloc_bytes;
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
    /* For every range r: scores[i] = dot(matrix[i], query) for i in [r.lo, r.hi).
     * Ranges are non-empty, within the snapshot and non-overlapping. GPU
     * backends score all ranges in one submission and wait once. */
    mem_status (*score)(void *state, void *snap, const float *query, const mem_row_range *ranges,
                        uint32_t nranges, mem_backend_timing *timing, char *msg, size_t msg_len);
    void (*release_snapshot)(void *state, void *snap);
} mem_backend_ops;

extern const mem_backend_ops mem_backend_cpu_ref_ops;
extern const mem_backend_ops mem_backend_cpu_opt_ops;
#ifdef MEM_HAVE_METAL
extern const mem_backend_ops mem_backend_metal_ops;
#endif

#endif
