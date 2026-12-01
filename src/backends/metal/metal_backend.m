/* Metal backend (Objective-C ARC). Synchronous: score() waits for command
 * buffer completion, so the core-owned matrix/score memory and the query
 * copy outlive all GPU work. Shared-storage buffers wrap the core's
 * page-aligned allocations without copying; the matrix is resident for the
 * lifetime of the snapshot and never copied per query. The shader is compiled
 * at runtime from the checked-in source (no full Xcode required). */
#import <Foundation/Foundation.h>
#import <Metal/Metal.h>

#include <mach/mach_time.h>
#include <stdio.h>
#include <string.h>

#include "../backend.h"
#include "dot_metal_src.h" /* generated from dot.metal: mem_dot_metal[], mem_dot_metal_len */

typedef struct {
    uint32_t lo, rows, dim, vec4, out_off;
} DotParams;

typedef struct {
    uint32_t lo, rows, dim, vec4, out_off, nq, stride;
} DotBatchParams;

static const NSUInteger kSimdgroupsPerThreadgroup = 8;
static const NSUInteger kThreadsPerSimdgroup = 32;

@interface MemMetalState : NSObject
@property(nonatomic, strong) id<MTLDevice> device;
@property(nonatomic, strong) id<MTLCommandQueue> queue;
@property(nonatomic, strong) id<MTLComputePipelineState> pipeline;
@property(nonatomic, strong) id<MTLComputePipelineState> batchPipeline;
@property(nonatomic, copy) NSString *deviceName;
@end
@implementation MemMetalState
@end

@interface MemMetalSnapshot : NSObject
@property(nonatomic, strong) id<MTLBuffer> matrix;
@property(nonatomic) uint64_t rows;
@property(nonatomic) uint32_t dim;
@end
@implementation MemMetalSnapshot
@end

static const char *cstr(NSString *str, const char *fallback) {
    const char *c = str.UTF8String;
    return c != NULL ? c : fallback;
}

static uint64_t now_ns(void) { return clock_gettime_nsec_np(CLOCK_UPTIME_RAW); }

static mem_status metal_create(void **state, char *msg, size_t msg_len) {
    @autoreleasepool {
        id<MTLDevice> dev = MTLCreateSystemDefaultDevice();
        if (dev == nil) {
            snprintf(msg, msg_len, "no Metal device available");
            return MEM_ERR_UNAVAILABLE;
        }
        NSString *src = [[NSString alloc] initWithBytes:mem_dot_metal
                                                 length:mem_dot_metal_len
                                               encoding:NSUTF8StringEncoding];
        MTLCompileOptions *opts = [MTLCompileOptions new];
        opts.mathMode = MTLMathModeSafe; /* no fast-math reassociation */
        NSError *error = nil;
        id<MTLLibrary> lib = [dev newLibraryWithSource:src options:opts error:&error];
        if (lib == nil) {
            snprintf(msg, msg_len, "shader compile failed: %s",
                     cstr(error.localizedDescription, "unknown"));
            return MEM_ERR_UNAVAILABLE;
        }
        id<MTLFunction> fn = [lib newFunctionWithName:@"mem_dot"];
        id<MTLComputePipelineState> pso =
            fn ? [dev newComputePipelineStateWithFunction:fn error:&error] : nil;
        if (pso == nil) {
            snprintf(msg, msg_len, "pipeline creation failed: %s",
                     cstr(error.localizedDescription, "missing function"));
            return MEM_ERR_UNAVAILABLE;
        }
        id<MTLFunction> bfn = [lib newFunctionWithName:@"mem_dot_batch"];
        id<MTLComputePipelineState> bpso =
            bfn ? [dev newComputePipelineStateWithFunction:bfn error:&error] : nil;
        if (bpso == nil || bpso.threadExecutionWidth != kThreadsPerSimdgroup ||
            bpso.maxTotalThreadsPerThreadgroup <
                kSimdgroupsPerThreadgroup * kThreadsPerSimdgroup) {
            snprintf(msg, msg_len, "batch pipeline creation failed: %s",
                     cstr(error.localizedDescription, "unsupported limits"));
            return MEM_ERR_UNAVAILABLE;
        }
        if (pso.threadExecutionWidth != kThreadsPerSimdgroup ||
            pso.maxTotalThreadsPerThreadgroup < kSimdgroupsPerThreadgroup * kThreadsPerSimdgroup) {
            snprintf(msg, msg_len, "unsupported GPU (simd width %lu, max threads %lu)",
                     (unsigned long)pso.threadExecutionWidth,
                     (unsigned long)pso.maxTotalThreadsPerThreadgroup);
            return MEM_ERR_UNAVAILABLE;
        }
        id<MTLCommandQueue> q = [dev newCommandQueue];
        if (q == nil) {
            snprintf(msg, msg_len, "command queue creation failed");
            return MEM_ERR_UNAVAILABLE;
        }
        MemMetalState *s = [MemMetalState new];
        s.device = dev;
        s.queue = q;
        s.pipeline = pso;
        s.batchPipeline = bpso;
        s.deviceName = dev.name;
        *state = (__bridge_retained void *)s;
        return MEM_OK;
    }
}

static void metal_destroy(void *state) {
    if (state != NULL) {
        MemMetalState *s = (__bridge_transfer MemMetalState *)state;
        (void)s;
    }
}

static void metal_capabilities(void *state, mem_backend_caps *out) {
    MemMetalState *s = (__bridge MemMetalState *)state;
    *out = (mem_backend_caps){.name = "metal", .gpu = true, .max_dim = MEM_MAX_DIM};
    snprintf(out->device, sizeof out->device, "%s", cstr(s.deviceName, "unknown"));
}

static mem_status metal_load(void *state, const mem_snapshot_view *view, void **snap, char *msg,
                             size_t msg_len) {
    @autoreleasepool {
        MemMetalState *s = (__bridge MemMetalState *)state;
        if (view->rows > UINT32_MAX) {
            snprintf(msg, msg_len, "snapshot has too many rows for the Metal kernel");
            return MEM_ERR_RESOURCE;
        }
        if (view->matrix_alloc_bytes > s.device.maxBufferLength) {
            snprintf(msg, msg_len, "snapshot (%zu bytes) exceeds Metal maxBufferLength (%lu)",
                     view->matrix_alloc_bytes, (unsigned long)s.device.maxBufferLength);
            return MEM_ERR_RESOURCE;
        }
        /* No-copy wrap: memory stays owned (and freed) by the core. */
        id<MTLBuffer> m = [s.device newBufferWithBytesNoCopy:(void *)view->matrix
                                                      length:view->matrix_alloc_bytes
                                                     options:MTLResourceStorageModeShared |
                                                             MTLResourceCPUCacheModeDefaultCache
                                                 deallocator:nil];
        if (m == nil) {
            snprintf(msg, msg_len, "wrapping snapshot buffers failed");
            return MEM_ERR_RESOURCE;
        }
        MemMetalSnapshot *ms = [MemMetalSnapshot new];
        ms.matrix = m;
        ms.rows = view->rows;
        ms.dim = view->dim;
        *snap = (__bridge_retained void *)ms;
        return MEM_OK;
    }
}

static mem_status metal_score(void *state, void *snap, const float *query,
                              const mem_row_range *ranges, uint32_t nranges, float *out,
                              size_t out_alloc, mem_backend_timing *timing, char *msg,
                              size_t msg_len) {
    @autoreleasepool {
        MemMetalState *s = (__bridge MemMetalState *)state;
        MemMetalSnapshot *ms = (__bridge MemMetalSnapshot *)snap;
        if (ms.dim > MEM_MAX_DIM) {
            return MEM_ERR_INTERNAL;
        }
        uint64_t total = 0;
        for (uint32_t r = 0; r < nranges; r++) {
            if (ranges[r].lo > ranges[r].hi || ranges[r].hi > ms.rows) {
                return MEM_ERR_INTERNAL;
            }
            total += ranges[r].hi - ranges[r].lo;
        }
        if (total == 0) {
            *timing = (mem_backend_timing){0};
            return MEM_OK;
        }
        if (total > out_alloc / sizeof(float) || total > UINT32_MAX) {
            return MEM_ERR_INTERNAL;
        }
        uint64_t t0 = now_ns();
        /* Per-call buffers: the caller's page-aligned output wrapped without
         * copying, and a private copy of the query. Nothing mutable is shared
         * between concurrent calls; the queue and pipeline are thread-safe. */
        id<MTLBuffer> outBuf = [s.device newBufferWithBytesNoCopy:out
                                                           length:out_alloc
                                                          options:MTLResourceStorageModeShared
                                                      deallocator:nil];
        id<MTLBuffer> qBuf = [s.device newBufferWithBytes:query
                                                   length:(NSUInteger)ms.dim * sizeof(float)
                                                  options:MTLResourceStorageModeShared];
        id<MTLCommandBuffer> cb = [s.queue commandBufferWithUnretainedReferences];
        id<MTLComputeCommandEncoder> enc = [cb computeCommandEncoder];
        if (outBuf == nil || qBuf == nil || cb == nil || enc == nil) {
            snprintf(msg, msg_len, "command buffer creation failed");
            return MEM_ERR_UNAVAILABLE;
        }
        [enc setComputePipelineState:s.pipeline];
        [enc setBuffer:ms.matrix offset:0 atIndex:0];
        [enc setBuffer:qBuf offset:0 atIndex:1];
        [enc setBuffer:outBuf offset:0 atIndex:2];
        /* One dispatch per range, one command buffer, one wait. */
        uint32_t off = 0;
        for (uint32_t r = 0; r < nranges; r++) {
            if (ranges[r].hi == ranges[r].lo) {
                continue;
            }
            DotParams p = {.lo = (uint32_t)ranges[r].lo,
                           .rows = (uint32_t)(ranges[r].hi - ranges[r].lo),
                           .dim = ms.dim,
                           .vec4 = (ms.dim % 4 == 0) ? 1u : 0u,
                           .out_off = off};
            off += p.rows;
            [enc setBytes:&p length:sizeof p atIndex:3];
            NSUInteger groups =
                (p.rows + kSimdgroupsPerThreadgroup - 1) / kSimdgroupsPerThreadgroup;
            [enc dispatchThreadgroups:MTLSizeMake(groups, 1, 1)
                threadsPerThreadgroup:MTLSizeMake(kSimdgroupsPerThreadgroup * kThreadsPerSimdgroup,
                                                  1, 1)];
        }
        [enc endEncoding];
        [cb commit];
        uint64_t t1 = now_ns();
        [cb waitUntilCompleted];
        uint64_t t2 = now_ns();
        if (cb.status != MTLCommandBufferStatusCompleted) {
            snprintf(msg, msg_len, "command buffer failed: %s",
                     cstr(cb.error.localizedDescription, "unknown"));
            return MEM_ERR_UNAVAILABLE;
        }
        double gpu = cb.GPUEndTime - cb.GPUStartTime;
        *timing = (mem_backend_timing){.dispatch_ns = t1 - t0,
                                       .sync_ns = t2 - t1,
                                       .gpu_ns = gpu > 0 ? (uint64_t)(gpu * 1e9) : 0,
                                       .gpu_completed = 1};
        return MEM_OK;
    }
}

static mem_status metal_score_batch(void *state, void *snap, const float *queries, uint32_t nq,
                                    const mem_row_range *ranges, uint32_t nranges, float *out,
                                    size_t out_alloc, uint64_t stride, mem_backend_timing *timing,
                                    char *msg, size_t msg_len) {
    @autoreleasepool {
        MemMetalState *s = (__bridge MemMetalState *)state;
        MemMetalSnapshot *ms = (__bridge MemMetalSnapshot *)snap;
        if (nq == 0 || nq > MEM_BATCH_MAX || ms.dim > MEM_MAX_DIM) {
            return MEM_ERR_INTERNAL;
        }
        uint64_t total = 0;
        for (uint32_t r = 0; r < nranges; r++) {
            if (ranges[r].lo > ranges[r].hi || ranges[r].hi > ms.rows) {
                return MEM_ERR_INTERNAL;
            }
            total += ranges[r].hi - ranges[r].lo;
        }
        if (total == 0) {
            *timing = (mem_backend_timing){0};
            return MEM_OK;
        }
        if (total > stride || stride > UINT32_MAX ||
            (nq - 1) * stride + total > (uint64_t)(out_alloc / sizeof(float))) {
            return MEM_ERR_INTERNAL;
        }
        uint64_t t0 = now_ns();
        id<MTLBuffer> outBuf = [s.device newBufferWithBytesNoCopy:out
                                                           length:out_alloc
                                                          options:MTLResourceStorageModeShared
                                                      deallocator:nil];
        id<MTLBuffer> qBuf =
            [s.device newBufferWithBytes:queries
                                  length:(NSUInteger)nq * ms.dim * sizeof(float)
                                 options:MTLResourceStorageModeShared];
        id<MTLCommandBuffer> cb = [s.queue commandBufferWithUnretainedReferences];
        id<MTLComputeCommandEncoder> enc = [cb computeCommandEncoder];
        if (outBuf == nil || qBuf == nil || cb == nil || enc == nil) {
            snprintf(msg, msg_len, "command buffer creation failed");
            return MEM_ERR_UNAVAILABLE;
        }
        [enc setComputePipelineState:s.batchPipeline];
        [enc setBuffer:ms.matrix offset:0 atIndex:0];
        [enc setBuffer:qBuf offset:0 atIndex:1];
        [enc setBuffer:outBuf offset:0 atIndex:2];
        uint32_t off = 0;
        for (uint32_t r = 0; r < nranges; r++) {
            if (ranges[r].hi == ranges[r].lo) {
                continue;
            }
            DotBatchParams p = {.lo = (uint32_t)ranges[r].lo,
                                .rows = (uint32_t)(ranges[r].hi - ranges[r].lo),
                                .dim = ms.dim,
                                .vec4 = (ms.dim % 4 == 0) ? 1u : 0u,
                                .out_off = off,
                                .nq = nq,
                                .stride = (uint32_t)stride};
            off += p.rows;
            [enc setBytes:&p length:sizeof p atIndex:3];
            NSUInteger groups =
                (p.rows + kSimdgroupsPerThreadgroup - 1) / kSimdgroupsPerThreadgroup;
            [enc dispatchThreadgroups:MTLSizeMake(groups, 1, 1)
                threadsPerThreadgroup:MTLSizeMake(kSimdgroupsPerThreadgroup * kThreadsPerSimdgroup,
                                                  1, 1)];
        }
        [enc endEncoding];
        [cb commit];
        uint64_t t1 = now_ns();
        [cb waitUntilCompleted];
        uint64_t t2 = now_ns();
        if (cb.status != MTLCommandBufferStatusCompleted) {
            snprintf(msg, msg_len, "command buffer failed: %s",
                     cstr(cb.error.localizedDescription, "unknown"));
            return MEM_ERR_UNAVAILABLE;
        }
        double gpu = cb.GPUEndTime - cb.GPUStartTime;
        *timing = (mem_backend_timing){.dispatch_ns = t1 - t0,
                                       .sync_ns = t2 - t1,
                                       .gpu_ns = gpu > 0 ? (uint64_t)(gpu * 1e9) : 0,
                                       .gpu_completed = 1};
        return MEM_OK;
    }
}

static void metal_release(void *state, void *snap) {
    (void)state;
    if (snap != NULL) {
        MemMetalSnapshot *ms = (__bridge_transfer MemMetalSnapshot *)snap;
        (void)ms;
    }
}

const mem_backend_ops mem_backend_metal_ops = {
    .create = metal_create,
    .destroy = metal_destroy,
    .capabilities = metal_capabilities,
    .load_snapshot = metal_load,
    .score = metal_score,
    .score_batch = metal_score_batch,
    .release_snapshot = metal_release,
};
