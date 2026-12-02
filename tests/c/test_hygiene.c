/* Hygiene tests (ABI 8): exact-duplicate detection, per-writer quotas checked
 * inside the append transaction (all-or-nothing, concurrent writers cannot
 * overshoot), and expiry removed by mem_delete_expired through the normal
 * delete path (gone from dense, lexical and hybrid search; survives restart; schema-3 databases migrate). */
#include <pthread.h>
#include <stdatomic.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "sqlite3.h"

#include "memory.h"

/* Positional ev{} literals leave trailing fields (expiry, supersedes) zero. */
#pragma GCC diagnostic ignored "-Wmissing-field-initializers"

static atomic_int g_failures, g_checks;
#define CHECK(cond)                                                                        \
    do {                                                                                   \
        atomic_fetch_add(&g_checks, 1);                                                    \
        if (!(cond)) {                                                                     \
            fprintf(stderr, "  FAIL %s:%d: %s\n", __FILE__, __LINE__, #cond);              \
            atomic_fetch_add(&g_failures, 1);                                              \
        }                                                                                  \
    } while (0)

enum { DIM = 8 };
static char g_dir[256];
static const int64_t DAY = 86400000LL;
static const int64_t T0 = 1767225600000LL; /* 2026-01-01T00:00:00Z */

static mem_db *open_db(const char *path) {
    mem_profile p = {.id = "hyg", .dim = DIM, .provider = "synthetic", .model = "m",
                     .revision = "1", .tokenizer = "t", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = MEM_BACKEND_CPU,
                          .profile = &p};
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (mem_open(&o, &db, &err) != MEM_OK) fprintf(stderr, "  open: %s\n", err.message);
    return db;
}

typedef struct ev {
    const char *ns, *id, *role, *text;
    int ax;
    int64_t expires;
    const char *const *sups;
    uint32_t nsup;
} ev;

static mem_status put_many(mem_db *db, const ev *in, uint32_t n, const mem_append_options *o,
                           mem_append_result *r, mem_error *err) {
    mem_chunk_input ch[64];
    mem_event_input e[64];
    float g_vecs[64][DIM];
    for (uint32_t i = 0; i < n; i++) {
        memset(g_vecs[i], 0, sizeof g_vecs[i]);
        g_vecs[i][in[i].ax % DIM] = 1.0f;
        ch[i] = (mem_chunk_input){.byte_start = 0, .byte_end = (uint32_t)strlen(in[i].text),
                                  .token_count = 3, .vector = g_vecs[i]};
        e[i] = (mem_event_input){.namespace_ = in[i].ns, .event_id = in[i].id,
                                 .conversation_id = "c", .ordinal = i,
                                 .role = in[i].role ? in[i].role : "user",
                                 .text = (const uint8_t *)in[i].text,
                                 .text_len = strlen(in[i].text), .created_at_ms = 1,
                                 .tokenizer = "t", .profile_id = "hyg", .chunks = &ch[i],
                                 .chunk_count = 1, .supersedes = in[i].sups,
                                 .supersedes_count = in[i].nsup, .expires_at_ms = in[i].expires};
    }
    return mem_append_ex(db, e, n, o, r, err);
}

static mem_status put(mem_db *db, ev in, const mem_append_options *o, mem_append_result *r) {
    mem_error err = {{0}};
    mem_status st = put_many(db, &in, 1, o, r, &err);
    if (st != MEM_OK && st != MEM_ERR_RESOURCE) fprintf(stderr, "  put %s: %s\n", in.id, err.message);
    return st;
}

static bool found(mem_db *db, mem_search_mode mode, const char *ns, const char *id,
                  const char *text, int ax) {
    float v[DIM] = {0};
    v[ax % DIM] = 1.0f;
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = ns, .query = v, .dim = DIM,
                              .top_k = 20, .mode = mode, .query_text = text};
    mem_results *r = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &req, &r, &err) != MEM_OK) {
        fprintf(stderr, "  search: %s\n", err.message);
        return false;
    }
    bool hit = false;
    for (uint32_t i = 0; i < r->count; i++) hit |= strcmp(r->hits[i].event_id, id) == 0;
    mem_free_results(r);
    return hit;
}

static bool found_any(mem_db *db, const char *ns, const char *id, const char *text, int ax) {
    return found(db, MEM_SEARCH_DENSE, ns, id, text, ax) ||
           found(db, MEM_SEARCH_LEXICAL, ns, id, text, ax) ||
           found(db, MEM_SEARCH_HYBRID, ns, id, text, ax);
}

static bool found_all(mem_db *db, const char *ns, const char *id, const char *text, int ax) {
    return found(db, MEM_SEARCH_DENSE, ns, id, text, ax) &&
           found(db, MEM_SEARCH_LEXICAL, ns, id, text, ax) &&
           found(db, MEM_SEARCH_HYBRID, ns, id, text, ax);
}

static void test_dedupe(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/dedupe.db", g_dir);
    mem_db *db = open_db(path);
    mem_append_options o = {.struct_size = sizeof o, .dedupe = true, .now_ms = T0};
    mem_append_result r;
    CHECK(put(db, (ev){"ns", "a", "alice", "The deploy key rotates monthly", 0}, &o, &r) == MEM_OK);
    CHECK(!r.duplicate);
    int64_t pk = r.event_pk;

    /* Same namespace, role and text under a new id: not stored, points at "a". */
    CHECK(put(db, (ev){"ns", "b", "alice", "The deploy key rotates monthly", 1}, &o, &r) == MEM_OK);
    CHECK(r.duplicate && !r.replayed && r.event_pk == pk && r.chunk_count == 1 &&
          strcmp(r.duplicate_of, "a") == 0);
    CHECK(!found_any(db, "ns", "b", "deploy key", 1));
    mem_stats_out s = {.struct_size = sizeof s};
    mem_error err = {{0}};
    CHECK(mem_stats(db, &s, &err) == MEM_OK && s.events == 1 && s.chunks == 1);

    /* Different role, namespace, a one-byte difference, or dedupe off: stored. */
    CHECK(put(db, (ev){"ns", "c", "bob", "The deploy key rotates monthly", 2}, &o, &r) == MEM_OK &&
          !r.duplicate);
    CHECK(put(db, (ev){"ns2", "d", "alice", "The deploy key rotates monthly", 2}, &o, &r) == MEM_OK &&
          !r.duplicate);
    CHECK(put(db, (ev){"ns", "e", "alice", "The deploy key rotates monthly.", 2}, &o, &r) == MEM_OK &&
          !r.duplicate);
    CHECK(put(db, (ev){"ns", "f", "alice", "The deploy key rotates monthly", 3}, NULL, &r) == MEM_OK &&
          !r.duplicate);

    /* Replay of an existing id is still a replay, not a duplicate. */
    CHECK(put(db, (ev){"ns", "a", "alice", "The deploy key rotates monthly", 0}, &o, &r) == MEM_OK);
    CHECK(r.replayed && !r.duplicate);

    /* Within one batch the second copy is the duplicate of the first. */
    ev batch[] = {{"ns", "g1", "carol", "batch text", 4}, {"ns", "g2", "carol", "batch text", 5}};
    mem_append_result rr[2];
    CHECK(put_many(db, batch, 2, &o, rr, &err) == MEM_OK);
    CHECK(!rr[0].duplicate && rr[1].duplicate && strcmp(rr[1].duplicate_of, "g1") == 0);

    /* A superseded or expired event is not a duplicate target; an event with
     * supersedes is never deduplicated. */
    const char *sup[] = {"g1"};
    CHECK(put(db, (ev){"ns", "g3", "carol", "batch text", 6, 0, sup, 1}, &o, &r) == MEM_OK &&
          !r.duplicate);
    CHECK(put(db, (ev){"ns", "h1", "dan", "short lived", 6, T0 + 10}, &o, &r) == MEM_OK);
    mem_append_options later = o;
    later.now_ms = T0 + 10;
    CHECK(put(db, (ev){"ns", "h2", "dan", "short lived", 6}, &later, &r) == MEM_OK && !r.duplicate);
    /* g3 supersedes g1 and is live: a fresh copy dedupes to g3. */
    CHECK(put(db, (ev){"ns", "g4", "carol", "batch text", 7}, &o, &r) == MEM_OK && r.duplicate &&
          strcmp(r.duplicate_of, "g3") == 0);
    mem_close(db);
}

static void test_quotas(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/quota.db", g_dir);
    mem_db *db = open_db(path);
    mem_append_result r;
    mem_error err = {{0}};
    mem_append_options bad = {.struct_size = sizeof bad, .max_events = 1};
    CHECK(put_many(db, &(ev){"ns", "x", NULL, "x", 0}, 1, &bad, &r, &err) == MEM_ERR_INVALID);
    bad.writer = ""; /* empty id is invalid */
    CHECK(put_many(db, &(ev){"ns", "x", NULL, "x", 0}, 1, &bad, &r, &err) == MEM_ERR_INVALID);
    mem_append_options small = {.struct_size = 8};
    CHECK(put_many(db, &(ev){"ns", "x", NULL, "x", 0}, 1, &small, &r, &err) == MEM_ERR_INVALID);

    mem_append_options o = {.struct_size = sizeof o, .writer = "alice", .now_ms = T0 + 1000,
                            .max_events = 3, .max_bytes_per_day = 20};
    CHECK(put(db, (ev){"ns", "a1", NULL, "0123456789", 0}, &o, &r) == MEM_OK); /* 10 bytes */
    uint64_t n = 0, b = 0;
    CHECK(mem_writer_usage(db, "alice", T0 + 2000, &n, &b, &err) == MEM_OK && n == 1 && b == 10);

    /* A batch that would cross the byte budget stores nothing. */
    ev two[] = {{"ns", "a2", NULL, "01234", 1}, {"ns", "a3", NULL, "0123456789", 2}};
    mem_append_result rr[2];
    CHECK(put_many(db, two, 2, &o, rr, &err) == MEM_ERR_RESOURCE);
    CHECK(strstr(err.message, "quota") != NULL);
    CHECK(mem_writer_usage(db, "alice", T0 + 2000, &n, &b, &err) == MEM_OK && n == 1 && b == 10);
    CHECK(!found_any(db, "ns", "a2", "01234", 1));

    /* Exactly at the byte limit is allowed. Replays cost nothing. */
    CHECK(put(db, (ev){"ns", "a2", NULL, "0123456789", 1}, &o, &r) == MEM_OK);
    CHECK(put(db, (ev){"ns", "a2", NULL, "0123456789", 1}, &o, &r) == MEM_OK && r.replayed);
    CHECK(put(db, (ev){"ns", "a3", NULL, "z", 2}, &o, &r) == MEM_ERR_RESOURCE);

    /* Other writers, and writes without a writer, are unaffected. */
    mem_append_options bob = o;
    bob.writer = "bob";
    CHECK(put(db, (ev){"ns", "b1", NULL, "bob text", 3}, &bob, &r) == MEM_OK);
    CHECK(put(db, (ev){"ns", "n1", NULL, "anonymous text that is long", 3}, NULL, &r) == MEM_OK);

    /* Next UTC day: bytes reset; event count is the limit now. Deleting does
     * not refund bytes but does free an event slot. */
    mem_append_options d2 = o;
    d2.now_ms = T0 + DAY + 5;
    CHECK(mem_writer_usage(db, "alice", d2.now_ms, &n, &b, &err) == MEM_OK && n == 2 && b == 0);
    CHECK(put(db, (ev){"ns", "a3", NULL, "abc", 2}, &d2, &r) == MEM_OK);
    CHECK(put(db, (ev){"ns", "a4", NULL, "abc", 4}, &d2, &r) == MEM_ERR_RESOURCE);
    CHECK(mem_delete(db, "ns", "a1", &err) == MEM_OK);
    CHECK(put(db, (ev){"ns", "a4", NULL, "abc", 4}, &d2, &r) == MEM_OK);
    CHECK(mem_writer_usage(db, "alice", d2.now_ms, &n, &b, &err) == MEM_OK && n == 3 && b == 6);
    mem_close(db);

    /* Usage survives restart. */
    db = open_db(path);
    CHECK(mem_writer_usage(db, "alice", d2.now_ms, &n, &b, &err) == MEM_OK && n == 3 && b == 6);
    mem_close(db);
}

typedef struct racer {
    mem_db *db;
    int id;
    int ok;
} racer;

static void *race(void *arg) {
    racer *rc = arg;
    mem_append_options o = {.struct_size = sizeof o, .writer = "shared", .now_ms = T0,
                            .max_events = 25};
    for (int i = 0; i < 20; i++) {
        char id[32];
        snprintf(id, sizeof id, "t%d-%d", rc->id, i);
        mem_append_result r;
        if (put(rc->db, (ev){"ns", id, NULL, "racing", i}, &o, &r) == MEM_OK) rc->ok++;
    }
    return NULL;
}

static void test_quota_race(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/race.db", g_dir);
    mem_db *db = open_db(path);
    pthread_t th[4];
    racer rs[4];
    for (int i = 0; i < 4; i++) {
        rs[i] = (racer){db, i, 0};
        pthread_create(&th[i], NULL, race, &rs[i]);
    }
    int ok = 0;
    for (int i = 0; i < 4; i++) {
        pthread_join(th[i], NULL);
        ok += rs[i].ok;
    }
    uint64_t n = 0, b = 0;
    mem_error err = {{0}};
    CHECK(ok == 25);
    CHECK(mem_writer_usage(db, "shared", T0, &n, &b, &err) == MEM_OK && n == 25);
    mem_close(db);
}

static void test_expiry(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/ttl.db", g_dir);
    mem_db *db = open_db(path);
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(put_many(db, &(ev){"ns", "neg", NULL, "x", 0, -5}, 1, NULL, &r, &err) == MEM_ERR_INVALID);
    CHECK(put(db, (ev){"ns", "soon", NULL, "ephemeral walrus note", 0, T0 + 100}, NULL, &r) == MEM_OK);
    CHECK(put(db, (ev){"ns", "later", NULL, "durable walrus fact", 1, T0 + 5000}, NULL, &r) == MEM_OK);
    CHECK(put(db, (ev){"ns", "never", NULL, "permanent walrus record", 2}, NULL, &r) == MEM_OK);
    const char *sup[] = {"never"};
    CHECK(put(db, (ev){"ns", "temp-fix", NULL, "temporary walrus override", 3, T0 + 200, sup, 1}, NULL,
              &r) == MEM_OK);
    CHECK(found_all(db, "ns", "soon", "ephemeral walrus", 0));

    uint64_t del = 9;
    int64_t next = 0;
    CHECK(mem_delete_expired(db, T0 + 99, 0, &del, &next, &err) == MEM_OK && del == 0 &&
          next == T0 + 100);
    CHECK(mem_delete_expired(db, T0 + 100, 0, &del, &next, &err) == MEM_OK && del == 1 &&
          next == T0 + 200);
    CHECK(!found_any(db, "ns", "soon", "ephemeral walrus", 0));
    CHECK(found_all(db, "ns", "later", "durable walrus", 1));

    /* Restart, then expire the rest; an expired superseding event
     * makes the one it replaced visible again (normal delete semantics). */
    mem_close(db);
    db = open_db(path);
    CHECK(!found_any(db, "ns", "soon", "ephemeral walrus", 0));
    CHECK(!found_any(db, "ns", "never", "permanent walrus", 2));
    CHECK(mem_delete_expired(db, T0 + 10000, 1, &del, &next, &err) == MEM_OK && del == 1 &&
          next == T0 + 5000);
    CHECK(mem_delete_expired(db, T0 + 10000, 0, &del, &next, &err) == MEM_OK && del == 1 && next == 0);
    CHECK(!found_any(db, "ns", "later", "durable walrus", 1));
    CHECK(!found_any(db, "ns", "temp-fix", "temporary walrus", 3));
    CHECK(found_all(db, "ns", "never", "permanent walrus", 2));
    mem_stats_out s = {.struct_size = sizeof s};
    CHECK(mem_stats(db, &s, &err) == MEM_OK && s.events == 1);
    CHECK(mem_delete_expired(db, 0, 0, &del, &next, &err) == MEM_OK && del == 0 && next == 0);
    mem_close(db);
}

/* A database at schema 3 (V0.3 phase 2) migrates to 4 and keeps its data. */
static void test_migration(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/mig.db", g_dir);
    mem_db *db = open_db(path);
    mem_append_result r;
    CHECK(put(db, (ev){"ns", "old", NULL, "pre-migration otter", 0}, NULL, &r) == MEM_OK);
    mem_close(db);
    sqlite3 *raw = NULL;
    CHECK(sqlite3_open(path, &raw) == SQLITE_OK);
    CHECK(sqlite3_exec(raw,
                       "DROP TABLE writer_usage; DROP INDEX events_expiry; "
                       "DROP INDEX events_by_writer; DROP INDEX events_dedupe; "
                       "ALTER TABLE events DROP COLUMN expires_at_ms; "
                       "ALTER TABLE events DROP COLUMN writer; PRAGMA user_version = 3;",
                       NULL, NULL, NULL) == SQLITE_OK);
    sqlite3_close(raw);
    db = open_db(path);
    CHECK(db != NULL);
    CHECK(found_all(db, "ns", "old", "otter", 0));
    mem_append_options o = {.struct_size = sizeof o, .writer = "w", .dedupe = true,
                            .max_events = 10};
    CHECK(put(db, (ev){"ns", "new", NULL, "pre-migration otter", 1}, &o, &r) == MEM_OK &&
          r.duplicate && strcmp(r.duplicate_of, "old") == 0);
    mem_close(db);
    CHECK(sqlite3_open(path, &raw) == SQLITE_OK);
    sqlite3_stmt *q = NULL;
    CHECK(sqlite3_prepare_v2(raw, "PRAGMA user_version", -1, &q, NULL) == SQLITE_OK &&
          sqlite3_step(q) == SQLITE_ROW && sqlite3_column_int(q, 0) == 4);
    sqlite3_finalize(q);
    sqlite3_close(raw);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-hyg-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    test_dedupe();
    test_quotas();
    test_quota_race();
    test_expiry();
    test_migration();
    printf("hygiene: %d checks, %d failures\n", atomic_load(&g_checks), atomic_load(&g_failures));
    if (atomic_load(&g_failures) == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return atomic_load(&g_failures) == 0 ? 0 : 1;
}
