/* Metal smoke/verification test. Fails (exit 1) if Metal is unavailable:
 * it never silently passes on CPU. Verifies real GPU dispatch through native
 * counters, device identity, timings, auto routing, republish after writes
 * and restart. */
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "memory.h"

static int g_failures, g_checks;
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

enum { DIM = 384, EVENTS = 5000, CH = 4 };

static const mem_profile k_profile = {.id = "metal-test", .dim = DIM, .provider = "synthetic",
                                      .model = "splitmix", .revision = "1",
                                      .tokenizer = "none", .normalization = "l2-fp32"};

static mem_db *open_kind(const char *path, mem_backend_kind kind, uint64_t min_rows,
                         mem_error *err, mem_status *st) {
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = kind,
                          .profile = &k_profile, .auto_gpu_min_rows = min_rows};
    mem_db *db = NULL;
    *st = mem_open(&o, &db, err);
    return db;
}

static mem_results *search(mem_db *db, const char *ns, const char *conv, const float *q) {
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = ns,
                              .conversation_id = conv, .query = q, .dim = DIM, .top_k = 10};
    mem_results *r = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &req, &r, &err) != MEM_OK) {
        fprintf(stderr, "  search: %s\n", err.message);
    }
    return r;
}

static mem_stats_out stats(mem_db *db) {
    mem_stats_out s = {.struct_size = sizeof s};
    mem_error err = {{0}};
    mem_stats(db, &s, &err);
    return s;
}

int main(void) {
    char dir[256], path[512];
    snprintf(dir, sizeof dir, "%s/memdb-metal-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    snprintf(path, sizeof path, "%s/metal.db", dir);
    mem_error err = {{0}};
    mem_status st;

    /* 1. Hardware check: explicit metal must open for real. */
    mem_db *db = open_kind(path, MEM_BACKEND_METAL, 0, &err, &st);
    if (st != MEM_OK) {
        fprintf(stderr, "test-metal: Metal backend unavailable: %s (%s)\n", err.message,
                mem_status_name(st));
        return 1;
    }
    mem_stats_out s = stats(db);
    printf("metal device: %s (%s)\n", s.backend_device, s.backend_reason);
    CHECK(strcmp(s.backend, "metal") == 0);
    CHECK(s.backend_device[0] != '\0' && strcmp(s.backend_device, "cpu") != 0);

    /* 2. Populate 20k vectors in two namespaces. */
    float *vecs = malloc(sizeof(float) * DIM * CH * EVENTS);
    mem_chunk_input *chunks = calloc(EVENTS * CH, sizeof *chunks);
    mem_event_input *evs = calloc(EVENTS, sizeof *evs);
    mem_append_result *rs = calloc(EVENTS, sizeof *rs);
    char (*ids)[24] = calloc(EVENTS, 24);
    static const char *const convs[] = {"a", "b", "c", "small"};
    static const char text[] = "0123456789abcdef0123456789abcdef";
    uint64_t seed = 42;
    for (int i = 0; i < EVENTS * CH * DIM; i++) vecs[i] = rng_float(&seed);
    for (int e = 0; e < EVENTS; e++) {
        for (int c = 0; c < CH; c++) {
            chunks[e * CH + c] = (mem_chunk_input){.byte_start = (uint32_t)c * 8,
                                                   .byte_end = (uint32_t)c * 8 + 8,
                                                   .token_count = 2,
                                                   .vector = vecs + ((size_t)e * CH + c) * DIM};
        }
        snprintf(ids[e], 24, "e%d", e);
        /* "small" conversation: 50 events x 4 = 200 vectors in ns0. */
        const char *conv = (e % 2 == 0 && e < 100) ? convs[3] : convs[e % 3];
        evs[e] = (mem_event_input){.namespace_ = e % 2 ? "ns1" : "ns0", .event_id = ids[e],
                                   .conversation_id = conv, .ordinal = e, .role = "user",
                                   .text = (const uint8_t *)text, .text_len = sizeof text - 1,
                                   .created_at_ms = 1, .tokenizer = "none",
                                   .profile_id = "metal-test", .chunks = &chunks[e * CH],
                                   .chunk_count = CH};
    }
    st = mem_append(db, evs, EVENTS, rs, &err);
    CHECK(st == MEM_OK);
    s = stats(db);
    CHECK(s.vectors == (uint64_t)EVENTS * CH);

    /* 3. Real GPU dispatch: counters, timings, backend label, exact hit. */
    uint64_t before = s.gpu_dispatches;
    for (int t = 0; t < 20; t++) {
        int e = 2 * t + 101; /* odd -> ns1 */
        mem_results *r = search(db, "ns1", NULL, vecs + ((size_t)e * CH + 1) * DIM);
        CHECK(r != NULL && r->count == 10);
        if (r) {
            CHECK(strcmp(r->backend, "metal") == 0);
            CHECK(r->hits[0].chunk_id == rs[e].first_chunk_id + 1);
            CHECK(fabsf(r->hits[0].score - 1.0f) <= 1e-4f);
            CHECK(r->eligible == (uint64_t)EVENTS / 2 * CH);
            CHECK(r->timings.gpu_ns > 0 && r->timings.sync_ns > 0);
            for (uint32_t h = 0; h < r->count; h++) CHECK(strcmp(r->hits[h].namespace_, "ns1") == 0);
        }
        mem_free_results(r);
    }
    s = stats(db);
    CHECK(s.gpu_dispatches == before + 20);
    CHECK(s.cpu_dispatches == 0);
    printf("gpu dispatches verified: %llu\n", (unsigned long long)s.gpu_dispatches);

    /* 4. Writes republish the resident snapshot; delete invalidates it. */
    float nv[DIM];
    for (int j = 0; j < DIM; j++) nv[j] = (j % 7) ? 0.0f : 1.0f;
    mem_chunk_input nc = {.byte_start = 0, .byte_end = 4, .token_count = 1, .vector = nv};
    mem_event_input ne = evs[0];
    ne.event_id = "fresh";
    ne.chunks = &nc;
    ne.chunk_count = 1;
    mem_append_result nr;
    CHECK(mem_append(db, &ne, 1, &nr, &err) == MEM_OK);
    mem_results *r = search(db, "ns0", NULL, nv);
    CHECK(r && r->count > 0 && r->hits[0].chunk_id == nr.first_chunk_id);
    mem_free_results(r);
    CHECK(mem_delete(db, "ns0", "fresh", &err) == MEM_OK);
    r = search(db, "ns0", NULL, nv);
    CHECK(r && r->count > 0 && r->hits[0].chunk_id != nr.first_chunk_id);
    mem_free_results(r);
    mem_close(db);

    /* 5. Restart on metal: same results as cpu-ref. */
    mem_db *m = open_kind(path, MEM_BACKEND_METAL, 0, &err, &st);
    mem_db *ref = open_kind(path, MEM_BACKEND_CPU_REF, 0, &err, &st);
    CHECK(m != NULL && ref != NULL);
    if (m && ref) {
        uint64_t qs = 7;
        float q[DIM];
        for (int t = 0; t < 10; t++) {
            for (int j = 0; j < DIM; j++) q[j] = rng_float(&qs);
            mem_results *a = search(m, "ns0", t % 2 ? "b" : NULL, q);
            mem_results *b = search(ref, "ns0", t % 2 ? "b" : NULL, q);
            CHECK(a && b && a->count == b->count);
            for (uint32_t h = 0; a && b && h < a->count && h < b->count; h++) {
                CHECK(fabsf(a->hits[h].score - b->hits[h].score) <= 1e-4f);
                CHECK(a->hits[h].chunk_id == b->hits[h].chunk_id ||
                      fabsf(a->hits[h].score - b->hits[h].score) <= 2e-4f);
            }
            mem_free_results(a);
            mem_free_results(b);
        }
    }
    mem_close(m);
    mem_close(ref);

    /* 6. auto routing: large scans -> metal, small filtered scans -> cpu. */
    mem_db *a = open_kind(path, MEM_BACKEND_AUTO, 1000, &err, &st);
    CHECK(a != NULL);
    if (a) {
        s = stats(a);
        CHECK(strcmp(s.backend, "metal") == 0 && strstr(s.backend_reason, ">= 1000") != NULL);
        mem_results *big = search(a, "ns0", NULL, vecs);
        mem_results *small = search(a, "ns0", "small", vecs);
        CHECK(big && strcmp(big->backend, "metal") == 0 && big->eligible >= 1000);
        CHECK(small && strncmp(small->backend, "cpu-", 4) == 0 && small->eligible == 200);
        CHECK(small && small->count > 0 && small->hits[0].chunk_id == rs[0].first_chunk_id);
        mem_free_results(big);
        mem_free_results(small);
        s = stats(a);
        CHECK(s.gpu_dispatches == 1 && s.cpu_dispatches == 1);
        mem_close(a);
    }

    free(vecs);
    free(chunks);
    free(evs);
    free(rs);
    free(ids);
    printf("test-metal: %d checks, %d failures\n", g_checks, g_failures);
    if (g_failures == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", dir);
    }
    return g_failures == 0 ? 0 : 1;
}
