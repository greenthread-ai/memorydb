/* Core engine tests (CPU only). Built with MEM_ENABLE_TEST_HOOKS. */
#include <math.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <unistd.h>

#include "memory.h"
#include "sqlite3.h"

static int g_failures = 0;
static int g_checks = 0;

#define CHECK(cond)                                                                        \
    do {                                                                                   \
        g_checks++;                                                                        \
        if (!(cond)) {                                                                     \
            fprintf(stderr, "  FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond);              \
            g_failures++;                                                                  \
        }                                                                                  \
    } while (0)

#define CHECK_ST(expr, want)                                                               \
    do {                                                                                   \
        mem_status st_ = (expr);                                                           \
        g_checks++;                                                                        \
        if (st_ != (want)) {                                                               \
            fprintf(stderr, "  FAIL %s:%d: %s -> %s (want %s): %s\n", __FILE__, __LINE__,  \
                    #expr, mem_status_name(st_), mem_status_name(want), err.message);      \
            g_failures++;                                                                  \
        }                                                                                  \
    } while (0)

/* ---- deterministic RNG (splitmix64) ---- */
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

static void make_path(char *out, size_t n, const char *name) {
    snprintf(out, n, "%s/%s", g_dir, name);
}

#define DIM 16

static const mem_profile k_profile = {
    .id = "test-profile",
    .dim = DIM,
    .provider = "synthetic",
    .model = "splitmix",
    .revision = "1",
    .tokenizer = "bytes-v1",
    .normalization = "l2-fp32",
};

static mem_db *open_db(const char *name, uint32_t flags, uint64_t budget) {
    char path[512];
    make_path(path, sizeof path, name);
    mem_open_options o = {.struct_size = sizeof o,
                          .path = path,
                          .backend = MEM_BACKEND_CPU_REF,
                          .profile = &k_profile,
                          .debug_flags = flags,
                          .max_native_bytes = budget};
    mem_db *db = NULL;
    mem_error err = {{0}};
    mem_status st = mem_open(&o, &db, &err);
    if (st != MEM_OK) {
        fprintf(stderr, "  open %s failed: %s %s\n", name, mem_status_name(st), err.message);
        return NULL;
    }
    return db;
}

typedef struct ev_builder {
    mem_event_input e;
    mem_chunk_input chunks[8];
    float vecs[8][DIM];
    char text[512];
} ev_builder;

/* Builds an event whose text is split into n_chunks equal-ish chunks. */
static void build_event(ev_builder *b, const char *ns, const char *conv, const char *id,
                        int64_t ordinal, const char *text, uint32_t n_chunks, uint64_t seed) {
    memset(b, 0, sizeof *b);
    snprintf(b->text, sizeof b->text, "%s", text);
    size_t len = strlen(b->text);
    uint64_t s = seed;
    for (uint32_t c = 0; c < n_chunks; c++) {
        b->chunks[c].byte_start = (uint32_t)(len * c / n_chunks);
        b->chunks[c].byte_end = (uint32_t)(len * (c + 1) / n_chunks);
        b->chunks[c].token_count = 1 + c;
        for (int j = 0; j < DIM; j++) {
            b->vecs[c][j] = rng_float(&s);
        }
        b->chunks[c].vector = b->vecs[c];
    }
    b->e = (mem_event_input){
        .namespace_ = ns,
        .event_id = id,
        .conversation_id = conv,
        .ordinal = ordinal,
        .role = "user",
        .text = (const uint8_t *)b->text,
        .text_len = len,
        .created_at_ms = 1700000000000 + ordinal,
        .tokenizer = "bytes-v1",
        .profile_id = "test-profile",
        .chunks = b->chunks,
        .chunk_count = n_chunks,
    };
}

static mem_status append1(mem_db *db, ev_builder *b, mem_append_result *r, mem_error *err) {
    return mem_append(db, &b->e, 1, r, err);
}

static mem_results *search(mem_db *db, const char *ns, const char *conv, const float *q,
                           uint32_t k) {
    mem_search_request req = {.struct_size = sizeof req,
                              .namespace_ = ns,
                              .conversation_id = conv,
                              .query = q,
                              .dim = DIM,
                              .top_k = k};
    mem_results *r = NULL;
    mem_error err = {{0}};
    mem_status st = mem_search(db, &req, &r, &err);
    if (st != MEM_OK) {
        fprintf(stderr, "  search failed: %s %s\n", mem_status_name(st), err.message);
        return NULL;
    }
    return r;
}

/* ------------------------------------------------------------- tests */

static void test_open_and_pragmas(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("open.db", 0, 0);
    CHECK(db != NULL);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.dim == DIM);
    CHECK(strcmp(s.profile_id, "test-profile") == 0);
    CHECK(strcmp(s.backend, "cpu-ref") == 0);
    CHECK(s.native_bytes_budget == MEM_DEFAULT_MAX_NATIVE_BYTES);
    mem_close(db);

    char path[512];
    make_path(path, sizeof path, "open.db");
    sqlite3 *raw = NULL;
    CHECK(sqlite3_open(path, &raw) == SQLITE_OK);
    sqlite3_stmt *st = NULL;
    sqlite3_prepare_v2(raw, "PRAGMA journal_mode", -1, &st, NULL);
    CHECK(sqlite3_step(st) == SQLITE_ROW);
    CHECK(strcmp((const char *)sqlite3_column_text(st, 0), "wal") == 0);
    sqlite3_finalize(st);
    sqlite3_prepare_v2(raw, "PRAGMA user_version", -1, &st, NULL);
    CHECK(sqlite3_step(st) == SQLITE_ROW && sqlite3_column_int(st, 0) == 3);
    sqlite3_finalize(st);
    sqlite3_close(raw);

    /* Reopen without profile uses stored one; different profile conflicts. */
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = MEM_BACKEND_CPU_REF};
    CHECK_ST(mem_open(&o, &db, &err), MEM_OK);
    mem_close(db);
    mem_profile other = k_profile;
    other.dim = 32;
    o.profile = &other;
    CHECK_ST(mem_open(&o, &db, &err), MEM_ERR_CONFLICT);
    CHECK(db == NULL);
    other = k_profile;
    other.revision = "2";
    CHECK_ST(mem_open(&o, &db, &err), MEM_ERR_CONFLICT);

    /* Explicit metal either works for real or fails clearly (never a silent
     * CPU fallback); auto reports how it chose. */
    o.profile = NULL;
    o.backend = MEM_BACKEND_METAL;
    mem_status mst = mem_open(&o, &db, &err);
    CHECK(mst == MEM_OK || mst == MEM_ERR_UNAVAILABLE);
    if (mst == MEM_OK) {
        CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
        CHECK(strcmp(s.backend, "metal") == 0 && s.backend_device[0] != '\0');
        mem_close(db);
    } else {
        CHECK(strstr(err.message, "metal") != NULL);
    }
    o.backend = MEM_BACKEND_AUTO;
    CHECK_ST(mem_open(&o, &db, &err), MEM_OK);
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(strstr(s.backend_reason, "auto") != NULL);
    mem_close(db);

    /* Invalid options never abort. */
    CHECK_ST(mem_open(NULL, &db, &err), MEM_ERR_INVALID);
    mem_open_options bad = {.struct_size = 1, .path = path};
    CHECK_ST(mem_open(&bad, &db, &err), MEM_ERR_INVALID);
    bad = (mem_open_options){.struct_size = sizeof bad, .path = ""};
    CHECK_ST(mem_open(&bad, &db, &err), MEM_ERR_INVALID);
    bad = (mem_open_options){.struct_size = sizeof bad, .path = path, .backend = 99};
    CHECK_ST(mem_open(&bad, &db, &err), MEM_ERR_INVALID);

    /* A foreign SQLite database is rejected. */
    char fpath[512];
    make_path(fpath, sizeof fpath, "foreign.db");
    sqlite3_open(fpath, &raw);
    sqlite3_exec(raw, "CREATE TABLE t(x)", NULL, NULL, NULL);
    sqlite3_close(raw);
    o = (mem_open_options){.struct_size = sizeof o, .path = fpath, .profile = &k_profile};
    CHECK_ST(mem_open(&o, &db, &err), MEM_ERR_INVALID);
}

static void test_validation(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("validate.db", 0, 0);
    mem_append_result r;
    ev_builder b;

    build_event(&b, "", "c", "e1", 1, "hello world", 1, 1);
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "", 1, "hello world", 1, 1);
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "hello world", 1, 1);
    b.e.profile_id = "other";
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);

    /* Invalid UTF-8 text. */
    build_event(&b, "ns", "c", "e1", 1, "abc\xff", 1, 1);
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "\xed\xa0\x80", 1, 1); /* surrogate */
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "\xc0\xaf", 1, 1); /* overlong */
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);

    /* Chunk splitting a multi-byte sequence: "é" is 2 bytes. */
    build_event(&b, "ns", "c", "e1", 1, "\xc3\xa9t\xc3\xa9", 1, 1);
    b.chunks[0].byte_end = 1;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);

    /* Overlapping / out-of-range / empty chunks. */
    build_event(&b, "ns", "c", "e1", 1, "hello world", 2, 1);
    b.chunks[1].byte_start = 2;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "hello world", 1, 1);
    b.chunks[0].byte_end = 100;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "hello world", 1, 1);
    b.chunks[0].byte_end = b.chunks[0].byte_start;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    build_event(&b, "ns", "c", "e1", 1, "hello world", 1, 1);
    b.chunks[0].token_count = 257;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    b.chunks[0].token_count = 0;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);

    /* NaN, Inf, zero vectors. */
    build_event(&b, "ns", "c", "e1", 1, "hello world", 1, 1);
    b.vecs[0][3] = NAN;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    b.vecs[0][3] = INFINITY;
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);
    memset(b.vecs[0], 0, sizeof b.vecs[0]);
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_INVALID);

    /* Batch is all-or-nothing: a bad second event rejects the first. */
    ev_builder b2;
    build_event(&b, "ns", "c", "ok1", 1, "fine", 1, 1);
    build_event(&b2, "ns", "c", "bad", 2, "fine", 1, 2);
    b2.vecs[0][0] = NAN;
    mem_event_input batch[2] = {b.e, b2.e};
    mem_append_result rs[2];
    CHECK_ST(mem_append(db, batch, 2, rs, &err), MEM_ERR_INVALID);

    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 0 && s.chunks == 0 && s.vectors == 0);

    /* Search validation. */
    float q[DIM] = {1};
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = "ns", .query = q,
                              .dim = DIM, .top_k = 0};
    mem_results *res = NULL;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_ERR_INVALID);
    req.top_k = 101;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_ERR_INVALID);
    req.top_k = 10;
    req.dim = DIM + 1;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_ERR_INVALID);
    req.dim = DIM;
    req.namespace_ = NULL;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_ERR_INVALID);
    req.namespace_ = "ns";
    float zq[DIM] = {0};
    req.query = zq;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_ERR_INVALID);
    req.query = q;
    CHECK_ST(mem_search(db, &req, &res, &err), MEM_OK);
    CHECK(res != NULL && res->count == 0 && res->eligible == 0);
    mem_free_results(res);
    CHECK_ST(mem_append(db, NULL, 1, rs, &err), MEM_ERR_INVALID);
    CHECK_ST(mem_delete(db, "ns", NULL, &err), MEM_ERR_INVALID);
    mem_close(db);
}

/* Brute-force reference in double precision. */
typedef struct ref_hit {
    double score;
    int64_t chunk_id;
} ref_hit;

static int ref_cmp(const void *a, const void *b) {
    const ref_hit *x = a, *y = b;
    if (x->score != y->score) return x->score < y->score ? 1 : -1;
    return x->chunk_id < y->chunk_id ? -1 : (x->chunk_id > y->chunk_id);
}

static void normalize_d(const float *in, double *out) {
    double ss = 0;
    for (int j = 0; j < DIM; j++) ss += (double)in[j] * in[j];
    double n = sqrt(ss);
    for (int j = 0; j < DIM; j++) out[j] = in[j] / n;
}

static void test_exact_search_and_isolation(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("search.db", 0, 0);
    enum { NS = 10, PER_NS = 30, CH = 3 };
    static ev_builder evs[NS * PER_NS];
    static char ids[NS * PER_NS][32], nss[NS][16], convs[2][8] = {"c0", "c1"};
    static mem_event_input batch[NS * PER_NS];
    static mem_append_result rs[NS * PER_NS];
    for (int n = 0; n < NS; n++) snprintf(nss[n], sizeof nss[n], "tenant-%d", n);
    int k = 0;
    for (int n = 0; n < NS; n++) {
        for (int i = 0; i < PER_NS; i++, k++) {
            snprintf(ids[k], sizeof ids[k], "ev-%d", i);
            build_event(&evs[k], nss[n], convs[i % 2], ids[k], i,
                        "the quick brown fox jumps over the lazy dog", CH, (uint64_t)k * 7 + 1);
            batch[k] = evs[k].e;
        }
    }
    CHECK_ST(mem_append(db, batch, NS * PER_NS, rs, &err), MEM_OK);
    for (int i = 0; i < NS * PER_NS; i++) {
        CHECK(!rs[i].replayed && rs[i].chunk_count == CH);
    }

    uint64_t qs = 12345;
    for (int trial = 0; trial < 20; trial++) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(&qs);
        double qn[DIM];
        normalize_d(q, qn);
        int n = trial % NS;
        const char *conv = (trial % 3 == 0) ? "c1" : NULL;
        /* Reference over eligible vectors only. */
        ref_hit ref[PER_NS * CH];
        int nref = 0;
        for (int i = 0; i < PER_NS; i++) {
            int idx = n * PER_NS + i;
            if (conv && strcmp(evs[idx].e.conversation_id, conv) != 0) continue;
            for (int c = 0; c < CH; c++) {
                double v[DIM], dot = 0;
                normalize_d(evs[idx].vecs[c], v);
                for (int j = 0; j < DIM; j++) dot += v[j] * qn[j];
                ref[nref++] = (ref_hit){dot, rs[idx].first_chunk_id + c};
            }
        }
        qsort(ref, (size_t)nref, sizeof ref[0], ref_cmp);
        mem_results *r = search(db, nss[n], conv, q, 10);
        CHECK(r != NULL);
        if (r == NULL) continue;
        CHECK(r->count == 10);
        CHECK(r->eligible == (uint64_t)nref);
        CHECK(strcmp(r->backend, "cpu-ref") == 0);
        CHECK(strcmp(r->profile_id, "test-profile") == 0);
        for (uint32_t h = 0; h < r->count; h++) {
            CHECK(strcmp(r->hits[h].namespace_, nss[n]) == 0);
            if (conv) CHECK(strcmp(r->hits[h].conversation_id, conv) == 0);
            CHECK(fabs((double)r->hits[h].score - ref[h].score) <= 1e-4);
            CHECK(r->hits[h].chunk_id == ref[h].chunk_id);
            if (h > 0) CHECK(r->hits[h - 1].score >= r->hits[h].score);
            /* Raw span matches the original bytes. */
            const mem_hit *hit = &r->hits[h];
            CHECK(hit->span_len == hit->byte_end - hit->byte_start);
            CHECK(memcmp(hit->span,
                         &"the quick brown fox jumps over the lazy dog"[hit->byte_start],
                         hit->span_len) == 0);
        }
        mem_free_results(r);
    }
    /* Unknown namespace / conversation -> empty, never another tenant's data. */
    float q[DIM] = {1, 2, 3};
    mem_results *r = search(db, "tenant-x", NULL, q, 10);
    CHECK(r && r->count == 0);
    mem_free_results(r);
    r = search(db, "tenant-1", "nope", q, 10);
    CHECK(r && r->count == 0);
    mem_free_results(r);
    /* top_k larger than eligible returns all eligible. */
    r = search(db, "tenant-2", "c0", q, 100);
    CHECK(r && r->count == (PER_NS / 2) * CH);
    mem_free_results(r);
    mem_close(db);
}

static void test_ties_and_idempotency(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("ties.db", 0, 0);
    ev_builder b[4];
    mem_append_result r[4];
    for (int i = 0; i < 4; i++) {
        char id[8];
        snprintf(id, sizeof id, "t%d", i);
        build_event(&b[i], "ns", "c", strdup(id), i, "same vector", 1, 99);
        CHECK_ST(append1(db, &b[i], &r[i], &err), MEM_OK);
    }
    float q[DIM];
    memcpy(q, b[0].vecs[0], sizeof q);
    mem_results *res = search(db, "ns", NULL, q, 3);
    CHECK(res && res->count == 3);
    if (res) {
        for (uint32_t i = 0; i < 3; i++) CHECK(res->hits[i].chunk_id == r[i].first_chunk_id);
    }
    mem_free_results(res);

    /* Identical replay returns the original IDs. */
    mem_append_result again;
    CHECK_ST(append1(db, &b[1], &again, &err), MEM_OK);
    CHECK(again.replayed && again.event_pk == r[1].event_pk &&
          again.first_chunk_id == r[1].first_chunk_id);
    /* Replay with a scaled vector normalizes identically -> still identical. */
    for (int j = 0; j < DIM; j++) b[1].vecs[0][j] *= 4.0f;
    CHECK_ST(append1(db, &b[1], &again, &err), MEM_OK);
    CHECK(again.replayed);
    /* Conflicting replays fail. */
    ev_builder c = b[1];
    c.e.chunks = c.chunks;
    for (int j = 0; j < DIM; j++) c.chunks[0].vector = c.vecs[0];
    c.e.ordinal = 42;
    CHECK_ST(append1(db, &c, &again, &err), MEM_ERR_CONFLICT);
    c.e.ordinal = b[1].e.ordinal;
    c.e.text = (const uint8_t *)"same vectoR";
    CHECK_ST(append1(db, &c, &again, &err), MEM_ERR_CONFLICT);
    c.e.text = b[1].e.text;
    c.vecs[0][0] += 1.0f;
    CHECK_ST(append1(db, &c, &again, &err), MEM_ERR_CONFLICT);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 4 && s.vectors == 4);
    mem_close(db);
}

static void test_delete_and_restart(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("persist.db", 0, 0);
    /* Text with multi-byte chars and an embedded NUL. */
    static const uint8_t text[] = "caf\xc3\xa9 \xf0\x9f\x98\x80 a\0b end";
    const size_t tlen = sizeof text - 1;
    ev_builder b;
    build_event(&b, "ns", "c", "keep", 1, "x", 1, 5);
    b.e.text = text;
    b.e.text_len = tlen;
    b.chunks[0] = (mem_chunk_input){.byte_start = 0, .byte_end = 5, .token_count = 2,
                                    .vector = b.vecs[0]};
    b.chunks[1] = (mem_chunk_input){.byte_start = 6, .byte_end = (uint32_t)tlen,
                                    .token_count = 4, .vector = b.vecs[1]};
    for (int j = 0; j < DIM; j++) b.vecs[1][j] = (float)(j + 1);
    b.e.chunk_count = 2;
    static const uint8_t meta[] = "{\"k\":\"v\"}";
    b.e.metadata = meta;
    b.e.metadata_len = sizeof meta - 1;
    mem_append_result rk, rd;
    CHECK_ST(append1(db, &b, &rk, &err), MEM_OK);
    ev_builder d;
    build_event(&d, "ns", "c", "gone", 2, "delete me please", 2, 6);
    CHECK_ST(append1(db, &d, &rd, &err), MEM_OK);

    mem_results *r = search(db, "ns", NULL, d.vecs[0], 10);
    CHECK(r && r->count == 4 && r->hits[0].chunk_id == rd.first_chunk_id);
    mem_free_results(r);

    CHECK_ST(mem_delete(db, "ns", "gone", &err), MEM_OK);
    CHECK_ST(mem_delete(db, "ns", "gone", &err), MEM_ERR_NOT_FOUND);
    CHECK_ST(mem_delete(db, "other", "keep", &err), MEM_ERR_NOT_FOUND);
    r = search(db, "ns", NULL, d.vecs[0], 10);
    CHECK(r && r->count == 2);
    for (uint32_t i = 0; r && i < r->count; i++) CHECK(strcmp(r->hits[i].event_id, "keep") == 0);
    mem_free_results(r);
    mem_close(db);

    /* Restart: raw bytes and results survive. */
    db = open_db("persist.db", 0, 0);
    CHECK(db != NULL);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 1 && s.chunks == 2 && s.vectors == 2);
    r = search(db, "ns", NULL, b.vecs[1], 1);
    CHECK(r && r->count == 1);
    if (r && r->count == 1) {
        CHECK(r->hits[0].chunk_id == rk.first_chunk_id + 1);
        CHECK(r->hits[0].span_len == tlen - 6);
        CHECK(memcmp(r->hits[0].span, text + 6, tlen - 6) == 0);
        CHECK(fabsf(r->hits[0].score - 1.0f) <= 1e-5f);
    }
    mem_free_results(r);
    mem_close(db);

    /* Exact original bytes in storage. */
    char path[512];
    make_path(path, sizeof path, "persist.db");
    sqlite3 *raw;
    sqlite3_open(path, &raw);
    sqlite3_stmt *st;
    sqlite3_prepare_v2(raw, "SELECT text, metadata FROM events WHERE event_id='keep'", -1, &st,
                       NULL);
    CHECK(sqlite3_step(st) == SQLITE_ROW);
    CHECK((size_t)sqlite3_column_bytes(st, 0) == tlen &&
          memcmp(sqlite3_column_blob(st, 0), text, tlen) == 0);
    CHECK((size_t)sqlite3_column_bytes(st, 1) == sizeof meta - 1);
    sqlite3_finalize(st);
    /* Delete removed chunks and vectors (no orphans). */
    sqlite3_prepare_v2(raw,
                       "SELECT (SELECT count(*) FROM chunks), (SELECT count(*) FROM embeddings)",
                       -1, &st, NULL);
    CHECK(sqlite3_step(st) == SQLITE_ROW && sqlite3_column_int(st, 0) == 2 &&
          sqlite3_column_int(st, 1) == 2);
    sqlite3_finalize(st);
    sqlite3_close(raw);

    /* Chunk IDs are never reused after delete. */
    db = open_db("persist.db", 0, 0);
    build_event(&d, "ns", "c", "new", 3, "fresh", 1, 7);
    mem_append_result rn;
    CHECK_ST(append1(db, &d, &rn, &err), MEM_OK);
    CHECK(rn.first_chunk_id > rd.first_chunk_id + 1);
    mem_close(db);
}

static void test_interrupted_transaction(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("crash.db", 0, 0);
    ev_builder b;
    mem_append_result r;
    build_event(&b, "ns", "c", "before", 1, "committed before crash", 2, 11);
    CHECK_ST(append1(db, &b, &r, &err), MEM_OK);
    mem_close(db);

    fflush(NULL);
    pid_t pid = fork();
    if (pid == 0) {
        mem_db *cdb = open_db("crash.db", MEM_DEBUG_CRASH_BEFORE_COMMIT, 0);
        ev_builder cb;
        mem_append_result cr;
        mem_error cerr;
        build_event(&cb, "ns", "c", "lost", 2, "never committed", 2, 12);
        append1(cdb, &cb, &cr, &cerr);
        _exit(1); /* hook should have exited with 77 */
    }
    int status = 0;
    waitpid(pid, &status, 0);
    CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 77);

    db = open_db("crash.db", 0, 0);
    CHECK(db != NULL);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 1 && s.chunks == 2 && s.vectors == 2);
    CHECK_ST(mem_delete(db, "ns", "lost", &err), MEM_ERR_NOT_FOUND);
    mem_results *res = search(db, "ns", NULL, b.vecs[0], 10);
    CHECK(res && res->count == 2);
    mem_free_results(res);
    mem_close(db);
}

static void test_publish_failure_never_stale(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("publish.db", MEM_DEBUG_FAIL_PUBLISH_ONCE, 0);
    ev_builder b;
    mem_append_result r;
    build_event(&b, "ns", "c", "e1", 1, "publish fails", 1, 21);
    CHECK_ST(append1(db, &b, &r, &err), MEM_ERR_UNAVAILABLE);
    CHECK(strstr(err.message, "committed") != NULL);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.index_dirty && s.events == 1);
    /* The next search rebuilds and sees the committed data. */
    mem_results *res = search(db, "ns", NULL, b.vecs[0], 5);
    CHECK(res && res->count == 1 && res->timings.rebuild_ns > 0);
    mem_free_results(res);
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(!s.index_dirty);
    /* Replay after the failed acknowledgement is idempotent. */
    mem_append_result r2;
    CHECK_ST(append1(db, &b, &r2, &err), MEM_OK);
    CHECK(r2.replayed && r2.first_chunk_id == r.first_chunk_id);
    mem_close(db);
}

static void test_budget(void) {
    mem_error err = {{0}};
    /* 1 MiB budget. An empty snapshot already reserves delta capacity
     * (4096 rows) and run slots, about 350 KiB at 16 dims. */
    enum { BUDGET = 1024 * 1024, N = 2500 };
    mem_db *db = open_db("budget.db", 0, BUDGET);
    CHECK(db != NULL);
    static ev_builder evs[N];
    static mem_event_input batch[N];
    static mem_append_result rs[N];
    static char ids[N][16];
    for (int i = 0; i < N; i++) {
        snprintf(ids[i], sizeof ids[i], "b%d", i);
        build_event(&evs[i], "ns", "c", ids[i], i, "budget test text", 8, (uint64_t)i);
        batch[i] = evs[i].e;
    }
    /* 20000 vectors x 64 B = 1.25 MiB matrix alone > 1 MiB budget. */
    CHECK_ST(mem_append(db, batch, N, rs, &err), MEM_ERR_RESOURCE);
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 0 && !s.index_dirty);
    CHECK(s.native_bytes_peak <= BUDGET);
    /* A small batch fits. */
    CHECK_ST(mem_append(db, batch, 10, rs, &err), MEM_OK);
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.vectors == 80 && s.native_bytes <= s.native_bytes_budget);
    mem_close(db);
}

static void test_corrupt_record(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("corrupt.db", 0, 0);
    ev_builder b;
    mem_append_result r;
    build_event(&b, "ns", "c", "e1", 1, "will be corrupted", 1, 31);
    CHECK_ST(append1(db, &b, &r, &err), MEM_OK);
    mem_close(db);
    char path[512];
    make_path(path, sizeof path, "corrupt.db");
    static const char *const corruptions[] = {
        "UPDATE embeddings SET vector = x'00112233'",
        "UPDATE embeddings SET vector = zeroblob(64)",
        "UPDATE embeddings SET dim = 8",
    };
    for (size_t i = 0; i < 3; i++) {
        char p2[512];
        snprintf(p2, sizeof p2, "%s/corrupt-%zu.db", g_dir, i);
        sqlite3 *raw;
        sqlite3_open(path, &raw);
        char sql[600];
        snprintf(sql, sizeof sql, "VACUUM INTO '%s'", p2);
        CHECK(sqlite3_exec(raw, sql, NULL, NULL, NULL) == SQLITE_OK);
        sqlite3_close(raw);
        sqlite3_open(p2, &raw);
        CHECK(sqlite3_exec(raw, corruptions[i], NULL, NULL, NULL) == SQLITE_OK);
        sqlite3_close(raw);
        mem_open_options o = {.struct_size = sizeof o, .path = p2};
        mem_db *cdb = NULL;
        CHECK_ST(mem_open(&o, &cdb, &err), MEM_ERR_CORRUPT);
        CHECK(cdb == NULL);
    }
}

static void test_backup(void) {
    mem_error err = {{0}};
    mem_db *db = open_db("backup-src.db", 0, 0);
    ev_builder b;
    mem_append_result r;
    build_event(&b, "ns", "c", "e1", 1, "backed up", 2, 41);
    CHECK_ST(append1(db, &b, &r, &err), MEM_OK);
    char dest[512];
    make_path(dest, sizeof dest, "backup-dst.db");
    CHECK_ST(mem_backup(db, dest, &err), MEM_OK);
    CHECK_ST(mem_backup(db, dest, &err), MEM_ERR_CONFLICT);
    mem_close(db);
    mem_open_options o = {.struct_size = sizeof o, .path = dest};
    CHECK_ST(mem_open(&o, &db, &err), MEM_OK);
    mem_results *res = search(db, "ns", NULL, b.vecs[1], 1);
    CHECK(res && res->count == 1 && res->hits[0].chunk_id == r.first_chunk_id + 1);
    mem_free_results(res);
    mem_close(db);
}

/* Concurrent writers and readers: every acknowledged event is searchable,
 * results are always within the requested namespace. */
typedef struct worker {
    mem_db *db;
    int id;
    int ok;
    int bad;
} worker;

static void *writer(void *arg) {
    worker *w = arg;
    for (int i = 0; i < 40; i++) {
        ev_builder b;
        char id[32], ns[16];
        snprintf(id, sizeof id, "w%d-%d", w->id, i);
        snprintf(ns, sizeof ns, "cw-%d", w->id);
        build_event(&b, ns, "c", id, i, "concurrent write", 1, (uint64_t)(w->id * 1000 + i));
        mem_append_result r;
        mem_error err;
        if (append1(w->db, &b, &r, &err) != MEM_OK) {
            w->bad++;
            continue;
        }
        /* Read-your-write: the exact vector must be the top hit. */
        mem_results *res = search(w->db, ns, NULL, b.vecs[0], 1);
        if (res && res->count == 1 && res->hits[0].chunk_id == r.first_chunk_id &&
            strcmp(res->hits[0].namespace_, ns) == 0) {
            w->ok++;
        } else {
            w->bad++;
        }
        mem_free_results(res);
    }
    return NULL;
}

static void *reader(void *arg) {
    worker *w = arg;
    uint64_t s = (uint64_t)w->id;
    for (int i = 0; i < 200; i++) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(&s);
        char ns[16];
        snprintf(ns, sizeof ns, "cw-%d", i % 4);
        mem_results *res = search(w->db, ns, NULL, q, 10);
        if (res == NULL) {
            w->bad++;
            continue;
        }
        for (uint32_t h = 0; h < res->count; h++) {
            if (strcmp(res->hits[h].namespace_, ns) != 0) w->bad++;
        }
        w->ok++;
        mem_free_results(res);
    }
    return NULL;
}

static void test_concurrency(void) {
    mem_db *db = open_db("concurrent.db", 0, 0);
    pthread_t th[8];
    worker ws[8];
    for (int i = 0; i < 8; i++) {
        ws[i] = (worker){.db = db, .id = i % 4};
        pthread_create(&th[i], NULL, i < 4 ? writer : reader, &ws[i]);
    }
    int ok = 0, bad = 0;
    for (int i = 0; i < 8; i++) {
        pthread_join(th[i], NULL);
        ok += ws[i].ok;
        bad += ws[i].bad;
    }
    CHECK(bad == 0);
    CHECK(ok == 4 * 40 + 4 * 200);
    mem_error err = {{0}};
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK_ST(mem_stats(db, &s, &err), MEM_OK);
    CHECK(s.events == 160 && s.vectors == 160);
    mem_close(db);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-test-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    struct {
        const char *name;
        void (*fn)(void);
    } tests[] = {
        {"open_and_pragmas", test_open_and_pragmas},
        {"validation", test_validation},
        {"exact_search_and_isolation", test_exact_search_and_isolation},
        {"ties_and_idempotency", test_ties_and_idempotency},
        {"delete_and_restart", test_delete_and_restart},
        {"interrupted_transaction", test_interrupted_transaction},
        {"publish_failure_never_stale", test_publish_failure_never_stale},
        {"budget", test_budget},
        {"corrupt_record", test_corrupt_record},
        {"backup", test_backup},
        {"concurrency", test_concurrency},
    };
    for (size_t i = 0; i < sizeof tests / sizeof tests[0]; i++) {
        int before = g_failures;
        tests[i].fn();
        printf("%-32s %s\n", tests[i].name, g_failures == before ? "ok" : "FAIL");
    }
    printf("%d checks, %d failures (tmp %s)\n", g_checks, g_failures, g_dir);
    if (g_failures == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) {
            fprintf(stderr, "warning: could not remove %s\n", g_dir);
        }
    }
    return g_failures == 0 ? 0 : 1;
}
