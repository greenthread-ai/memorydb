#include "internal.h"

/* a is worse than b: lower score, or equal score and higher chunk id. */
static inline bool worse(const mem_topk_item *a, const mem_topk_item *b) {
    if (a->score != b->score) {
        return a->score < b->score;
    }
    return a->chunk_id > b->chunk_id;
}

static void sift_down(mem_topk_item *h, uint32_t n, uint32_t i) {
    for (;;) {
        uint32_t l = 2 * i + 1, r = l + 1, m = i;
        if (l < n && worse(&h[l], &h[m])) m = l;
        if (r < n && worse(&h[r], &h[m])) m = r;
        if (m == i) return;
        mem_topk_item t = h[i];
        h[i] = h[m];
        h[m] = t;
        i = m;
    }
}

static void sift_up(mem_topk_item *h, uint32_t i) {
    while (i > 0) {
        uint32_t p = (i - 1) / 2;
        if (!worse(&h[i], &h[p])) return;
        mem_topk_item t = h[i];
        h[i] = h[p];
        h[p] = t;
        i = p;
    }
}

/* Deterministic exact top-k via a size-k min-heap (root = worst kept).
 * Output sorted best first. */
uint32_t mem_topk(const mem_snapshot *s, const float *scores, const mem_row_range *ranges,
                  uint32_t nranges, const size_t *offs, uint32_t k, bool include_sup,
                  mem_topk_item *out, uint64_t *live) {
    uint32_t n = 0;
    uint64_t considered = 0;
    size_t off = 0;
    const bool tombs = mem_tomb_count(s) > 0;
    const bool sups = !include_sup && mem_sup_count(s) > 0;
    for (uint32_t r = 0; r < nranges && k > 0; r++) {
        if (offs != NULL) {
            off = offs[r];
        }
        for (uint64_t i = ranges[r].lo; i < ranges[r].hi; i++, off++) {
            if ((tombs && mem_tomb_get(s, i)) || (sups && mem_sup_get(s, i))) {
                continue;
            }
            considered++;
            mem_topk_item it = {.score = scores[off], .chunk_id = s->chunk_ids[i]};
            if (it.score != it.score) { /* NaN cannot win */
                continue;
            }
            if (n < k) {
                out[n] = it;
                sift_up(out, n);
                n++;
            } else if (worse(&out[0], &it)) {
                out[0] = it;
                sift_down(out, n, 0);
            }
        }
    }
    /* Heap-sort in place: repeatedly move worst to the end. */
    for (uint32_t end = n; end > 1; end--) {
        mem_topk_item t = out[0];
        out[0] = out[end - 1];
        out[end - 1] = t;
        sift_down(out, end - 1, 0);
    }
    *live = considered;
    return n;
}
