/* Backend parity: every optimized backend must match the scalar reference
 * on identical data, filters, precision and top-k.
 *   - per-chunk score error <= 1e-4 (normalized vectors)
 *   - exact top-k parity where scores are separated by > 2*tol
 *   - tie-aware comparison otherwise; zero cross-namespace hits
 * Set MEM_TEST_BACKENDS=cpu,metal to choose candidates (default: cpu). */
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "memory.h"

#define TOL 1e-4

static int g_failures, g_checks;
static uint64_t g_tie_mismatches, g_hits_compared;
static double g_max_err;

#define CHECK(cond)                                                                        \
    do {                                                                                   \
        g_checks++;                                                                        \
        if (!(cond)) {                                                                     \
            fprintf(stderr, "  FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond);              \
            g_failures++;                                                                  \
        }                                                                                  \
    } while (0)

static uint64_t rng_next(uint64_t *s) {
    uint64_t z = (*s += 0x9E3779B97F4A7C15ull);
    z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9ull;
    z = (z ^ (z >> 27)) * 0x94D049BB133111EBull;
    return z ^ (z >> 31);
}
static float rng_float(uint64_t *s) {
    return (float)((double)(rng_next(s) >> 11) / 9007199254740992.0 * 2.0 - 1.0);
}

static char g_dir[256];

static const char *const k_ns[] = {"alpha", "beta", "gamma"};
static const char *const k_conv[] = {"c0", "c1", "c2", "c3"};

static mem_status open_db(const char *path, uint32_t dim, mem_backend_kind kind, mem_db **db,
                          mem_error *err) {
    mem_profile p = {.id = "parity", .dim = dim, .provider = "synthetic", .model = "splitmix",
                     .revision = "1", .tokenizer = "none", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = kind, .profile = &p};
    return mem_open(&o, db, err);
}

static float *g_tie_query; /* event 0, chunk 0 (duplicated by event 3) */

/* Builds a DB with `events` events x 4 chunks. Events with ev%10==3 copy the
 * vectors of ev-3 (same namespace: exact ties); ev%7==6 add a 1e-6
 * perturbation to ev-3 (near ties). */
static int populate(const char *path, uint32_t dim, uint32_t events, uint64_t seed) {
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (open_db(path, dim, MEM_BACKEND_CPU_REF, &db, &err) != MEM_OK) {
        fprintf(stderr, "open: %s\n", err.message);
        return -1;
    }
    enum { CH = 4, BATCH = 64 };
    static const char text[] = "parity text: four chunks of sixteen bytes each!!";
    float *vecs = malloc(sizeof(float) * dim * CH * BATCH);
    float *hist = calloc((size_t)3 * dim * CH, sizeof(float)); /* last 3 events */
    mem_event_input *batch = calloc(BATCH, sizeof *batch);
    mem_chunk_input *chunks = calloc(BATCH * CH, sizeof *chunks);
    char (*ids)[32] = calloc(BATCH, 32);
    mem_append_result *rs = calloc(BATCH, sizeof *rs);
    uint64_t s = seed;
    int rc = 0;
    for (uint32_t base = 0; base < events && rc == 0; base += BATCH) {
        uint32_t n = events - base < BATCH ? events - base : BATCH;
        for (uint32_t i = 0; i < n; i++) {
            uint32_t ev = base + i;
            float *v = vecs + (size_t)i * dim * CH;
            for (uint32_t j = 0; j < dim * CH; j++) {
                const float *old = hist + (size_t)(ev % 3) * dim * CH; /* event ev-3 */
                if (ev >= 3 && ev % 10 == 3) {
                    v[j] = old[j];
                } else if (ev >= 3 && ev % 7 == 6) {
                    v[j] = old[j] + 1e-6f * rng_float(&s);
                } else {
                    v[j] = rng_float(&s);
                }
            }
            memcpy(hist + (size_t)(ev % 3) * dim * CH, v, sizeof(float) * dim * CH);
            if (ev == 0) {
                free(g_tie_query);
                g_tie_query = malloc(sizeof(float) * dim);
                memcpy(g_tie_query, v, sizeof(float) * dim);
            }
            for (uint32_t c = 0; c < CH; c++) {
                chunks[i * CH + c] = (mem_chunk_input){.byte_start = c * 12,
                                                       .byte_end = (c + 1) * 12,
                                                       .token_count = 3,
                                                       .vector = v + (size_t)c * dim};
            }
            snprintf(ids[i], 32, "e%u", ev);
            batch[i] = (mem_event_input){
                .namespace_ = k_ns[ev % 3],
                .event_id = ids[i],
                .conversation_id = k_conv[(ev / 3) % 4],
                .ordinal = ev,
                .role = "user",
                .text = (const uint8_t *)text,
                .text_len = sizeof text - 1,
                .created_at_ms = 1700000000000,
                .tokenizer = "none",
                .profile_id = "parity",
                .chunks = &chunks[i * CH],
                .chunk_count = CH,
            };
        }
        if (mem_append(db, batch, n, rs, &err) != MEM_OK) {
            fprintf(stderr, "append: %s\n", err.message);
            rc = -1;
        }
    }
    free(vecs);
    free(hist);
    free(batch);
    free(chunks);
    free(ids);
    free(rs);
    mem_close(db);
    return rc;
}

static mem_results *run(mem_db *db, const char *ns, const char *conv, const float *q,
                        uint32_t dim, uint32_t k) {
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = ns,
                              .conversation_id = conv, .query = q, .dim = dim, .top_k = k};
    mem_results *r = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &req, &r, &err) != MEM_OK) {
        fprintf(stderr, "  search: %s\n", err.message);
        return NULL;
    }
    return r;
}

/* ref holds top-100 from the reference; cand holds top-k from the candidate. */
static void compare(const mem_results *ref, const mem_results *cand, uint32_t k, const char *ns,
                    const char *conv) {
    uint32_t want = ref->count < k ? ref->count : k;
    CHECK(cand->count == want);
    CHECK(cand->eligible == ref->eligible);
    for (uint32_t i = 0; i < cand->count && i < want; i++) {
        const mem_hit *c = &cand->hits[i], *r = &ref->hits[i];
        CHECK(strcmp(c->namespace_, ns) == 0);
        if (conv) CHECK(strcmp(c->conversation_id, conv) == 0);
        /* Score error against the reference score of the same chunk. */
        bool found = false;
        for (uint32_t j = 0; j < ref->count; j++) {
            if (ref->hits[j].chunk_id == c->chunk_id) {
                double e = fabs((double)ref->hits[j].score - (double)c->score);
                if (e > g_max_err) g_max_err = e;
                CHECK(e <= TOL);
                found = true;
                break;
            }
        }
        CHECK(found);
        CHECK(fabs((double)r->score - (double)c->score) <= TOL);
        g_hits_compared++;
        if (r->chunk_id != c->chunk_id) {
            /* Allowed only among scores within 2*tol of a neighbour. */
            bool tied = (i > 0 && fabs(r->score - ref->hits[i - 1].score) <= 2 * TOL) ||
                        (i + 1 < ref->count && fabs(r->score - ref->hits[i + 1].score) <= 2 * TOL);
            CHECK(tied);
            g_tie_mismatches++;
        }
    }
}

static void parity_case(uint32_t dim, uint32_t events, mem_backend_kind kind, const char *kname) {
    char path[512];
    snprintf(path, sizeof path, "%s/parity-%s-%u.db", g_dir, kname, dim);
    if (populate(path, dim, events, dim * 31u + 7u) != 0) {
        g_failures++;
        return;
    }
    mem_db *ref = NULL, *cand = NULL;
    mem_error err = {{0}};
    if (open_db(path, dim, MEM_BACKEND_CPU_REF, &ref, &err) != MEM_OK ||
        open_db(path, dim, kind, &cand, &err) != MEM_OK) {
        fprintf(stderr, "  open %s: %s\n", kname, err.message);
        g_failures++;
        mem_close(ref);
        return;
    }
    mem_stats_out st = {.struct_size = sizeof st};
    mem_stats(cand, &st, &err);
    printf("  dim=%-4u vectors=%-6llu backend=%s\n", dim, (unsigned long long)st.vectors,
           st.backend);
    uint64_t s = 1000 + dim, ref_ns = 0, cand_ns = 0, ref_rows = 0, cand_rows = 0;
    float *q = malloc(sizeof(float) * dim);
    static const uint32_t ks[] = {1, 10, 100};
    for (int trial = 0; trial < 60; trial++) {
        for (uint32_t j = 0; j < dim; j++) q[j] = rng_float(&s);
        const char *ns = k_ns[trial % 3];
        const char *conv = trial % 4 == 0 ? k_conv[trial % 4] : NULL;
        uint32_t k = ks[trial % 3];
        mem_results *r = run(ref, ns, conv, q, dim, 100);
        mem_results *c = run(cand, ns, conv, q, dim, k);
        CHECK(r != NULL && c != NULL);
        if (r && c) {
            /* auto may route small scans to the optimized CPU backend. */
            CHECK(strcmp(c->backend, st.backend) == 0 ||
                  (kind == MEM_BACKEND_AUTO && strncmp(c->backend, "cpu-", 4) == 0 &&
                   strcmp(c->backend, "cpu-ref") != 0));
            compare(r, c, k, ns, conv);
            ref_ns += r->timings.score_ns;
            cand_ns += c->timings.score_ns;
            ref_rows += r->eligible;
            cand_rows += c->eligible;
        }
        mem_free_results(r);
        mem_free_results(c);
    }
    printf("    score ns/vector (informational): ref %.2f  %s %.2f\n",
           ref_rows ? (double)ref_ns / (double)ref_rows : 0.0, st.backend,
           cand_rows ? (double)cand_ns / (double)cand_rows : 0.0);
    /* Exact ties: event 0 and event 3 hold identical vectors in "alpha";
     * both backends must rank them identically by chunk id. */
    mem_results *r = run(ref, "alpha", NULL, g_tie_query, dim, 100);
    mem_results *c = run(cand, "alpha", NULL, g_tie_query, dim, 100);
    CHECK(r && c && r->count >= 2 && c->count >= 2);
    if (r && c && r->count >= 2 && c->count >= 2) {
        /* Chunk ids are assigned in append order: event 0 -> 1..4, event 3 -> 13..16. */
        int pr[2] = {-1, -1}, pc[2] = {-1, -1};
        for (uint32_t i = 0; i < r->count; i++) {
            if (r->hits[i].chunk_id == 1) pr[0] = (int)i;
            if (r->hits[i].chunk_id == 13) pr[1] = (int)i;
        }
        for (uint32_t i = 0; i < c->count; i++) {
            if (c->hits[i].chunk_id == 1) pc[0] = (int)i;
            if (c->hits[i].chunk_id == 13) pc[1] = (int)i;
        }
        CHECK(pr[0] >= 0 && pr[1] == pr[0] + 1 && pr[0] <= 1);
        CHECK(pr[0] >= 0 && r->hits[pr[0]].score == r->hits[pr[1]].score);
        CHECK(pc[0] >= 0 && pc[1] == pc[0] + 1); /* same tie-break order */
        CHECK(pc[0] >= 0 && c->hits[pc[0]].score == c->hits[pc[1]].score);
        compare(r, c, 100, "alpha", NULL);
    }
    mem_free_results(r);
    mem_free_results(c);
    free(q);
    mem_close(ref);
    mem_close(cand);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-parity-XXXXXX",
             getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    const char *list = getenv("MEM_TEST_BACKENDS");
    if (list == NULL || list[0] == '\0') list = "cpu";
    char buf[128];
    snprintf(buf, sizeof buf, "%s", list);
    static const uint32_t dims[] = {1, 3, 13, 384, 768};
    static const uint32_t evs[] = {200, 300, 600, 1500, 1500};
    for (char *tok = strtok(buf, ","); tok; tok = strtok(NULL, ",")) {
        mem_backend_kind kind;
        if (strcmp(tok, "cpu") == 0) kind = MEM_BACKEND_CPU;
        else if (strcmp(tok, "metal") == 0) kind = MEM_BACKEND_METAL;
        else if (strcmp(tok, "auto") == 0) kind = MEM_BACKEND_AUTO;
        else {
            fprintf(stderr, "unknown backend %s\n", tok);
            return 2;
        }
        printf("parity: cpu-ref vs %s\n", tok);
        for (size_t i = 0; i < sizeof dims / sizeof dims[0]; i++) {
            parity_case(dims[i], evs[i], kind, tok);
        }
    }
    printf("parity: %d checks, %d failures, %llu hits compared, %llu tie-reorders, max "
           "|score err| %.3g\n",
           g_checks, g_failures, (unsigned long long)g_hits_compared,
           (unsigned long long)g_tie_mismatches, g_max_err);
    if (g_failures == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return g_failures == 0 ? 0 : 1;
}
