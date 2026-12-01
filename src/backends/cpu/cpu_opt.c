/* Optimized CPU backend: same algorithm as cpu-ref (exact FP32 dot product
 * per row, FP32 accumulation, CPU top-k in the core) but using NEON FMA with
 * four independent accumulators on AArch64. Elsewhere it falls back to a
 * plain loop that the compiler may auto-vectorize, reported as "cpu-generic". */
#include <stdlib.h>

#include "../backend.h"

#if defined(__aarch64__) && defined(__ARM_NEON)
#include <arm_neon.h>
#define CPU_OPT_NAME "cpu-neon"
#define CPU_OPT_NEON 1
#else
#define CPU_OPT_NAME "cpu-generic"
#define CPU_OPT_NEON 0
#endif

typedef struct cpu_opt_snapshot {
    const float *matrix;
    uint64_t rows;
    uint32_t dim;
} cpu_opt_snapshot;

static mem_status cpu_opt_create(void **state, char *msg, size_t msg_len) {
    (void)msg;
    (void)msg_len;
    *state = NULL;
    return MEM_OK;
}

static void cpu_opt_destroy(void *state) { (void)state; }

static void cpu_opt_capabilities(void *state, mem_backend_caps *out) {
    (void)state;
    *out = (mem_backend_caps){.name = CPU_OPT_NAME, .gpu = false, .max_dim = MEM_MAX_DIM, .device = "cpu"};
}

static mem_status cpu_opt_load(void *state, const mem_snapshot_view *view, void **snap,
                               char *msg, size_t msg_len) {
    (void)state;
    (void)msg;
    (void)msg_len;
    cpu_opt_snapshot *s = malloc(sizeof *s);
    if (s == NULL) {
        return MEM_ERR_RESOURCE;
    }
    *s = (cpu_opt_snapshot){
        .matrix = view->matrix, .rows = view->rows, .dim = view->dim};
    *snap = s;
    return MEM_OK;
}

static inline float dot(const float *a, const float *b, size_t n) {
#if CPU_OPT_NEON
    float32x4_t acc0 = vdupq_n_f32(0.0f), acc1 = acc0, acc2 = acc0, acc3 = acc0;
    size_t j = 0;
    for (; j + 16 <= n; j += 16) {
        acc0 = vfmaq_f32(acc0, vld1q_f32(a + j), vld1q_f32(b + j));
        acc1 = vfmaq_f32(acc1, vld1q_f32(a + j + 4), vld1q_f32(b + j + 4));
        acc2 = vfmaq_f32(acc2, vld1q_f32(a + j + 8), vld1q_f32(b + j + 8));
        acc3 = vfmaq_f32(acc3, vld1q_f32(a + j + 12), vld1q_f32(b + j + 12));
    }
    for (; j + 4 <= n; j += 4) {
        acc0 = vfmaq_f32(acc0, vld1q_f32(a + j), vld1q_f32(b + j));
    }
    float acc = vaddvq_f32(vaddq_f32(vaddq_f32(acc0, acc1), vaddq_f32(acc2, acc3)));
    for (; j < n; j++) {
        acc += a[j] * b[j];
    }
    return acc;
#else
    float acc = 0.0f;
    for (size_t j = 0; j < n; j++) {
        acc += a[j] * b[j];
    }
    return acc;
#endif
}

static mem_status cpu_opt_score(void *state, void *snap, const float *query,
                                const mem_row_range *ranges, uint32_t nranges, float *out,
                                size_t out_alloc, mem_backend_timing *timing, char *msg,
                                size_t msg_len) {
    (void)state;
    (void)msg;
    (void)msg_len;
    const cpu_opt_snapshot *s = snap;
    const size_t dim = s->dim;
    size_t k = 0;
    for (uint32_t r = 0; r < nranges; r++) {
        const uint64_t lo = ranges[r].lo, hi = ranges[r].hi;
        if (lo > hi || hi > s->rows || (hi - lo) > out_alloc / sizeof(float) - k) {
            return MEM_ERR_INTERNAL;
        }
        const float *row = s->matrix + (size_t)lo * dim;
        for (uint64_t i = lo; i < hi; i++, row += dim) {
            out[k++] = dot(row, query, dim);
        }
    }
    *timing = (mem_backend_timing){0};
    return MEM_OK;
}

/* Rows per block: 64 rows x 768 dims x 4 B = 192 KiB, within the M2 P-core
 * L2 slice; each block is streamed from memory once and reused from cache
 * for every query in the batch. Per (row, query) the dot product is the same
 * function as cpu_opt_score, so results are bitwise identical. */
#define CPU_OPT_BLOCK_ROWS 64u

static mem_status cpu_opt_score_batch(void *state, void *snap, const float *queries, uint32_t nq,
                                      const mem_row_range *ranges, uint32_t nranges, float *out,
                                      size_t out_alloc, uint64_t stride,
                                      mem_backend_timing *timing, char *msg, size_t msg_len) {
    (void)state;
    (void)msg;
    (void)msg_len;
    const cpu_opt_snapshot *s = snap;
    const size_t dim = s->dim;
    uint64_t total = 0;
    for (uint32_t r = 0; r < nranges; r++) {
        if (ranges[r].lo > ranges[r].hi || ranges[r].hi > s->rows) {
            return MEM_ERR_INTERNAL;
        }
        total += ranges[r].hi - ranges[r].lo;
    }
    if (nq == 0 || total > stride ||
        (nq - 1) * stride + total > (uint64_t)(out_alloc / sizeof(float))) {
        return MEM_ERR_INTERNAL;
    }
    size_t k = 0;
    for (uint32_t r = 0; r < nranges; r++) {
        for (uint64_t lo = ranges[r].lo; lo < ranges[r].hi; lo += CPU_OPT_BLOCK_ROWS) {
            uint64_t hi = lo + CPU_OPT_BLOCK_ROWS < ranges[r].hi ? lo + CPU_OPT_BLOCK_ROWS : ranges[r].hi;
            for (uint32_t j = 0; j < nq; j++) {
                const float *q = queries + (size_t)j * dim;
                float *o = out + (size_t)j * stride + k;
                const float *row = s->matrix + (size_t)lo * dim;
                for (uint64_t i = lo; i < hi; i++, row += dim) {
                    *o++ = dot(row, q, dim);
                }
            }
            k += hi - lo;
        }
    }
    *timing = (mem_backend_timing){0};
    return MEM_OK;
}

static void cpu_opt_release(void *state, void *snap) {
    (void)state;
    free(snap);
}

const mem_backend_ops mem_backend_cpu_opt_ops = {
    .create = cpu_opt_create,
    .destroy = cpu_opt_destroy,
    .capabilities = cpu_opt_capabilities,
    .load_snapshot = cpu_opt_load,
    .score = cpu_opt_score,
    .score_batch = cpu_opt_score_batch,
    .release_snapshot = cpu_opt_release,
};
