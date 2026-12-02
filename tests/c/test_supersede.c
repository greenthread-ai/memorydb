/* Supersede tests: newer events hide the events they replace from search
 * (dense, lexical, hybrid) unless include_superseded is set; the chain is
 * visible on hits; the state survives replay, restart, compaction, failed
 * publication and concurrent batched searches; deleting the newer event
 * makes the older one visible again. */
#include <math.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stddef.h>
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

enum { DIM = 8 };
static char g_dir[256];

static mem_db *open_db(const char *path, mem_backend_kind kind, uint32_t flags) {
    mem_profile p = {.id = "sup", .dim = DIM, .provider = "synthetic", .model = "m",
                     .revision = "1", .tokenizer = "t", .normalization = "l2-fp32"};
    mem_open_options o = {.struct_size = sizeof o, .path = path, .backend = kind, .profile = &p,
                          .debug_flags = flags};
    mem_db *db = NULL;
    mem_error err = {{0}};
    if (mem_open(&o, &db, &err) != MEM_OK) fprintf(stderr, "  open: %s\n", err.message);
    return db;
}

static void axis(int i, float *v) {
    memset(v, 0, sizeof(float) * DIM);
    v[i % DIM] = 1.0f;
}

/* Appends one single-chunk event; vector = unit axis `ax`. */
static mem_status put(mem_db *db, const char *ns, const char *conv, const char *id, const char *text,
                      int ax, const char *const *sups, uint32_t nsup, mem_append_result *r,
                      mem_error *err) {
    float v[DIM];
    axis(ax, v);
    mem_chunk_input ch = {.byte_start = 0, .byte_end = (uint32_t)strlen(text), .token_count = 3,
                          .vector = v};
    mem_event_input e = {.namespace_ = ns, .event_id = id, .conversation_id = conv, .ordinal = 1,
                         .role = "user", .text = (const uint8_t *)text, .text_len = strlen(text),
                         .created_at_ms = 1, .tokenizer = "t", .profile_id = "sup", .chunks = &ch,
                         .chunk_count = 1, .supersedes = sups, .supersedes_count = nsup};
    return mem_append(db, &e, 1, r, err);
}

static mem_results *find(mem_db *db, mem_search_mode mode, const char *ns, const char *text, int ax,
                         bool include, uint32_t k) {
    float v[DIM];
    axis(ax, v);
    mem_search_request req = {.struct_size = sizeof req, .namespace_ = ns, .query = v, .dim = DIM,
                              .top_k = k, .mode = mode, .query_text = text,
                              .include_superseded = include};
    mem_results *r = NULL;
    mem_error err = {{0}};
    if (mem_search(db, &req, &r, &err) != MEM_OK) fprintf(stderr, "  search: %s\n", err.message);
    return r;
}

/* Does the result contain event_id, and what is its superseded_by? */
static bool has(const mem_results *r, const char *id, const char **sup_by) {
    for (uint32_t i = 0; r && i < r->count; i++) {
        if (strcmp(r->hits[i].event_id, id) == 0) {
            if (sup_by) *sup_by = r->hits[i].superseded_by;
            return true;
        }
    }
    return false;
}

static void expect_hidden(mem_db *db, const char *ns, const char *id, const char *text, int ax,
                          const char *by) {
    const mem_search_mode modes[] = {MEM_SEARCH_DENSE, MEM_SEARCH_LEXICAL, MEM_SEARCH_HYBRID};
    for (int m = 0; m < 3; m++) {
        mem_results *r = find(db, modes[m], ns, text, ax, false, 20);
        CHECK(r != NULL && !has(r, id, NULL));
        mem_free_results(r);
        r = find(db, modes[m], ns, text, ax, true, 20);
        const char *sb = NULL;
        CHECK(r != NULL && has(r, id, &sb) && sb != NULL && strcmp(sb, by) == 0);
        mem_free_results(r);
    }
}

static void expect_visible(mem_db *db, const char *ns, const char *id, const char *text, int ax) {
    const mem_search_mode modes[] = {MEM_SEARCH_DENSE, MEM_SEARCH_LEXICAL, MEM_SEARCH_HYBRID};
    for (int m = 0; m < 3; m++) {
        mem_results *r = find(db, modes[m], ns, text, ax, false, 20);
        const char *sb = "x";
        CHECK(r != NULL && has(r, id, &sb) && sb == NULL);
        mem_free_results(r);
    }
}

static void test_basic(mem_backend_kind kind, const char *name) {
    char path[512];
    snprintf(path, sizeof path, "%s/basic-%s.db", g_dir, name);
    mem_db *db = open_db(path, kind, 0);
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(put(db, "ns", "c1", "tea", "Alice prefers green tea", 0, NULL, 0, &r, &err) == MEM_OK);
    CHECK(put(db, "ns", "c1", "other", "Bob likes sushi", 3, NULL, 0, &r, &err) == MEM_OK);
    expect_visible(db, "ns", "tea", "green tea", 0);
    const char *s1[] = {"tea"};
    CHECK(put(db, "ns", "c2", "coffee", "Alice now prefers coffee", 1, s1, 1, &r, &err) == MEM_OK);
    expect_hidden(db, "ns", "tea", "green tea", 0, "coffee");
    expect_visible(db, "ns", "coffee", "coffee", 1);
    expect_visible(db, "ns", "other", "sushi", 3);

    /* Validation: self, unknown, other namespace; batches stay all-or-nothing. */
    const char *self[] = {"x1"};
    CHECK(put(db, "ns", "c1", "x1", "self", 2, self, 1, &r, &err) == MEM_ERR_INVALID);
    const char *unknown[] = {"nope"};
    CHECK(put(db, "ns", "c1", "x2", "unknown target", 2, unknown, 1, &r, &err) == MEM_ERR_NOT_FOUND);
    CHECK(put(db, "elsewhere", "c1", "x3", "cross namespace", 2, s1, 1, &r, &err) == MEM_ERR_NOT_FOUND);
    mem_results *chk = find(db, MEM_SEARCH_LEXICAL, "ns", "unknown target", 2, true, 10);
    CHECK(chk && !has(chk, "x2", NULL)); /* rolled back */
    mem_free_results(chk);

    /* Identical replay is idempotent; a different supersedes list conflicts. */
    CHECK(put(db, "ns", "c2", "coffee", "Alice now prefers coffee", 1, s1, 1, &r, &err) == MEM_OK && r.replayed);
    const char *s2[] = {"other"};
    CHECK(put(db, "ns", "c2", "coffee", "Alice now prefers coffee", 1, s2, 1, &r, &err) == MEM_ERR_CONFLICT);
    expect_visible(db, "ns", "other", "sushi", 3);

    /* Chain: espresso supersedes coffee; tea stays superseded by coffee. */
    const char *s3[] = {"coffee"};
    CHECK(put(db, "ns", "c3", "espresso", "Alice switched to espresso", 4, s3, 1, &r, &err) == MEM_OK);
    expect_hidden(db, "ns", "coffee", "coffee", 1, "espresso");
    expect_hidden(db, "ns", "tea", "green tea", 0, "coffee");

    /* Restart: rebuilt from SQLite with the same hidden set. */
    mem_close(db);
    db = open_db(path, kind, 0);
    expect_hidden(db, "ns", "coffee", "coffee", 1, "espresso");
    expect_hidden(db, "ns", "tea", "green tea", 0, "coffee");

    /* Deleting the newer event un-supersedes the older one. */
    CHECK(mem_delete(db, "ns", "espresso", &err) == MEM_OK);
    expect_visible(db, "ns", "coffee", "coffee", 1);
    expect_hidden(db, "ns", "tea", "green tea", 0, "coffee");
    mem_close(db);
    db = open_db(path, kind, 0);
    expect_visible(db, "ns", "coffee", "coffee", 1);

    /* Superseding inside one batch (target earlier in the same batch). */
    float va[DIM], vb[DIM];
    axis(5, va);
    axis(6, vb);
    mem_chunk_input ca = {.byte_start = 0, .byte_end = 9, .token_count = 2, .vector = va};
    mem_chunk_input cb = {.byte_start = 0, .byte_end = 9, .token_count = 2, .vector = vb};
    const char *sb[] = {"b-old"};
    mem_event_input evs[2] = {
        {.namespace_ = "ns", .event_id = "b-old", .conversation_id = "c9", .role = "user",
         .text = (const uint8_t *)"old plans", .text_len = 9, .created_at_ms = 1, .tokenizer = "t",
         .profile_id = "sup", .chunks = &ca, .chunk_count = 1},
        {.namespace_ = "ns", .event_id = "b-new", .conversation_id = "c9", .role = "user",
         .text = (const uint8_t *)"new plans", .text_len = 9, .created_at_ms = 1, .tokenizer = "t",
         .profile_id = "sup", .chunks = &cb, .chunk_count = 1, .supersedes = sb, .supersedes_count = 1}};
    mem_append_result rs[2];
    CHECK(mem_append(db, evs, 2, rs, &err) == MEM_OK);
    expect_hidden(db, "ns", "b-old", "old plans", 5, "b-new");
    mem_close(db);
}

/* Superseded flags survive compaction (delta full) and failed publication. */
static void test_compaction_and_publish_failure(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/compact.db", g_dir);
    mem_db *db = open_db(path, MEM_BACKEND_CPU, 0);
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(put(db, "ns", "c", "old", "the old fact zebra", 0, NULL, 0, &r, &err) == MEM_OK);
    const char *s[] = {"old"};
    CHECK(put(db, "ns", "c", "new", "the new fact zebra", 1, s, 1, &r, &err) == MEM_OK);
    /* Fill past the 4096-row delta capacity to force compaction. */
    enum { N = 5000 };
    static mem_event_input evs[N];
    static mem_chunk_input chs[N];
    static float vecs[N][DIM];
    static char ids[N][16];
    static mem_append_result rs[N];
    for (int i = 0; i < N; i++) {
        axis(2 + i % 6, vecs[i]);
        vecs[i][7] += 0.001f * (float)i;
        snprintf(ids[i], sizeof ids[i], "f%d", i);
        chs[i] = (mem_chunk_input){.byte_start = 0, .byte_end = 6, .token_count = 1, .vector = vecs[i]};
        evs[i] = (mem_event_input){.namespace_ = "ns", .event_id = ids[i], .conversation_id = "fill",
                                   .role = "user", .text = (const uint8_t *)"filler", .text_len = 6,
                                   .created_at_ms = 1, .tokenizer = "t", .profile_id = "sup",
                                   .chunks = &chs[i], .chunk_count = 1};
    }
    for (int i = 0; i < N; i += 500) CHECK(mem_append(db, &evs[i], 500, &rs[i], &err) == MEM_OK);
    mem_stats_out st = {.struct_size = sizeof st};
    mem_stats(db, &st, &err);
    CHECK(st.compactions >= 1);
    expect_hidden(db, "ns", "old", "zebra", 0, "new");
    mem_close(db);

    /* Failed publication of a superseding append: index dirty, rebuild hides. */
    db = open_db(path, MEM_BACKEND_CPU, MEM_DEBUG_FAIL_PUBLISH_ONCE);
    const char *s2[] = {"new"};
    CHECK(put(db, "ns", "c", "newer", "the newer fact zebra", 3, s2, 1, &r, &err) == MEM_ERR_UNAVAILABLE);
    expect_hidden(db, "ns", "new", "zebra", 1, "newer");
    mem_close(db);
}

/* Concurrent searches with mixed include_superseded share batches: each
 * member must apply its own filter. */
typedef struct bp {
    mem_db *db;
    int id;
    int bad;
} bp;

static void *mixed(void *arg) {
    bp *b = arg;
    for (int i = 0; i < 200; i++) {
        bool inc = (i + b->id) % 2 == 0;
        mem_results *r = find(b->db, MEM_SEARCH_DENSE, "ns", NULL, 0, inc, 5);
        if (r == NULL || has(r, "old", NULL) != inc) b->bad++;
        mem_free_results(r);
    }
    return NULL;
}

static void test_concurrent_mixed(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/mixed.db", g_dir);
    mem_db *db = open_db(path, MEM_BACKEND_CPU, 0);
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(put(db, "ns", "c", "old", "old", 0, NULL, 0, &r, &err) == MEM_OK);
    const char *s[] = {"old"};
    CHECK(put(db, "ns", "c", "new", "new", 1, s, 1, &r, &err) == MEM_OK);
    for (int i = 0; i < 20000; i += 1000) { /* enough rows that scans overlap and batch */
        static mem_event_input evs[1000];
        static mem_chunk_input chs[1000];
        static float vecs[1000][DIM];
        static char ids[1000][16];
        static mem_append_result rs[1000];
        for (int j = 0; j < 1000; j++) {
            axis(2 + j % 6, vecs[j]);
            snprintf(ids[j], sizeof ids[j], "p%d", i + j);
            chs[j] = (mem_chunk_input){.byte_start = 0, .byte_end = 3, .token_count = 1, .vector = vecs[j]};
            evs[j] = (mem_event_input){.namespace_ = "ns", .event_id = ids[j], .conversation_id = "pad",
                                       .role = "user", .text = (const uint8_t *)"pad", .text_len = 3,
                                       .created_at_ms = 1, .tokenizer = "t", .profile_id = "sup",
                                       .chunks = &chs[j], .chunk_count = 1};
        }
        CHECK(mem_append(db, evs, 1000, rs, &err) == MEM_OK);
    }
    pthread_t th[8];
    bp args[8];
    for (int t = 0; t < 8; t++) {
        args[t] = (bp){.db = db, .id = t};
        pthread_create(&th[t], NULL, mixed, &args[t]);
    }
    int bad = 0;
    for (int t = 0; t < 8; t++) {
        pthread_join(th[t], NULL);
        bad += args[t].bad;
    }
    mem_stats_out st = {.struct_size = sizeof st};
    mem_stats(db, &st, &err);
    printf("  mixed filters: 1600 concurrent searches, %llu batched, %d wrong\n",
           (unsigned long long)st.batched_queries, bad);
    CHECK(bad == 0);
    mem_close(db);
}

/* Conversation window: neighbours by (ordinal, insertion order) in the same
 * namespace and conversation only; superseded neighbours skipped unless
 * requested; exact text bytes. */
static void put_ord(mem_db *db, const char *ns, const char *conv, const char *id, int64_t ord,
                    const char *text, const char *const *sups, uint32_t nsup) {
    float v[DIM];
    axis((int)ord, v);
    mem_chunk_input ch = {.byte_start = 0, .byte_end = (uint32_t)strlen(text), .token_count = 1, .vector = v};
    mem_event_input e = {.namespace_ = ns, .event_id = id, .conversation_id = conv, .ordinal = ord,
                         .role = ord % 2 ? "user" : "assistant", .text = (const uint8_t *)text,
                         .text_len = strlen(text), .created_at_ms = 1000 + ord, .tokenizer = "t",
                         .profile_id = "sup", .chunks = &ch, .chunk_count = 1, .supersedes = sups,
                         .supersedes_count = nsup};
    mem_append_result r;
    mem_error err = {{0}};
    CHECK(mem_append(db, &e, 1, &r, &err) == MEM_OK);
}

static void test_window(void) {
    char path[512];
    snprintf(path, sizeof path, "%s/window.db", g_dir);
    mem_db *db = open_db(path, MEM_BACKEND_CPU, 0);
    char id[16], text[32];
    for (int o = 1; o <= 6; o++) {
        snprintf(id, sizeof id, "t%d", o);
        snprintf(text, sizeof text, "turn %d caf\xc3\xa9", o);
        put_ord(db, "ns", "conv", id, o, text, NULL, 0);
    }
    put_ord(db, "ns", "other", "o1", 3, "other conversation", NULL, 0);
    put_ord(db, "ns2", "conv", "x1", 2, "other namespace", NULL, 0);
    mem_context *c = NULL;
    mem_error err = {{0}};
    mem_status wst = mem_conversation_window(db, "ns", "t3", 2, 2, false, &c, &err);
    if (wst != MEM_OK) fprintf(stderr, "  window: %s %s\n", mem_status_name(wst), err.message);
    CHECK(wst == MEM_OK);
    static const char *const want[] = {"t1", "t2", "t4", "t5"};
    static const int pos[] = {-2, -1, 1, 2};
    CHECK(c && c->count == 4);
    for (uint32_t i = 0; c && i < c->count && i < 4; i++) {
        CHECK(strcmp(c->events[i].event_id, want[i]) == 0 && c->events[i].position == pos[i]);
        snprintf(text, sizeof text, "turn %lld caf\xc3\xa9", (long long)c->events[i].ordinal);
        CHECK(c->events[i].text_len == strlen(text) && memcmp(c->events[i].text, text, strlen(text)) == 0);
        CHECK(c->events[i].created_at_ms == 1000 + c->events[i].ordinal && c->events[i].superseded_by == NULL);
    }
    mem_free_context(c);
    /* Edges: first and last turns; asymmetric windows. */
    CHECK(mem_conversation_window(db, "ns", "t1", 3, 1, false, &c, &err) == MEM_OK && c->count == 1 &&
          strcmp(c->events[0].event_id, "t2") == 0);
    mem_free_context(c);
    CHECK(mem_conversation_window(db, "ns", "t6", 10, 10, false, &c, &err) == MEM_OK && c->count == 5 &&
          c->events[0].position == -5 && strcmp(c->events[4].event_id, "t5") == 0);
    mem_free_context(c);
    CHECK(mem_conversation_window(db, "ns", "t3", 0, 0, false, &c, &err) == MEM_OK && c->count == 0);
    mem_free_context(c);
    /* Superseded neighbour: t5 supersedes t2 -> skipped unless requested. */
    const char *s2[] = {"t2"};
    put_ord(db, "ns", "conv", "t7", 7, "turn 7 replaces 2", s2, 1);
    CHECK(mem_conversation_window(db, "ns", "t3", 2, 0, false, &c, &err) == MEM_OK && c->count == 1 &&
          strcmp(c->events[0].event_id, "t1") == 0);
    mem_free_context(c);
    CHECK(mem_conversation_window(db, "ns", "t3", 2, 0, true, &c, &err) == MEM_OK && c->count == 2 &&
          strcmp(c->events[1].event_id, "t2") == 0 && c->events[1].superseded_by != NULL &&
          strcmp(c->events[1].superseded_by, "t7") == 0);
    mem_free_context(c);
    /* Equal ordinals (MCP notes all use 0): insertion order breaks ties. */
    put_ord(db, "ns", "notes", "n1", 0, "note one", NULL, 0);
    put_ord(db, "ns", "notes", "n2", 0, "note two", NULL, 0);
    put_ord(db, "ns", "notes", "n3", 0, "note three", NULL, 0);
    CHECK(mem_conversation_window(db, "ns", "n2", 1, 1, false, &c, &err) == MEM_OK && c->count == 2 &&
          strcmp(c->events[0].event_id, "n1") == 0 && strcmp(c->events[1].event_id, "n3") == 0);
    mem_free_context(c);
    /* Errors. */
    CHECK(mem_conversation_window(db, "ns", "missing", 1, 1, false, &c, &err) == MEM_ERR_NOT_FOUND && c == NULL);
    CHECK(mem_conversation_window(db, "ns2", "t3", 1, 1, false, &c, &err) == MEM_ERR_NOT_FOUND);
    CHECK(mem_conversation_window(db, "ns", "t3", MEM_MAX_CONTEXT + 1, 0, false, &c, &err) == MEM_ERR_INVALID);
    CHECK(mem_conversation_window(db, "ns", NULL, 1, 1, false, &c, &err) == MEM_ERR_INVALID);
    mem_close(db);
}

int main(void) {
    snprintf(g_dir, sizeof g_dir, "%s/memdb-sup-XXXXXX", getenv("TMPDIR") ? getenv("TMPDIR") : "/tmp");
    if (mkdtemp(g_dir) == NULL) {
        perror("mkdtemp");
        return 2;
    }
    test_basic(MEM_BACKEND_CPU_REF, "cpu-ref");
    test_basic(MEM_BACKEND_CPU, "cpu");
    char probe[512];
    snprintf(probe, sizeof probe, "%s/probe.db", g_dir);
    mem_db *m = open_db(probe, MEM_BACKEND_METAL, 0);
    if (m != NULL) {
        mem_close(m);
        test_basic(MEM_BACKEND_METAL, "metal");
    }
    test_compaction_and_publish_failure();
    test_concurrent_mixed();
    test_window();
    printf("supersede: %d checks, %d failures\n", atomic_load(&g_checks), atomic_load(&g_failures));
    if (atomic_load(&g_failures) == 0) {
        char cmd[400];
        snprintf(cmd, sizeof cmd, "rm -rf '%s'", g_dir);
        if (system(cmd) != 0) fprintf(stderr, "warning: could not remove %s\n", g_dir);
    }
    return atomic_load(&g_failures) == 0 ? 0 : 1;
}
