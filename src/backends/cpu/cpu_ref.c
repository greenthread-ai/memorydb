/* Scalar reference backend: sequential FP32 dot products, no SIMD intent. */
#include <stdlib.h>

#include "../backend.h"

typedef struct cpu_ref_snapshot {
    const float *matrix;
    uint64_t rows;
    uint32_t dim;
} cpu_ref_snapshot;

static mem_status cpu_ref_create(void **state, char *msg, size_t msg_len) {
    (void)msg;
    (void)msg_len;
    *state = NULL;
    return MEM_OK;
}

static void cpu_ref_destroy(void *state) { (void)state; }

static void cpu_ref_capabilities(void *state, mem_backend_caps *out) {
    (void)state;
    *out = (mem_backend_caps){.name = "cpu-ref", .gpu = false, .max_dim = MEM_MAX_DIM, .device = "cpu"};
}

static mem_status cpu_ref_load(void *state, const mem_snapshot_view *view, void **snap,
                               char *msg, size_t msg_len) {
    (void)state;
    (void)msg;
    (void)msg_len;
    cpu_ref_snapshot *s = malloc(sizeof *s);
    if (s == NULL) {
        return MEM_ERR_RESOURCE;
    }
    *s = (cpu_ref_snapshot){
        .matrix = view->matrix, .rows = view->rows, .dim = view->dim};
    *snap = s;
    return MEM_OK;
}

#if defined(__clang__)
#define MEM_NO_VECTORIZE _Pragma("clang loop vectorize(disable) interleave(disable)")
#else
#define MEM_NO_VECTORIZE
#endif

static mem_status cpu_ref_score(void *state, void *snap, const float *query,
                                const mem_row_range *ranges, uint32_t nranges, float *out,
                                size_t out_alloc, mem_backend_timing *timing, char *msg,
                                size_t msg_len) {
    (void)state;
    (void)msg;
    (void)msg_len;
    const cpu_ref_snapshot *s = snap;
    const size_t dim = s->dim;
    size_t k = 0;
    for (uint32_t r = 0; r < nranges; r++) {
        const uint64_t lo = ranges[r].lo, hi = ranges[r].hi;
        if (lo > hi || hi > s->rows || (hi - lo) > out_alloc / sizeof(float) - k) {
            return MEM_ERR_INTERNAL;
        }
        for (uint64_t i = lo; i < hi; i++) {
            const float *row = s->matrix + (size_t)i * dim;
            float acc = 0.0f;
            MEM_NO_VECTORIZE
            for (size_t j = 0; j < dim; j++) {
                acc += row[j] * query[j];
            }
            out[k++] = acc;
        }
    }
    *timing = (mem_backend_timing){0};
    return MEM_OK;
}

/* Reference batch: literally nq independent scalar scores. */
static mem_status cpu_ref_score_batch(void *state, void *snap, const float *queries, uint32_t nq,
                                      const mem_row_range *ranges, uint32_t nranges, float *out,
                                      size_t out_alloc, uint64_t stride,
                                      mem_backend_timing *timing, char *msg, size_t msg_len) {
    const cpu_ref_snapshot *s = snap;
    if (nq == 0 || (nq - 1) * stride > (uint64_t)(out_alloc / sizeof(float))) {
        return MEM_ERR_INTERNAL;
    }
    for (uint32_t j = 0; j < nq; j++) {
        size_t off = (size_t)j * stride;
        mem_status st = cpu_ref_score(state, snap, queries + (size_t)j * s->dim, ranges, nranges,
                                      out + off, out_alloc - off * sizeof(float), timing, msg,
                                      msg_len);
        if (st != MEM_OK) {
            return st;
        }
    }
    return MEM_OK;
}

static void cpu_ref_release(void *state, void *snap) {
    (void)state;
    free(snap);
}

const mem_backend_ops mem_backend_cpu_ref_ops = {
    .create = cpu_ref_create,
    .destroy = cpu_ref_destroy,
    .capabilities = cpu_ref_capabilities,
    .load_snapshot = cpu_ref_load,
    .score = cpu_ref_score,
    .score_batch = cpu_ref_score_batch,
    .release_snapshot = cpu_ref_release,
};
