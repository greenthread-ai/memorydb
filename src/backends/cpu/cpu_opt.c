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

/* Canonical accumulation order for every (row, query) pair, whatever the
 * tile shape: one 4-lane accumulator over dims in steps of 4 (FMA), then a
 * horizontal add, then the scalar tail. Every kernel below uses exactly this
 * order, so scores are bitwise identical whether a query is scored alone or
 * inside a batch, and across tile shapes. */
#if CPU_OPT_NEON
static inline float finish(float32x4_t acc, const float *a, const float *b, size_t j, size_t n) {
    float r = vaddvq_f32(acc);
    for (; j < n; j++) {
        r += a[j] * b[j];
    }
    return r;
}
#endif

static inline float dot(const float *a, const float *b, size_t n) {
#if CPU_OPT_NEON
    float32x4_t acc = vdupq_n_f32(0.0f);
    size_t j = 0;
    for (; j + 4 <= n; j += 4) {
        acc = vfmaq_f32(acc, vld1q_f32(a + j), vld1q_f32(b + j));
    }
    return finish(acc, a, b, j, n);
#else
    float acc = 0.0f;
    for (size_t j = 0; j < n; j++) {
        acc += a[j] * b[j];
    }
    return acc;
#endif
}

/* Four rows against one query: four independent accumulator chains keep the
 * FMA pipes busy; the query chunk is loaded once for four rows. */
static inline void dot_4r1q(const float *r0, size_t stride, const float *q, size_t n, float *out) {
#if CPU_OPT_NEON
    const float *r1 = r0 + stride, *r2 = r1 + stride, *r3 = r2 + stride;
    float32x4_t a0 = vdupq_n_f32(0.0f), a1 = a0, a2 = a0, a3 = a0;
    size_t j = 0;
    for (; j + 4 <= n; j += 4) {
        float32x4_t qv = vld1q_f32(q + j);
        a0 = vfmaq_f32(a0, vld1q_f32(r0 + j), qv);
        a1 = vfmaq_f32(a1, vld1q_f32(r1 + j), qv);
        a2 = vfmaq_f32(a2, vld1q_f32(r2 + j), qv);
        a3 = vfmaq_f32(a3, vld1q_f32(r3 + j), qv);
    }
    out[0] = finish(a0, r0, q, j, n);
    out[1] = finish(a1, r1, q, j, n);
    out[2] = finish(a2, r2, q, j, n);
    out[3] = finish(a3, r3, q, j, n);
#else
    for (int i = 0; i < 4; i++) {
        out[i] = dot(r0 + (size_t)i * stride, q, n);
    }
#endif
}

/* Four rows x two queries: 8 accumulators, 6 loads per 8 FMAs. */
static inline void dot_4r2q(const float *r0, size_t stride, const float *q0, size_t qstride,
                            size_t n, float *o0, float *o1) {
#if CPU_OPT_NEON
    const float *r1 = r0 + stride, *r2 = r1 + stride, *r3 = r2 + stride;
    const float *q1 = q0 + qstride;
    float32x4_t z = vdupq_n_f32(0.0f);
    float32x4_t a00 = z, a01 = z, a10 = z, a11 = z, a20 = z, a21 = z, a30 = z, a31 = z;
    size_t j = 0;
    for (; j + 4 <= n; j += 4) {
        float32x4_t x0 = vld1q_f32(r0 + j), x1 = vld1q_f32(r1 + j);
        float32x4_t x2 = vld1q_f32(r2 + j), x3 = vld1q_f32(r3 + j);
        float32x4_t y0 = vld1q_f32(q0 + j), y1 = vld1q_f32(q1 + j);
        a00 = vfmaq_f32(a00, x0, y0); a01 = vfmaq_f32(a01, x0, y1);
        a10 = vfmaq_f32(a10, x1, y0); a11 = vfmaq_f32(a11, x1, y1);
        a20 = vfmaq_f32(a20, x2, y0); a21 = vfmaq_f32(a21, x2, y1);
        a30 = vfmaq_f32(a30, x3, y0); a31 = vfmaq_f32(a31, x3, y1);
    }
    o0[0] = finish(a00, r0, q0, j, n); o1[0] = finish(a01, r0, q1, j, n);
    o0[1] = finish(a10, r1, q0, j, n); o1[1] = finish(a11, r1, q1, j, n);
    o0[2] = finish(a20, r2, q0, j, n); o1[2] = finish(a21, r2, q1, j, n);
    o0[3] = finish(a30, r3, q0, j, n); o1[3] = finish(a31, r3, q1, j, n);
#else
    for (int i = 0; i < 4; i++) {
        o0[i] = dot(r0 + (size_t)i * stride, q0, n);
        o1[i] = dot(r0 + (size_t)i * stride, q0 + qstride, n);
    }
#endif
}

/* Four rows x four queries: 16 accumulators; each step loads 4 row chunks
 * and 4 query chunks for 16 FMAs (0.5 loads per FMA instead of 2). */
static inline void dot_4r4q(const float *r0, size_t stride, const float *q0, size_t qstride,
                            size_t n, float *o0, float *o1, float *o2, float *o3) {
#if CPU_OPT_NEON
    const float *r1 = r0 + stride, *r2 = r1 + stride, *r3 = r2 + stride;
    const float *q1 = q0 + qstride, *q2 = q1 + qstride, *q3 = q2 + qstride;
    float32x4_t z = vdupq_n_f32(0.0f);
    float32x4_t a00 = z, a01 = z, a02 = z, a03 = z, a10 = z, a11 = z, a12 = z, a13 = z;
    float32x4_t a20 = z, a21 = z, a22 = z, a23 = z, a30 = z, a31 = z, a32 = z, a33 = z;
    size_t j = 0;
    for (; j + 4 <= n; j += 4) {
        float32x4_t x0 = vld1q_f32(r0 + j), x1 = vld1q_f32(r1 + j);
        float32x4_t x2 = vld1q_f32(r2 + j), x3 = vld1q_f32(r3 + j);
        float32x4_t y0 = vld1q_f32(q0 + j), y1 = vld1q_f32(q1 + j);
        float32x4_t y2 = vld1q_f32(q2 + j), y3 = vld1q_f32(q3 + j);
        a00 = vfmaq_f32(a00, x0, y0); a01 = vfmaq_f32(a01, x0, y1);
        a02 = vfmaq_f32(a02, x0, y2); a03 = vfmaq_f32(a03, x0, y3);
        a10 = vfmaq_f32(a10, x1, y0); a11 = vfmaq_f32(a11, x1, y1);
        a12 = vfmaq_f32(a12, x1, y2); a13 = vfmaq_f32(a13, x1, y3);
        a20 = vfmaq_f32(a20, x2, y0); a21 = vfmaq_f32(a21, x2, y1);
        a22 = vfmaq_f32(a22, x2, y2); a23 = vfmaq_f32(a23, x2, y3);
        a30 = vfmaq_f32(a30, x3, y0); a31 = vfmaq_f32(a31, x3, y1);
        a32 = vfmaq_f32(a32, x3, y2); a33 = vfmaq_f32(a33, x3, y3);
    }
    o0[0] = finish(a00, r0, q0, j, n); o1[0] = finish(a01, r0, q1, j, n);
    o2[0] = finish(a02, r0, q2, j, n); o3[0] = finish(a03, r0, q3, j, n);
    o0[1] = finish(a10, r1, q0, j, n); o1[1] = finish(a11, r1, q1, j, n);
    o2[1] = finish(a12, r1, q2, j, n); o3[1] = finish(a13, r1, q3, j, n);
    o0[2] = finish(a20, r2, q0, j, n); o1[2] = finish(a21, r2, q1, j, n);
    o2[2] = finish(a22, r2, q2, j, n); o3[2] = finish(a23, r2, q3, j, n);
    o0[3] = finish(a30, r3, q0, j, n); o1[3] = finish(a31, r3, q1, j, n);
    o2[3] = finish(a32, r3, q2, j, n); o3[3] = finish(a33, r3, q3, j, n);
#else
    const float *qs[4] = {q0, q0 + qstride, q0 + 2 * qstride, q0 + 3 * qstride};
    float *os[4] = {o0, o1, o2, o3};
    for (int i = 0; i < 4; i++) {
        for (int k = 0; k < 4; k++) {
            os[k][i] = dot(r0 + (size_t)i * stride, qs[k], n);
        }
    }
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
        uint64_t i = lo;
        for (; i + 4 <= hi; i += 4, row += 4 * dim, k += 4) {
            dot_4r1q(row, dim, query, dim, out + k);
        }
        for (; i < hi; i++, row += dim) {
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
            uint32_t j = 0;
            for (; j + 4 <= nq; j += 4) { /* 4 queries at a time */
                const float *q = queries + (size_t)j * dim;
                float *o0 = out + (size_t)j * stride + k, *o1 = o0 + stride;
                float *o2 = o1 + stride, *o3 = o2 + stride;
                const float *row = s->matrix + (size_t)lo * dim;
                uint64_t i = lo;
                for (; i + 4 <= hi; i += 4, row += 4 * dim, o0 += 4, o1 += 4, o2 += 4, o3 += 4) {
                    dot_4r4q(row, dim, q, dim, dim, o0, o1, o2, o3);
                }
                for (; i < hi; i++, row += dim) {
                    *o0++ = dot(row, q, dim);
                    *o1++ = dot(row, q + dim, dim);
                    *o2++ = dot(row, q + 2 * dim, dim);
                    *o3++ = dot(row, q + 3 * dim, dim);
                }
            }
            for (; j + 2 <= nq; j += 2) { /* a pair of remaining queries */
                const float *q = queries + (size_t)j * dim;
                float *o0 = out + (size_t)j * stride + k, *o1 = o0 + stride;
                const float *row = s->matrix + (size_t)lo * dim;
                uint64_t i = lo;
                for (; i + 4 <= hi; i += 4, row += 4 * dim, o0 += 4, o1 += 4) {
                    dot_4r2q(row, dim, q, dim, dim, o0, o1);
                }
                for (; i < hi; i++, row += dim) {
                    *o0++ = dot(row, q, dim);
                    *o1++ = dot(row, q + dim, dim);
                }
            }
            for (; j < nq; j++) { /* last odd query: same as a solo scan */
                const float *q = queries + (size_t)j * dim;
                float *o = out + (size_t)j * stride + k;
                const float *row = s->matrix + (size_t)lo * dim;
                uint64_t i = lo;
                for (; i + 4 <= hi; i += 4, row += 4 * dim, o += 4) {
                    dot_4r1q(row, dim, q, dim, o);
                }
                for (; i < hi; i++, row += dim) {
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
