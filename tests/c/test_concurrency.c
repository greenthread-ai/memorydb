/* Concurrency stress: readers, writers, deletes and compactions at once.
 *   - read-your-write: an acknowledged append is immediately the top hit
 *   - an acknowledged delete is never returned by a later search
 *   - no hit ever leaves the requested namespace
 *   - the final state equals a fresh rebuild from SQLite
 * Backends via MEM_TEST_BACKENDS (default "cpu"); run under TSan by make tsan. */
#include <math.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "memory.h"

static atomic_int g_failures, g_checks;
#define CHECK(cond)                                                                        \
    do {                                                                                   \
        atomic_fetch_add(&g_checks, 1);                                                    \
        if (!(cond)) {                                                                     \
            fprintf(stderr, "  FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond);              \
            atomic_fetch_add(&g_failures, 1);                                              \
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

enum { DIM = 16, WRITERS = 4, READERS = 4, OPS = 1400, PRELOAD = 3000 };
static const char *const k_ns[WRITERS] = {"w0", "w1", "w2", "w3"};
static char g_dir[256];

static mem_db *open_db_bm(const char *path, mem_backend_kind kind, uint32_t batch_max) {
    mem_profile p = {.id = "conc", .dim = DIM, .provider = "synthetic", .model = "m",
                     .revision = "1", .tokenizer = "t", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = kind, .profile = &p,
                          .auto_gpu_min_rows = 2000, .batch_max = batch_max};
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (mem_open(&o, &db, &err) != MEM_OK) {
        fprintf(stderr, "  open: %s\n", err.message);
    }
    return db;
}

static mem_db *open_db(const char *path, mem_backend_kind kind) {
    return open_db_bm(path, kind, 0);
}

static const char k_text[] = "concurrency stress event text";

static mem_status append_one(mem_db *db, const char *ns, const char *id, const float *v,
                             mem_append_result *r) {
    mem_chunk_input ch = {.byte_start = 0, .byte_end = 11, .token_count = 2, .vector = v};
    mem_event_input e = {.namespace_ = ns, .event_id = id, .conversation_id = "c", .ordinal = 1,
                         .role = "user", .text = (const uint8_t *)k_text,
                         .text_len = sizeof k_text - 1, .created_at_ms = 1, .tokenizer = "t",
                         .profile_id = "conc", .chunks = &ch, .chunk_count = 1};
    mem_error err = {{0}};
    mem_status st = mem_append(db, &e, 1, r, &err);
    if (st != MEM_OK) fprintf(stderr, "  append: %s\n", err.message);
    return st;
}

static mem_results *search(mem_db *db, const char *ns, const float *q, uint32_t k) {
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = ns, .query = q,
                              .dim = DIM, .top_k = k};
    mem_results *r = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &req, &r, &err) != MEM_OK) fprintf(stderr, "  search: %s\n", err.message);
    return r;
}

typedef struct worker {
    mem_db *db;
    int id;
    int ok, deletes;
} worker;

static void *writer(void *arg) {
    worker *w = arg;
    uint64_t seed = 1000 + (uint64_t)w->id;
    const char *ns = k_ns[w->id];
    for (int i = 0; i < OPS; i++) {
        float v[DIM];
        for (int j = 0; j < DIM; j++) v[j] = rng_float(&seed);
        char id[32];
        snprintf(id, sizeof id, "w%d-%d", w->id, i);
        mem_append_result r;
        if (append_one(w->db, ns, id, v, &r) != MEM_OK) {
            CHECK(0);
            continue;
        }
        /* Read-your-write: the acknowledged vector is the top hit. */
        mem_results *res = search(w->db, ns, v, 1);
        CHECK(res && res->count == 1 && res->hits[0].chunk_id == r.first_chunk_id);
        mem_free_results(res);
        if (i % 4 == 3) {
            mem_error err = {{0}};
            CHECK(mem_delete(w->db, ns, id, &err) == MEM_OK);
            w->deletes++;
            /* A deleted event is never returned after the delete is acknowledged. */
            res = search(w->db, ns, v, 5);
            CHECK(res != NULL);
            for (uint32_t h = 0; res && h < res->count; h++) {
                CHECK(res->hits[h].chunk_id != r.first_chunk_id);
            }
            mem_free_results(res);
        }
        w->ok++;
    }
    return NULL;
}

static atomic_int g_stop;

static void *reader(void *arg) {
    worker *w = arg;
    uint64_t seed = 77 + (uint64_t)w->id;
    while (!atomic_load(&g_stop)) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(&seed);
        const char *ns = k_ns[rng_next(&seed) % WRITERS];
        mem_results *res = search(w->db, ns, q, 10);
        CHECK(res != NULL);
        for (uint32_t h = 0; res && h < res->count; h++) {
            CHECK(strcmp(res->hits[h].namespace_, ns) == 0);
            if (h > 0) CHECK(res->hits[h - 1].score >= res->hits[h].score);
        }
        mem_free_results(res);
        w->ok++;
    }
    return NULL;
}

static void run(mem_backend_kind kind, const char *name) {
    char path[512];
    snprintf(path, sizeof path, "%s/conc-%s.db", g_dir, name);
    mem_db *db = open_db(path, kind);
    CHECK(db != NULL);
    if (db == NULL) return;
    /* Preload so searches have a base segment to scan. */
    uint64_t seed = 5;
    for (int i = 0; i < PRELOAD; i++) {
        float v[DIM];
        for (int j = 0; j < DIM; j++) v[j] = rng_float(&seed);
        char id[32];
        snprintf(id, sizeof id, "pre-%d", i);
        mem_append_result r;
        append_one(db, k_ns[i % WRITERS], id, v, &r);
    }
    atomic_store(&g_stop, 0);
    pthread_t wt[WRITERS], rt[READERS];
    worker ws[WRITERS], rs[READERS];
    for (int i = 0; i < READERS; i++) {
        rs[i] = (worker){.db = db, .id = i};
        pthread_create(&rt[i], NULL, reader, &rs[i]);
    }
    for (int i = 0; i < WRITERS; i++) {
        ws[i] = (worker){.db = db, .id = i};
        pthread_create(&wt[i], NULL, writer, &ws[i]);
    }
    int writes = 0, deletes = 0, reads = 0;
    for (int i = 0; i < WRITERS; i++) {
        pthread_join(wt[i], NULL);
        writes += ws[i].ok;
        deletes += ws[i].deletes;
    }
    atomic_store(&g_stop, 1);
    for (int i = 0; i < READERS; i++) {
        pthread_join(rt[i], NULL);
        reads += rs[i].ok;
    }
    mem_stats_out s = {.struct_size = sizeof s};
    mem_error err = {{0}};
    mem_stats(db, &s, &err);
    printf("  %-8s writes=%d deletes=%d reader searches=%d compactions=%llu rebuilds=%llu vectors=%llu\n",
           s.backend, writes, deletes, reads, (unsigned long long)s.compactions,
           (unsigned long long)s.snapshot_rebuilds, (unsigned long long)s.vectors);
    CHECK(writes == WRITERS * OPS);
    CHECK(s.compactions >= 1); /* compaction swapped generations under load */
    CHECK(s.vectors == (uint64_t)(PRELOAD + WRITERS * OPS - deletes));

    /* Final state equals a fresh rebuild. */
    mem_db *fresh = open_db(path, MEM_BACKEND_CPU_REF);
    for (int t = 0; t < 20 && fresh; t++) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(&seed);
        mem_results *a = search(db, k_ns[t % WRITERS], q, 20);
        mem_results *b = search(fresh, k_ns[t % WRITERS], q, 20);
        CHECK(a && b && a->count == b->count && a->eligible == b->eligible);
        for (uint32_t h = 0; a && b && h < a->count && h < b->count; h++) {
            CHECK(fabsf(a->hits[h].score - b->hits[h].score) <= 1e-4f);
        }
        mem_free_results(a);
        mem_free_results(b);
    }
    mem_close(fresh);
    mem_close(db);
}

/* Batched parity: many threads query a static corpus at once so batches
 * form; every result must equal the scalar reference computed alone, and
 * the stats must show that queries really shared submissions. */
enum { BP_THREADS = 8, BP_QUERIES = 60, BP_ROWS = 20000 };

typedef struct bp_arg {
    mem_db *db;
    int id;
    mem_results *res[BP_QUERIES];
} bp_arg;

static void bp_query(int t, int i, float *q) {
    uint64_t seed = 900 + (uint64_t)(t * BP_QUERIES + i);
    for (int j = 0; j < DIM; j++) q[j] = rng_float(&seed);
}

static void *bp_worker(void *arg) {
    bp_arg *a = arg;
    for (int i = 0; i < BP_QUERIES; i++) {
        float q[DIM];
        bp_query(a->id, i, q);
        /* Alternate filters: same namespace (batchable) and a conversation
         * filter (incompatible ranges: must run unbatched, still correct). */
        mem_search_request req = {.struct_size = sizeof req, .namespace_ = k_ns[i % 2],
                                  .conversation_id = i % 5 == 4 ? "c" : NULL, .query = q,
                                  .dim = DIM, .top_k = 10};
        mem_error err = {{0}};
        if (mem_search(a->db, &req, &a->res[i], &err) != MEM_OK) {
            fprintf(stderr, "  search: %s\n", err.message);
            a->res[i] = NULL;
        }
    }
    return NULL;
}

static void batched_parity(mem_backend_kind kind, const char *name) {
    char path[512];
    snprintf(path, sizeof path, "%s/bp-%s.db", g_dir, name);
    mem_db *db = open_db(path, kind);
    CHECK(db != NULL);
    if (db == NULL) return;
    uint64_t seed = 31;
    for (int i = 0; i < BP_ROWS; i++) {
        float v[DIM];
        for (int j = 0; j < DIM; j++) v[j] = rng_float(&seed);
        char id[32];
        snprintf(id, sizeof id, "bp-%d", i);
        mem_append_result r;
        append_one(db, k_ns[i % 2], id, v, &r);
    }
    pthread_t th[BP_THREADS];
    static bp_arg args[BP_THREADS];
    for (int t = 0; t < BP_THREADS; t++) {
        args[t] = (bp_arg){.db = db, .id = t};
        pthread_create(&th[t], NULL, bp_worker, &args[t]);
    }
    for (int t = 0; t < BP_THREADS; t++) pthread_join(th[t], NULL);
    mem_stats_out st = {.struct_size = sizeof st};
    mem_error err = {{0}};
    mem_stats(db, &st, &err);
    mem_db *ref = open_db(path, MEM_BACKEND_CPU_REF);
    /* Same backend with batching disabled: batched scores must be bitwise
     * identical to scoring alone (deterministic regardless of batching). */
    mem_db *solo = open_db_bm(path, kind, 1);
    int mism = 0, not_identical = 0;
    for (int t = 0; t < BP_THREADS && ref; t++) {
        for (int i = 0; i < BP_QUERIES; i++) {
            float q[DIM];
            bp_query(t, i, q);
            mem_search_request req = {.struct_size = sizeof req, .namespace_ = k_ns[i % 2],
                                      .conversation_id = i % 5 == 4 ? "c" : NULL, .query = q,
                                      .dim = DIM, .top_k = 10};
            mem_results *want = NULL;
            CHECK(mem_search(ref, &req, &want, &err) == MEM_OK);
            mem_results *got = args[t].res[i];
            CHECK(got != NULL && want != NULL);
            if (got && want) {
                CHECK(got->count == want->count && got->eligible == want->eligible);
                for (uint32_t h = 0; h < got->count && h < want->count; h++) {
                    CHECK(fabsf(got->hits[h].score - want->hits[h].score) <= 1e-4f);
                    if (got->hits[h].chunk_id != want->hits[h].chunk_id &&
                        fabsf(got->hits[h].score - want->hits[h].score) > 1e-6f) {
                        mism++;
                    }
                }
            }
            mem_results *alone = NULL;
            CHECK(solo && mem_search(solo, &req, &alone, &err) == MEM_OK);
            if (got && alone) {
                CHECK(got->count == alone->count);
                for (uint32_t h = 0; h < got->count && h < alone->count; h++) {
                    if (got->hits[h].chunk_id != alone->hits[h].chunk_id ||
                        got->hits[h].score != alone->hits[h].score) {
                        not_identical++;
                    }
                }
            }
            mem_free_results(alone);
            mem_free_results(want);
            mem_free_results(got);
        }
    }
    CHECK(mism == 0);
    CHECK(not_identical == 0);
    printf("  %-8s batched parity: %d searches, %llu submissions, %llu batched queries, mismatches %d, "
           "not bitwise-identical to unbatched %d\n",
           st.backend, BP_THREADS * BP_QUERIES, (unsigned long long)st.submissions,
           (unsigned long long)st.batched_queries, mism, not_identical);
    CHECK(st.batched_queries > 0);                       /* batches really formed */
    CHECK(st.submissions < (uint64_t)(BP_THREADS * BP_QUERIES)); /* fewer submissions than searches */
    CHECK(st.backend_dispatches >= (uint64_t)(BP_THREADS * BP_QUERIES)); /* counters stay per query */
    mem_close(solo);
    mem_close(ref);
    mem_close(db);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-conc-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    const char *list = getenv("MEM_TEST_BACKENDS");
    char buf[128];
    snprintf(buf, sizeof buf, "%s", list && *list ? list : "cpu");
    for (char *tok = strtok(buf, ","); tok; tok = strtok(NULL, ",")) {
        mem_backend_kind kind;
        if (strcmp(tok, "cpu") == 0) kind = MEM_BACKEND_CPU;
        else if (strcmp(tok, "cpu-ref") == 0) kind = MEM_BACKEND_CPU_REF;
        else if (strcmp(tok, "metal") == 0) kind = MEM_BACKEND_METAL;
        else if (strcmp(tok, "auto") == 0) kind = MEM_BACKEND_AUTO;
        else continue;
        run(kind, tok);
        batched_parity(kind, tok);
    }
    printf("concurrency: %d checks, %d failures\n", atomic_load(&g_checks), atomic_load(&g_failures));
    if (atomic_load(&g_failures) == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return atomic_load(&g_failures) == 0 ? 0 : 1;
}
