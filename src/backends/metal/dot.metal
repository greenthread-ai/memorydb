// Exact FP32 dot products: one SIMD-group (32 lanes) per matrix row.
// Lanes read consecutive elements (coalesced), accumulate in FP32 and reduce
// with simd_sum. out[out_off + r] = dot(matrix[lo + r], query).
#include <metal_stdlib>
using namespace metal;

struct DotParams {
    uint lo;      // first row
    uint rows;    // number of rows to score
    uint dim;     // floats per row
    uint vec4;    // 1 if dim % 4 == 0 (rows are 16-byte aligned)
    uint out_off; // output index of the first row
};

kernel void mem_dot(device const float *matrix [[buffer(0)]],
                    device const float *query [[buffer(1)]],
                    device float *scores [[buffer(2)]],
                    constant DotParams &p [[buffer(3)]],
                    uint sg_global [[simdgroup_index_in_threadgroup]],
                    uint sgs_per_tg [[simdgroups_per_threadgroup]],
                    uint tg [[threadgroup_position_in_grid]],
                    uint lane [[thread_index_in_simdgroup]]) {
    uint r = tg * sgs_per_tg + sg_global;
    if (r >= p.rows) {
        return;
    }
    ulong row = (ulong)(p.lo + r);
    float acc = 0.0f;
    if (p.vec4 != 0) {
        device const float4 *m4 = (device const float4 *)(matrix + row * p.dim);
        device const float4 *q4 = (device const float4 *)query;
        uint n4 = p.dim / 4;
        for (uint j = lane; j < n4; j += 32) {
            acc = fma(m4[j].x, q4[j].x, acc);
            acc = fma(m4[j].y, q4[j].y, acc);
            acc = fma(m4[j].z, q4[j].z, acc);
            acc = fma(m4[j].w, q4[j].w, acc);
        }
    } else {
        device const float *m = matrix + row * p.dim;
        for (uint j = lane; j < p.dim; j += 32) {
            acc = fma(m[j], query[j], acc);
        }
    }
    acc = simd_sum(acc);
    if (lane == 0) {
        scores[p.out_off + r] = acc;
    }
}

// Batched form: one SIMD-group per row computes the dot product with up to
// 16 queries (row-major nq x dim), reading the row once. Each lane
// accumulates in the same order as mem_dot, so per-query results match.
// out[q * stride + out_off + r] = dot(matrix[lo + r], queries[q]).
struct DotBatchParams {
    uint lo;
    uint rows;
    uint dim;
    uint vec4;
    uint out_off;
    uint nq;
    uint stride;
};

kernel void mem_dot_batch(device const float *matrix [[buffer(0)]],
                          device const float *queries [[buffer(1)]],
                          device float *out [[buffer(2)]],
                          constant DotBatchParams &p [[buffer(3)]],
                          uint sg_global [[simdgroup_index_in_threadgroup]],
                          uint sgs_per_tg [[simdgroups_per_threadgroup]],
                          uint tg [[threadgroup_position_in_grid]],
                          uint lane [[thread_index_in_simdgroup]]) {
    uint r = tg * sgs_per_tg + sg_global;
    if (r >= p.rows) {
        return;
    }
    ulong row = (ulong)(p.lo + r);
    float acc[16];
    for (uint q = 0; q < 16; q++) {
        acc[q] = 0.0f;
    }
    if (p.vec4 != 0) {
        device const float4 *m4 = (device const float4 *)(matrix + row * p.dim);
        uint n4 = p.dim / 4;
        for (uint j = lane; j < n4; j += 32) {
            float4 m = m4[j];
            for (uint q = 0; q < p.nq; q++) {
                float4 v = ((device const float4 *)(queries + (ulong)q * p.dim))[j];
                acc[q] = fma(m.x, v.x, acc[q]);
                acc[q] = fma(m.y, v.y, acc[q]);
                acc[q] = fma(m.z, v.z, acc[q]);
                acc[q] = fma(m.w, v.w, acc[q]);
            }
        }
    } else {
        device const float *m1 = matrix + row * p.dim;
        for (uint j = lane; j < p.dim; j += 32) {
            float m = m1[j];
            for (uint q = 0; q < p.nq; q++) {
                acc[q] = fma(m, queries[(ulong)q * p.dim + j], acc[q]);
            }
        }
    }
    for (uint q = 0; q < p.nq; q++) {
        float s = simd_sum(acc[q]);
        if (lane == 0) {
            out[(ulong)q * p.stride + p.out_off + r] = s;
        }
    }
}
