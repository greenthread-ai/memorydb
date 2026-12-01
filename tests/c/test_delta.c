/* Incremental publication tests: a long-lived handle that publishes by
 * delta append, tombstones and compaction must return exactly what a fresh
 * handle rebuilt from SQLite returns, on every backend. */
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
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

enum { DIM = 8, MAXCH = 4, NS = 4, CONV = 3 };
static const char *const k_ns[NS] = {"alpha", "beta", "gamma", "delta"};
static const char *const k_conv[CONV] = {"c0", "c1", "c2"};
static char g_dir[256];

static mem_db *open_db(const char *path, mem_backend_kind kind, uint64_t budget, uint32_t flags) {
    mem_profile p = {.id = "delta", .dim = DIM, .provider = "synthetic", .model = "m",
                     .revision = "1", .tokenizer = "t", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = kind,
                          .profile = &p, .max_native_bytes = budget, .debug_flags = flags};
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (mem_open(&o, &db, &err) != MEM_OK) {
        fprintf(stderr, "  open: %s\n", err.message);
        return NULL;
    }
    return db;
}

static mem_stats_out stats(mem_db *db) {
    mem_stats_out s = {.struct_size = sizeof s};
    mem_error err = {{0}};
    mem_stats(db, &s, &err);
    return s;
}

/* Live event registry so deletes pick existing events. */
typedef struct live_ev {
    char id[24];
    int ns;
} live_ev;

static int append_random(mem_db *db, uint64_t *seed, int *next_id, int nevents, live_ev *live,
                         int *nlive) {
    static mem_event_input evs[2048];
    static mem_chunk_input ch[2048][MAXCH];
    static float vecs[2048][MAXCH][DIM];
    static char ids[2048][24];
    static mem_append_result rs[2048];
    static const char text[] = "0123456789abcdefghijklmnopqrstuv";
    for (int i = 0; i < nevents; i++) {
        int ns = (int)(rng_next(seed) % NS), cv = (int)(rng_next(seed) % CONV);
        int nch = 1 + (int)(rng_next(seed) % MAXCH);
        for (int c = 0; c < nch; c++) {
            for (int j = 0; j < DIM; j++) vecs[i][c][j] = rng_float(seed);
            if (rng_next(seed) % 17 == 0 && (i > 0 || c > 0)) { /* exact duplicates -> ties */
                memcpy(vecs[i][c], c > 0 ? vecs[i][c - 1] : vecs[i - 1][0], sizeof vecs[i][c]);
            }
            ch[i][c] = (mem_chunk_input){.byte_start = (uint32_t)c * 8, .byte_end = (uint32_t)c * 8 + 8,
                                         .token_count = 2, .vector = vecs[i][c]};
        }
        snprintf(ids[i], sizeof ids[i], "e%d", (*next_id)++);
        evs[i] = (mem_event_input){.namespace_ = k_ns[ns], .event_id = ids[i], .conversation_id = k_conv[cv],
                                   .ordinal = *next_id, .role = "user", .text = (const uint8_t *)text,
                                   .text_len = sizeof text - 1, .created_at_ms = 1, .tokenizer = "t",
                                   .profile_id = "delta", .chunks = ch[i], .chunk_count = (uint32_t)nch};
        live[*nlive] = (live_ev){.ns = ns};
        snprintf(live[*nlive].id, sizeof live[*nlive].id, "%s", ids[i]);
        (*nlive)++;
    }
    mem_error err = {{0}};
    mem_status st = mem_append(db, evs, (uint32_t)nevents, rs, &err);
    if (st != MEM_OK) {
        fprintf(stderr, "  append: %s %s\n", mem_status_name(st), err.message);
    }
    return st == MEM_OK;
}

static int delete_random(mem_db *db, uint64_t *seed, live_ev *live, int *nlive) {
    if (*nlive == 0) return 1;
    int k = (int)(rng_next(seed) % (uint64_t)*nlive);
    mem_error err = {{0}};
    mem_status st = mem_delete(db, k_ns[live[k].ns], live[k].id, &err);
    if (st != MEM_OK) {
        fprintf(stderr, "  delete: %s %s\n", mem_status_name(st), err.message);
        return 0;
    }
    live[k] = live[--*nlive];
    return 1;
}

static mem_results *search(mem_db *db, const char *ns, const char *conv, const float *q, uint32_t k) {
    mem_search_request r = {.struct_size = sizeof r, .namespace_ = ns, .conversation_id = conv,
                            .query = q, .dim = DIM, .top_k = k};
    mem_results *out = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &r, &out, &err) != MEM_OK) {
        fprintf(stderr, "  search: %s\n", err.message);
    }
    return out;
}

static bool near_tie(const mem_results *r, uint32_t j) {
    return (j > 0 && fabsf(r->hits[j].score - r->hits[j - 1].score) <= 2e-4f) ||
           (j + 1 < r->count && fabsf(r->hits[j].score - r->hits[j + 1].score) <= 2e-4f);
}

/* Compares the incremental handle against a fresh rebuild of the same file. */
static void compare_with_rebuild(mem_db *inc, const char *path, mem_backend_kind kind, uint64_t *seed) {
    mem_db *fresh = open_db(path, kind, 0, 0);
    CHECK(fresh != NULL);
    if (fresh == NULL) return;
    mem_stats_out a = stats(inc), b = stats(fresh);
    CHECK(a.vectors == b.vectors && a.events == b.events);
    CHECK(b.delta_rows == 0 && b.tombstones == 0);
    for (int t = 0; t < 24; t++) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(seed);
        const char *ns = k_ns[t % NS];
        const char *conv = t % 3 == 0 ? k_conv[t % CONV] : NULL;
        uint32_t k = t % 2 ? 100 : 10;
        mem_results *x = search(inc, ns, conv, q, k), *y = search(fresh, ns, conv, q, k);
        CHECK(x != NULL && y != NULL);
        if (x && y) {
            CHECK(x->count == y->count);
            CHECK(x->eligible == y->eligible);
            for (uint32_t j = 0; j < x->count && j < y->count; j++) {
                CHECK(strcmp(x->hits[j].namespace_, ns) == 0);
                if (conv) CHECK(strcmp(x->hits[j].conversation_id, conv) == 0);
                CHECK(fabsf(x->hits[j].score - y->hits[j].score) <= 1e-4f);
                if (x->hits[j].chunk_id != y->hits[j].chunk_id) {
                    CHECK(near_tie(x, j) || near_tie(y, j));
                }
            }
        }
        mem_free_results(x);
        mem_free_results(y);
    }
    mem_close(fresh);
}

static void randomized(mem_backend_kind kind, const char *name) {
    char path[512];
    snprintf(path, sizeof path, "%s/rand-%s.db", g_dir, name);
    mem_db *db = open_db(path, kind, 0, 0);
    CHECK(db != NULL);
    if (db == NULL) return;
    static live_ev live[40000];
    int nlive = 0, next = 0;
    uint64_t seed = 99, qseed = 7;
    int ok = 1;
    for (int round = 0; round < 40 && ok; round++) {
        /* Mostly single-event appends (the agent pattern), a few big batches
         * and deletes; ~6.6K vectors appended in total forces compactions. */
        for (int i = 0; i < 40 && ok; i++) ok = append_random(db, &seed, &next, 1, live, &nlive);
        if (round % 7 == 3) ok = ok && append_random(db, &seed, &next, 300, live, &nlive);
        for (int i = 0; i < 12 && ok; i++) ok = delete_random(db, &seed, live, &nlive);
        if (round % 5 == 4) compare_with_rebuild(db, path, kind, &qseed);
    }
    CHECK(ok);
    /* Delete ~90% of what is left: crosses the tombstone threshold. */
    uint64_t compactions_before = stats(db).compactions;
    for (int target = nlive / 10; nlive > target && ok;) ok = delete_random(db, &seed, live, &nlive);
    compare_with_rebuild(db, path, kind, &qseed);
    mem_stats_out s = stats(db);
    CHECK(s.compactions > compactions_before); /* tombstone-triggered compaction */
    CHECK(s.vectors > 0);
    printf("  %-8s vectors=%llu delta=%llu tombstones=%llu compactions=%llu delta_publishes=%llu rebuilds=%llu\n",
           s.backend, (unsigned long long)s.vectors, (unsigned long long)s.delta_rows,
           (unsigned long long)s.tombstones, (unsigned long long)s.compactions,
           (unsigned long long)s.delta_publishes, (unsigned long long)s.snapshot_rebuilds);
    CHECK(s.compactions >= 2);         /* delta-capacity and tombstone triggers */
    CHECK(s.delta_publishes > 1000);   /* writes did not rebuild */
    CHECK(s.snapshot_rebuilds == 1);   /* only the initial open */
    CHECK(ok);
    mem_close(db);
}

/* Compaction that does not fit the budget falls back to a rebuild from
 * SQLite and stays correct. */
static void tight_budget(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/tight.db", g_dir);
    mem_db *db = open_db(path, MEM_BACKEND_CPU, 0, 0);
    static live_ev live[40000];
    int nlive = 0, next = 0;
    uint64_t seed = 5, qseed = 11;
    int ok = append_random(db, &seed, &next, 2000, live, &nlive);
    mem_close(db);
    /* Budget: one snapshot of the grown corpus fits, two do not. */
    db = open_db(path, MEM_BACKEND_CPU, 0, 0);
    uint64_t one = stats(db).native_bytes;
    mem_close(db);
    db = open_db(path, MEM_BACKEND_CPU, one + one / 2, 0);
    CHECK(db != NULL);
    if (db == NULL) return;
    /* ~3.7K vectors of single appends fill the 4096-row delta; the compaction
     * duplicate does not fit, so it must fall back to a SQLite rebuild. */
    for (int i = 0; i < 1600 && ok; i++) ok = append_random(db, &seed, &next, 1, live, &nlive);
    CHECK(ok);
    mem_stats_out s = stats(db);
    printf("  tight    native=%llu budget=%llu peak=%llu compactions=%llu rebuilds=%llu\n",
           (unsigned long long)s.native_bytes, (unsigned long long)s.native_bytes_budget,
           (unsigned long long)s.native_bytes_peak, (unsigned long long)s.compactions,
           (unsigned long long)s.snapshot_rebuilds);
    CHECK(s.snapshot_rebuilds >= 2); /* fell back to SQLite rebuild */
    CHECK(s.native_bytes_peak <= s.native_bytes_budget);
    compare_with_rebuild(db, path, MEM_BACKEND_CPU, &qseed);
    mem_close(db);
}

/* A crash in the middle of a compaction loses no committed data. */
static void crash_in_compaction(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/crash.db", g_dir);
    mem_db *db = open_db(path, MEM_BACKEND_CPU, 0, 0);
    static live_ev live[40000];
    int nlive = 0, next = 0;
    uint64_t seed = 21, qseed = 3;
    append_random(db, &seed, &next, 1000, live, &nlive);
    mem_close(db);
    fflush(NULL);
    pid_t pid = fork();
    if (pid == 0) {
        mem_db *c = open_db(path, MEM_BACKEND_CPU, 0, MEM_DEBUG_CRASH_IN_COMPACTION);
        static live_ev l2[40000];
        int n2 = 0, nx = 100000;
        uint64_t s2 = 77;
        /* Fill the delta until compaction triggers inside a committed append. */
        for (int i = 0; i < 5000; i++) append_random(c, &s2, &nx, 1, l2, &n2);
        _exit(1);
    }
    int status = 0;
    waitpid(pid, &status, 0);
    CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 78);
    db = open_db(path, MEM_BACKEND_CPU, 0, 0);
    CHECK(db != NULL);
    if (db == NULL) return;
    mem_stats_out s = stats(db);
    /* Every append before the crash committed; the triggering one did too
     * (compaction runs after commit). */
    CHECK(s.events > 1000);
    mem_db *again = open_db(path, MEM_BACKEND_CPU, 0, 0);
    mem_close(again);
    compare_with_rebuild(db, path, MEM_BACKEND_CPU, &qseed);
    printf("  crash    events after crash=%llu (1000 before the child ran)\n", (unsigned long long)s.events);
    mem_close(db);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-delta-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    randomized(MEM_BACKEND_CPU_REF, "cpu-ref");
    randomized(MEM_BACKEND_CPU, "cpu");
    {
        char probe[512];
        snprintf(probe, sizeof probe, "%s/probe.db", g_dir);
        mem_db *m = open_db(probe, MEM_BACKEND_METAL, 0, 0);
        if (m != NULL) {
            mem_close(m);
            randomized(MEM_BACKEND_METAL, "metal");
        } else {
            printf("  metal    not available; skipped (covered by make test-metal on Metal hosts)\n");
        }
    }
    tight_budget();
    crash_in_compaction();
    printf("delta: %d checks, %d failures\n", g_checks, g_failures);
    if (g_failures == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return g_failures == 0 ? 0 : 1;
}
