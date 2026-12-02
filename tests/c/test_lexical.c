/* Lexical (FTS5/BM25) and hybrid (RRF) search tests.
 *   - lexical results equal a direct FTS5 bm25 query restricted to the
 *     namespace (and conversation) on the same database
 *   - hybrid results equal reciprocal rank fusion recomputed here from the
 *     engine's own dense and lexical rankings
 *   - filters apply before ranking: no hit ever leaves the namespace
 *   - user text cannot inject FTS5 syntax
 *   - the FTS index stays transactionally consistent (append, delete,
 *     interrupted transaction, failed publication, restart)
 *   - a V0.2 database (schema 1, no FTS) is migrated and backfilled */
#include <math.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

#include "memory.h"
#include "sqlite3.h"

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

enum { DIM = 16, NS = 3, EVENTS = 900 };
static const char *const k_ns[NS] = {"alpha", "beta", "gamma"};
static const char *const k_conv[2] = {"c0", "c1"};
static const char *const k_words[] = {
    "postgres", "billing",  "invoice", "deadline", "café",    "résumé",  "locker", "4417",
    "codename", "heron",    "release", "budget",   "meeting", "tuesday", "bug",    "crash",
    "deploy",   "rollback", "token",   "quota",    "Lisbon",  "beagle",  "sushi",  "naïve"};
enum { NWORDS = sizeof k_words / sizeof k_words[0] };
static char g_dir[256];

static mem_db *open_db(const char *path, uint32_t flags) {
    mem_profile p = {.id = "lex", .dim = DIM, .provider = "synthetic", .model = "m",
                     .revision = "1", .tokenizer = "t", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = MEM_BACKEND_CPU,
                          .profile = &p, .debug_flags = flags};
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (mem_open(&o, &db, &err) != MEM_OK) {
        fprintf(stderr, "  open: %s\n", err.message);
    }
    return db;
}

static char g_texts[EVENTS][160];
static float g_vecs[EVENTS][2][DIM];

/* Each event: 2 chunks ("<words A> | <words B>"), random words + vectors. */
static void populate(mem_db *db, uint64_t seed) {
    static mem_event_input evs[EVENTS];
    static mem_chunk_input ch[EVENTS][2];
    static char ids[EVENTS][16];
    static mem_append_result rs[EVENTS];
    for (int i = 0; i < EVENTS; i++) {
        char a[80] = {0}, b[80] = {0};
        for (int w = 0; w < 4; w++) {
            strcat(a, k_words[rng_next(&seed) % NWORDS]);
            strcat(a, " ");
            strcat(b, k_words[rng_next(&seed) % NWORDS]);
            strcat(b, " ");
        }
        snprintf(g_texts[i], sizeof g_texts[i], "%s| %s", a, b);
        uint32_t split = (uint32_t)strlen(a);
        for (int c = 0; c < 2; c++) {
            for (int j = 0; j < DIM; j++) g_vecs[i][c][j] = rng_float(&seed);
        }
        ch[i][0] = (mem_chunk_input){.byte_start = 0, .byte_end = split, .token_count = 4,
                                     .vector = g_vecs[i][0]};
        ch[i][1] = (mem_chunk_input){.byte_start = split, .byte_end = (uint32_t)strlen(g_texts[i]),
                                     .token_count = 5, .vector = g_vecs[i][1]};
        snprintf(ids[i], sizeof ids[i], "e%d", i);
        evs[i] = (mem_event_input){.namespace_ = k_ns[i % NS], .event_id = ids[i],
                                   .conversation_id = k_conv[(i / NS) % 2], .ordinal = i,
                                   .role = "user", .text = (const uint8_t *)g_texts[i],
                                   .text_len = strlen(g_texts[i]), .created_at_ms = 1,
                                   .tokenizer = "t", .profile_id = "lex", .chunks = ch[i],
                                   .chunk_count = 2};
    }
    mem_error err = {{0}};
    mem_status st = mem_append(db, evs, EVENTS, rs, &err);
    if (st != MEM_OK) fprintf(stderr, "  populate: %s\n", err.message);
    CHECK(st == MEM_OK);
}

static mem_results *search(mem_db *db, mem_search_mode mode, const char *ns, const char *conv,
                           const char *text, const float *q, uint32_t k, mem_status *st_out) {
    mem_search_request r = {.struct_size = sizeof r, .namespace_ = ns, .conversation_id = conv,
                            .query = q, .dim = q ? DIM : 0, .top_k = k, .mode = mode,
                            .query_text = text};
    mem_results *out = NULL;
    mem_error err = {{0}};
    mem_status st = mem_search(db, &r, &out, &err);
    if (st_out) *st_out = st;
    else if (st != MEM_OK) fprintf(stderr, "  search: %s\n", err.message);
    return out;
}

/* Reference lexical ranking via a direct FTS5 query on the same file. */
static int ref_lexical(const char *path, const char *match, const char *ns, const char *conv,
                       int64_t *ids, double *scores, int cap) {
    sqlite3 *raw;
    sqlite3_open_v2(path, &raw, SQLITE_OPEN_READONLY, NULL);
    sqlite3_stmt *q;
    int rc = sqlite3_prepare_v2(
        raw,
        "SELECT f.rowid, bm25(chunks_fts) s FROM chunks_fts f JOIN chunks c ON c.id = f.rowid "
        "JOIN events e ON e.pk = c.event_pk WHERE chunks_fts MATCH ?1 AND e.namespace = ?2 "
        "AND (?3 IS NULL OR e.conversation_id = ?3) ORDER BY s, f.rowid LIMIT ?4",
        -1, &q, NULL);
    CHECK(rc == SQLITE_OK);
    sqlite3_bind_text(q, 1, match, -1, SQLITE_STATIC);
    sqlite3_bind_text(q, 2, ns, -1, SQLITE_STATIC);
    if (conv) sqlite3_bind_text(q, 3, conv, -1, SQLITE_STATIC);
    else sqlite3_bind_null(q, 3);
    sqlite3_bind_int(q, 4, cap);
    int n = 0;
    while (sqlite3_step(q) == SQLITE_ROW && n < cap) {
        ids[n] = sqlite3_column_int64(q, 0);
        scores[n] = -sqlite3_column_double(q, 1);
        n++;
    }
    sqlite3_finalize(q);
    sqlite3_close(raw);
    return n;
}

static void test_lexical_vs_reference(const char *path, mem_db *db) {
    static const struct {
        const char *text, *match;
    } cases[] = {
        {"postgres billing", "\"postgres\" OR \"billing\""},
        {"cafe", "\"cafe\""}, /* diacritics removed: matches café */
        {"4417 locker", "\"4417\" OR \"locker\""},
        {"Lisbon beagle sushi", "\"Lisbon\" OR \"beagle\" OR \"sushi\""},
    };
    for (size_t c = 0; c < sizeof cases / sizeof cases[0]; c++) {
        for (int n = 0; n < NS; n++) {
            for (int cv = -1; cv < 2; cv++) {
                const char *conv = cv < 0 ? NULL : k_conv[cv];
                mem_results *r = search(db, MEM_SEARCH_LEXICAL, k_ns[n], conv, cases[c].text, NULL, 20, NULL);
                int64_t ids[20];
                double sc[20];
                int nref = ref_lexical(path, cases[c].match, k_ns[n], conv, ids, sc, 20);
                CHECK(r != NULL && (int)r->count == nref);
                CHECK(nref > 0);
                for (uint32_t i = 0; r && i < r->count && (int)i < nref; i++) {
                    CHECK(r->hits[i].chunk_id == ids[i]);
                    CHECK(fabs(r->hits[i].score - sc[i]) <= 1e-4 * fabs(sc[i]) + 1e-6);
                    CHECK(r->hits[i].lexical_rank == i + 1 && r->hits[i].dense_rank == 0);
                    CHECK(strcmp(r->hits[i].namespace_, k_ns[n]) == 0);
                    if (conv) CHECK(strcmp(r->hits[i].conversation_id, conv) == 0);
                    if (i > 0) CHECK(r->hits[i - 1].score >= r->hits[i].score);
                }
                CHECK(r == NULL || strcmp(r->backend, "lexical") == 0);
                mem_free_results(r);
            }
        }
    }
}

static void test_hybrid_is_rrf(mem_db *db) {
    uint64_t seed = 404;
    static const char *const texts[] = {"postgres billing invoice", "codename heron release",
                                        "crash rollback deploy", "résumé café naïve"};
    for (int t = 0; t < 24; t++) {
        float q[DIM];
        for (int j = 0; j < DIM; j++) q[j] = rng_float(&seed);
        const char *ns = k_ns[t % NS];
        const char *conv = t % 3 == 0 ? k_conv[t % 2] : NULL;
        const char *text = texts[t % 4];
        uint32_t k = t % 2 ? 10 : 15;
        uint32_t cand = k * 5 > MEM_HYBRID_MIN_CANDIDATES ? k * 5 : MEM_HYBRID_MIN_CANDIDATES;
        mem_results *d = search(db, MEM_SEARCH_DENSE, ns, conv, NULL, q, cand, NULL);
        mem_results *l = search(db, MEM_SEARCH_LEXICAL, ns, conv, text, NULL, cand, NULL);
        mem_results *h = search(db, MEM_SEARCH_HYBRID, ns, conv, text, q, k, NULL);
        CHECK(d && l && h);
        if (!(d && l && h)) continue;
        /* Recompute RRF over the union. */
        int64_t ids[400];
        double f[400];
        int n = 0;
        for (uint32_t i = 0; i < d->count; i++) {
            ids[n] = d->hits[i].chunk_id;
            f[n++] = 1.0 / (MEM_RRF_K + i + 1);
        }
        for (uint32_t i = 0; i < l->count; i++) {
            int found = -1;
            for (int j = 0; j < n; j++) if (ids[j] == l->hits[i].chunk_id) found = j;
            if (found < 0) {
                ids[n] = l->hits[i].chunk_id;
                f[n++] = 0;
                found = n - 1;
            }
            f[found] += 1.0 / (MEM_RRF_K + i + 1);
        }
        for (int i = 0; i < n; i++) /* sort by fused desc, id asc */
            for (int j = i + 1; j < n; j++)
                if ((float)f[j] > (float)f[i] || ((float)f[j] == (float)f[i] && ids[j] < ids[i])) {
                    double tf = f[i]; f[i] = f[j]; f[j] = tf;
                    int64_t ti = ids[i]; ids[i] = ids[j]; ids[j] = ti;
                }
        uint32_t want = (uint32_t)n < k ? (uint32_t)n : k;
        CHECK(h->count == want);
        for (uint32_t i = 0; i < h->count && i < want; i++) {
            CHECK(h->hits[i].chunk_id == ids[i]);
            CHECK(fabs(h->hits[i].score - f[i]) < 1e-6);
            CHECK(strcmp(h->hits[i].namespace_, ns) == 0);
            CHECK(h->hits[i].dense_rank > 0 || h->hits[i].lexical_rank > 0);
            /* Provenance matches the single-signal rankings. */
            if (h->hits[i].dense_rank > 0) {
                CHECK(d->hits[h->hits[i].dense_rank - 1].chunk_id == h->hits[i].chunk_id);
                CHECK(fabsf(d->hits[h->hits[i].dense_rank - 1].score - h->hits[i].dense_score) < 1e-6f);
            }
            if (h->hits[i].lexical_rank > 0) {
                CHECK(l->hits[h->hits[i].lexical_rank - 1].chunk_id == h->hits[i].chunk_id);
            }
        }
        mem_free_results(d);
        mem_free_results(l);
        mem_free_results(h);
    }
}

static void test_injection_and_validation(mem_db *db) {
    mem_status st;
    /* FTS5 syntax in user text is inert: no error, no unintended operators. */
    static const char *const nasty[] = {"postgres\" OR text:*", "NEAR(postgres billing)", "billing*",
                                        "\"\"\"", "- ^ : ( )", "postgres AND NOT billing",
                                        "{text}: billing", "col:postgres"};
    for (size_t i = 0; i < sizeof nasty / sizeof nasty[0]; i++) {
        mem_results *r = search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, nasty[i], NULL, 10, &st);
        CHECK(st == MEM_OK || st == MEM_ERR_INVALID); /* never an SQL/FTS error */
        if (r) {
            for (uint32_t h = 0; h < r->count; h++) CHECK(strcmp(r->hits[h].namespace_, "alpha") == 0);
        }
        mem_free_results(r);
    }
    /* "AND" / "NOT" are plain words, not operators: "postgres AND NOT billing" behaves as an OR
     * of the words, so it returns hits containing billing. */
    mem_results *r = search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "postgres AND NOT billing", NULL, 50, &st);
    int with_billing = 0;
    for (uint32_t h = 0; r && h < r->count; h++)
        if (strstr((const char *)r->hits[h].span, "billing")) with_billing++;
    CHECK(with_billing > 0);
    mem_free_results(r);
    /* Only punctuation: invalid (no searchable words). */
    search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "!!! ???", NULL, 5, &st);
    CHECK(st == MEM_ERR_INVALID);
    search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, NULL, NULL, 5, &st);
    CHECK(st == MEM_ERR_INVALID);
    search(db, MEM_SEARCH_HYBRID, "alpha", NULL, "billing", NULL, 5, &st); /* hybrid needs a vector */
    CHECK(st == MEM_ERR_INVALID);
    search(db, (mem_search_mode)7, "alpha", NULL, "billing", NULL, 5, &st);
    CHECK(st == MEM_ERR_INVALID);
    char big[MEM_MAX_QUERY_TEXT_BYTES + 8];
    memset(big, 'a', sizeof big - 1);
    big[sizeof big - 1] = '\0';
    search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, big, NULL, 5, &st);
    CHECK(st == MEM_ERR_INVALID);
    search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "bad \xff utf8", NULL, 5, &st);
    CHECK(st == MEM_ERR_INVALID);
    /* Unknown namespace: empty, not an error. */
    r = search(db, MEM_SEARCH_LEXICAL, "nobody", NULL, "billing", NULL, 5, &st);
    CHECK(st == MEM_OK && r && r->count == 0);
    mem_free_results(r);
    /* ABI < 5 callers (smaller struct_size) still get dense search. */
    float q[DIM] = {1};
    mem_search_request old = {.struct_size = offsetof(mem_search_request, mode), .namespace_ = "alpha",
                              .query = q, .dim = DIM, .top_k = 3, .mode = MEM_SEARCH_LEXICAL};
    mem_results *o = NULL;
    mem_error err = {{0}};
    mem_status ost = mem_search(db, &old, &o, &err);
    if (ost != MEM_OK || !o || o->count != 3 || o->hits[0].dense_rank != 1)
        fprintf(stderr, "  old-ABI: st=%s count=%u rank=%u err=%s\n", mem_status_name(ost), o ? o->count : 0,
                o && o->count ? o->hits[0].dense_rank : 99, err.message);
    CHECK(ost == MEM_OK && o && o->count == 3 && o->hits[0].dense_rank == 1);
    mem_free_results(o);
}

static int64_t scalar(const char *path, const char *sql) {
    sqlite3 *raw;
    sqlite3_open_v2(path, &raw, SQLITE_OPEN_READONLY, NULL);
    sqlite3_stmt *q;
    int64_t v = -1;
    if (sqlite3_prepare_v2(raw, sql, -1, &q, NULL) == SQLITE_OK && sqlite3_step(q) == SQLITE_ROW)
        v = sqlite3_column_int64(q, 0);
    sqlite3_finalize(q);
    sqlite3_close(raw);
    return v;
}

static int64_t fts_count(const char *path, const char *match) {
    char sql[256];
    if (match == NULL) {
        /* Contentless table: count indexed rows via a token present in every chunk? Use the
         * docsize shadow table instead (one row per indexed row). */
        return scalar(path, "SELECT count(*) FROM chunks_fts_docsize");
    }
    snprintf(sql, sizeof sql, "SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH '%s'", match);
    return scalar(path, sql);
}

static void test_consistency(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/consist.db", g_dir);
    mem_db *db = open_db(path, 0);
    mem_chunk_input ch = {.byte_start = 0, .byte_end = 21, .token_count = 3, .vector = g_vecs[0][0]};
    mem_event_input e = {.namespace_ = "alpha", .event_id = "x1", .conversation_id = "c0",
                         .role = "user", .text = (const uint8_t *)"zebracorn unique word",
                         .text_len = 21, .created_at_ms = 1, .tokenizer = "t", .profile_id = "lex",
                         .chunks = &ch, .chunk_count = 1};
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(mem_append(db, &e, 1, &r, &err) == MEM_OK);
    CHECK(fts_count(path, "zebracorn") == 1);
    /* Identical replay does not duplicate the index row. */
    CHECK(mem_append(db, &e, 1, &r, &err) == MEM_OK && r.replayed);
    CHECK(fts_count(path, "zebracorn") == 1);
    /* Delete removes the index row in the same transaction. */
    CHECK(mem_delete(db, "alpha", "x1", &err) == MEM_OK);
    CHECK(fts_count(path, "zebracorn") == 0);
    mem_status st;
    mem_results *res = search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "zebracorn", NULL, 5, &st);
    CHECK(st == MEM_OK && res && res->count == 0);
    mem_free_results(res);
    mem_close(db);

    /* Interrupted transaction: neither chunk nor index row survives. */
    fflush(NULL);
    pid_t pid = fork();
    if (pid == 0) {
        mem_db *c = open_db(path, MEM_DEBUG_CRASH_BEFORE_COMMIT);
        mem_event_input e2 = e;
        e2.event_id = "lost";
        mem_append_result r2;
        mem_error err2;
        mem_append(c, &e2, 1, &r2, &err2);
        _exit(1);
    }
    int status = 0;
    waitpid(pid, &status, 0);
    CHECK(WIFEXITED(status) && WEXITSTATUS(status) == 77);
    CHECK(fts_count(path, "zebracorn") == 0);
    CHECK(fts_count(path, NULL) == scalar(path, "SELECT count(*) FROM chunks"));

    /* Failed publication: committed rows are indexed and lexically searchable. */
    db = open_db(path, MEM_DEBUG_FAIL_PUBLISH_ONCE);
    e.event_id = "x2";
    CHECK(mem_append(db, &e, 1, &r, &err) == MEM_ERR_UNAVAILABLE);
    res = search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "zebracorn", NULL, 5, &st);
    CHECK(st == MEM_OK && res && res->count == 1);
    mem_free_results(res);
    mem_close(db);
    /* Restart: index persists with the data. */
    db = open_db(path, 0);
    res = search(db, MEM_SEARCH_LEXICAL, "alpha", NULL, "zebracorn", NULL, 5, &st);
    CHECK(st == MEM_OK && res && res->count == 1 && res->hits[0].chunk_id == r.first_chunk_id);
    mem_free_results(res);
    mem_close(db);
}

/* Schema 1 exactly as shipped (migration 1 is frozen; copied here so the
 * test builds a genuine pre-V0.3 database). */
static const char k_schema_v1[] =
    "CREATE TABLE meta (  key TEXT PRIMARY KEY,  value TEXT NOT NULL) STRICT;CREATE TABLE profiles ( "
    " id TEXT PRIMARY KEY,  dim INTEGER NOT NULL CHECK (dim BETWEEN 1 AND 4096),  provider TEXT NOT N"
    "ULL,  model TEXT NOT NULL,  revision TEXT NOT NULL,  tokenizer TEXT NOT NULL,  normalization TEX"
    "T NOT NULL) STRICT;CREATE TABLE events (  pk INTEGER PRIMARY KEY AUTOINCREMENT,  namespace TEXT "
    "NOT NULL,  event_id TEXT NOT NULL,  conversation_id TEXT NOT NULL,  ordinal INTEGER NOT NULL,  r"
    "ole TEXT NOT NULL,  text BLOB NOT NULL,  created_at_ms INTEGER NOT NULL CHECK (created_at_ms >= "
    "0),  metadata BLOB,  UNIQUE (namespace, event_id)) STRICT;CREATE INDEX events_by_conversation ON"
    " events (namespace, conversation_id, ordinal);CREATE TABLE chunks (  id INTEGER PRIMARY KEY AUTO"
    "INCREMENT,  event_pk INTEGER NOT NULL REFERENCES events (pk) ON DELETE CASCADE,  seq INTEGER NOT"
    " NULL,  byte_start INTEGER NOT NULL,  byte_end INTEGER NOT NULL,  token_count INTEGER NOT NULL, "
    " tokenizer TEXT NOT NULL,  UNIQUE (event_pk, seq),  CHECK (byte_start >= 0 AND byte_end > byte_s"
    "tart),  CHECK (token_count BETWEEN 1 AND 256)) STRICT;CREATE TABLE embeddings (  chunk_id INTEGE"
    "R PRIMARY KEY REFERENCES chunks (id) ON DELETE CASCADE,  profile_id TEXT NOT NULL REFERENCES pro"
    "files (id),  dim INTEGER NOT NULL,  vector BLOB NOT NULL) STRICT;";

/* Copies the data of a current database into a genuine schema-1 file. */
static void make_v1_copy(const char *src, const char *dst) {
    sqlite3 *raw;
    CHECK(sqlite3_open(dst, &raw) == SQLITE_OK);
    char sql[1400];
    char *full = malloc(strlen(k_schema_v1) + 1);
    /* schema first, then the data copy */
    snprintf(sql, sizeof sql,
             "PRAGMA user_version = 1; PRAGMA application_id = %d;"
             "ATTACH '%s' AS s;"
             "INSERT INTO meta SELECT * FROM s.meta;"
             "INSERT INTO profiles SELECT * FROM s.profiles;"
             "INSERT INTO events (pk, namespace, event_id, conversation_id, ordinal, role, text, created_at_ms, metadata) "
             "  SELECT pk, namespace, event_id, conversation_id, ordinal, role, text, created_at_ms, metadata FROM s.events;"
             "INSERT INTO chunks SELECT * FROM s.chunks;"
             "INSERT INTO embeddings SELECT * FROM s.embeddings;"
             "DETACH s;",
             0x4D454D31, src);
    strcpy(full, k_schema_v1);
    char *err = NULL;
    int rc = sqlite3_exec(raw, "PRAGMA journal_mode = WAL;", NULL, NULL, &err);
    if (rc == SQLITE_OK) rc = sqlite3_exec(raw, full, NULL, NULL, &err);
    if (rc == SQLITE_OK) rc = sqlite3_exec(raw, sql, NULL, NULL, &err);
    if (rc != SQLITE_OK) fprintf(stderr, "  v1 copy: %s\n", err ? err : "?");
    CHECK(rc == SQLITE_OK);
    sqlite3_free(err);
    free(full);
    sqlite3_close(raw);
}

/* A schema-1 (V0.2) database is upgraded in place (v2 FTS backfill, v3
 * supersede column) and its lexical results match a natively indexed one. */
static void test_migration(const char *src) {
    char path[512];
    snprintf(path, sizeof path, "%s/v02.db", g_dir);
    make_v1_copy(src, path);
    CHECK(scalar(path, "PRAGMA user_version") == 1);
    CHECK(scalar(path, "SELECT count(*) FROM sqlite_schema WHERE name = 'chunks_fts'") == 0);
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = MEM_BACKEND_CPU};
    mem_db *db = NULL;
    mem_error err = {{0}};
    CHECK(mem_open(&o, &db, &err) == MEM_OK);
    if (db == NULL) {
        fprintf(stderr, "  migrate open: %s\n", err.message);
        return;
    }
    CHECK(scalar(path, "PRAGMA user_version") == 3);
    CHECK(scalar(path, "SELECT count(*) FROM pragma_table_info('events') WHERE name = 'superseded_by'") == 1);
    CHECK(fts_count(path, NULL) == scalar(path, "SELECT count(*) FROM chunks"));
    CHECK(fts_count(path, NULL) == 2 * EVENTS);
    for (int n = 0; n < NS; n++) {
        mem_results *a = search(db, MEM_SEARCH_LEXICAL, k_ns[n], NULL, "postgres heron", NULL, 20, NULL);
        mem_db *orig = NULL;
        mem_open_options oo = {.struct_size = sizeof oo, .path = src, .backend = MEM_BACKEND_CPU};
        mem_open(&oo, &orig, &err);
        mem_results *b = search(orig, MEM_SEARCH_LEXICAL, k_ns[n], NULL, "postgres heron", NULL, 20, NULL);
        CHECK(a && b && a->count == b->count && a->count > 0);
        for (uint32_t i = 0; a && b && i < a->count && i < b->count; i++) {
            CHECK(a->hits[i].chunk_id == b->hits[i].chunk_id);
            CHECK(fabsf(a->hits[i].score - b->hits[i].score) < 1e-5f);
        }
        mem_free_results(a);
        mem_free_results(b);
        mem_close(orig);
    }
    mem_close(db);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-lex-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    char path[512];
    snprintf(path, sizeof path, "%s/lex.db", g_dir);
    mem_db *db = open_db(path, 0);
    CHECK(db != NULL);
    if (db == NULL) return 1;
    populate(db, 1234);
    test_lexical_vs_reference(path, db);
    test_hybrid_is_rrf(db);
    test_injection_and_validation(db);
    mem_close(db);
    test_migration(path);
    test_consistency();
    printf("lexical: %d checks, %d failures\n", g_checks, g_failures);
    if (g_failures == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return g_failures == 0 ? 0 : 1;
}
