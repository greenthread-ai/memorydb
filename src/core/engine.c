#include <errno.h>
#include <stddef.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>

#include "internal.h"

#ifdef MEM_ENABLE_TEST_HOOKS
#define HOOK(db, flag) (((db)->debug_flags & (flag)) != 0)
#else
#define HOOK(db, flag) false
#endif

#ifndef MEM_CPU_LANES
#define MEM_CPU_LANES 2u /* concurrent CPU scans before searches start batching */
#endif

static mem_status batcher_init(mem_batcher *b, uint32_t lanes);
static void batcher_destroy(mem_batcher *b);

/* ------------------------------------------------------------------ open */

static mem_status slot_init(mem_db *db, uint32_t i, const mem_backend_ops *ops, char *msg,
                            size_t msg_len) {
    mem_status st = ops->create(&db->slots[i].state, msg, msg_len);
    if (st != MEM_OK) {
        return st;
    }
    db->slots[i].ops = ops;
    ops->capabilities(db->slots[i].state, &db->slots[i].caps);
    db->nslots = i + 1;
    return MEM_OK;
}

static mem_status select_backend(mem_db *db, const mem_open_options *opts, mem_error *err) {
    char msg[200] = {0};
    mem_status st;
    switch (opts->backend) {
    case MEM_BACKEND_CPU_REF:
        st = slot_init(db, 0, &mem_backend_cpu_ref_ops, msg, sizeof msg);
        snprintf(db->backend_reason, sizeof db->backend_reason, "explicitly selected (cpu-ref)");
        break;
    case MEM_BACKEND_CPU:
        st = slot_init(db, 0, &mem_backend_cpu_opt_ops, msg, sizeof msg);
        snprintf(db->backend_reason, sizeof db->backend_reason,
                 "explicitly selected (optimized cpu)");
        break;
    case MEM_BACKEND_METAL:
#ifdef MEM_HAVE_METAL
        st = slot_init(db, 0, &mem_backend_metal_ops, msg, sizeof msg);
        if (st != MEM_OK) {
            return mem_fail(err, MEM_ERR_UNAVAILABLE, "metal backend requested but unusable: %s",
                            msg);
        }
        snprintf(db->backend_reason, sizeof db->backend_reason, "explicitly selected (metal)");
        break;
#else
        return mem_fail(err, MEM_ERR_UNAVAILABLE,
                        "metal backend requested but not available in this build");
#endif
    case MEM_BACKEND_AUTO: {
        uint64_t min_rows =
            opts->auto_gpu_min_rows ? opts->auto_gpu_min_rows : MEM_DEFAULT_AUTO_GPU_MIN_ROWS;
#ifdef MEM_HAVE_METAL
        st = slot_init(db, 0, &mem_backend_metal_ops, msg, sizeof msg);
        if (st == MEM_OK) {
            st = slot_init(db, 1, &mem_backend_cpu_opt_ops, msg, sizeof msg);
            db->auto_gpu_min_rows = min_rows;
            snprintf(db->backend_reason, sizeof db->backend_reason,
                     "auto: metal for scans >= %llu vectors, %s below",
                     (unsigned long long)min_rows, db->slots[1].caps.name);
            break;
        }
        char why[200];
        snprintf(why, sizeof why, "%s", msg);
        st = slot_init(db, 0, &mem_backend_cpu_opt_ops, msg, sizeof msg);
        snprintf(db->backend_reason, sizeof db->backend_reason,
                 "auto: metal unavailable (%.120s); using optimized cpu", why);
#else
        (void)min_rows;
        st = slot_init(db, 0, &mem_backend_cpu_opt_ops, msg, sizeof msg);
        snprintf(db->backend_reason, sizeof db->backend_reason,
                 "auto: metal not available in this build; using optimized cpu");
#endif
        break;
    }
    default:
        return mem_fail(err, MEM_ERR_INVALID, "unknown backend kind %d", (int)opts->backend);
    }
    if (st != MEM_OK) {
        return mem_fail(err, st, "backend init failed: %s", msg);
    }
    return MEM_OK;
}

/* Lexical candidates: BM25 over the FTS5 index, restricted to one namespace
 * (and optionally one conversation) before ranking. bm25() is lower-is-
 * better; corpus statistics (IDF) are global to the database. */
static const char k_lexical_sql[] =
    "SELECT f.rowid, bm25(chunks_fts) AS s FROM chunks_fts f "
    "JOIN chunks c ON c.id = f.rowid JOIN events e ON e.pk = c.event_pk "
    "WHERE chunks_fts MATCH ?1 AND e.namespace = ?2 AND (?3 IS NULL OR e.conversation_id = ?3) "
    "AND (?5 OR e.superseded_by IS NULL) "
    "ORDER BY s, f.rowid LIMIT ?4";

static const char k_hydrate_sql[] =
    "SELECT e.pk, e.event_id, e.namespace, e.conversation_id, e.role, e.ordinal, "
    "e.created_at_ms, c.byte_start, c.byte_end, "
    "substr(e.text, c.byte_start + 1, c.byte_end - c.byte_start), "
    "(SELECT s.event_id FROM events s WHERE s.pk = e.superseded_by) "
    "FROM chunks c JOIN events e ON e.pk = c.event_pk WHERE c.id = ?";

mem_status mem_open(const mem_open_options *opts, mem_db **out, mem_error *err) {
    if (out == NULL) {
        return mem_fail(err, MEM_ERR_INVALID, "out is NULL");
    }
    *out = NULL;
    if (opts == NULL || opts->struct_size < sizeof(mem_open_options)) {
        return mem_fail(err, MEM_ERR_INVALID, "options missing or struct_size too small");
    }
    if (opts->path == NULL || opts->path[0] == '\0') {
        return mem_fail(err, MEM_ERR_INVALID, "path is required");
    }
    mem_db *db = calloc(1, sizeof *db);
    if (db == NULL) {
        return mem_fail(err, MEM_ERR_RESOURCE, "out of memory");
    }
    if (pthread_mutex_init(&db->mu, NULL) != 0) {
        free(db);
        return mem_fail(err, MEM_ERR_INTERNAL, "mutex init failed");
    }
    if (pthread_mutex_init(&db->rmu, NULL) != 0 || pthread_cond_init(&db->rcv, NULL) != 0) {
        pthread_mutex_destroy(&db->mu);
        free(db);
        return mem_fail(err, MEM_ERR_INTERNAL, "mutex init failed");
    }
    db->batch_max = opts->batch_max == 0 ? MEM_BATCH_MAX
                    : (opts->batch_max > MEM_BATCH_MAX ? MEM_BATCH_MAX : opts->batch_max);
    db->path = strdup(opts->path);
    if (db->path == NULL) {
        mem_close(db);
        return mem_fail(err, MEM_ERR_RESOURCE, "out of memory");
    }
    db->alloc.budget = opts->max_native_bytes ? opts->max_native_bytes
                                              : MEM_DEFAULT_MAX_NATIVE_BYTES;
    db->debug_flags = opts->debug_flags;
    db->dirty = true;

    mem_status st = select_backend(db, opts, err);
    for (uint32_t i = 0; st == MEM_OK && i < db->nslots; i++) {
        /* GPU submissions serialize on the device: one lane, batch the rest.
         * CPU: two concurrent scans before batching kicks in. */
        if (batcher_init(&db->batchers[i], db->slots[i].caps.gpu ? 1u : MEM_CPU_LANES) != MEM_OK) {
            st = mem_fail(err, MEM_ERR_INTERNAL, "batcher init failed");
        } else {
            db->nbatchers++;
        }
    }
    if (st == MEM_OK) {
        st = mem_schema_open(db, opts, err);
    }
    if (st == MEM_OK) {
        st = mem_snapshot_rebuild(db, err);
    }
    if (st != MEM_OK) {
        mem_close(db);
        return st;
    }
    *out = db;
    return MEM_OK;
}

void mem_close(mem_db *db) {
    if (db == NULL) {
        return;
    }
    mem_snapshot_drop(db);
    for (uint32_t i = 0; i < db->nscratch; i++) {
        mem_tfree(&db->alloc, db->scratch[i].buf, db->scratch[i].alloc);
    }
    for (uint32_t i = 0; i < db->nslots; i++) {
        db->slots[i].ops->destroy(db->slots[i].state);
    }
    for (uint32_t i = 0; i < db->nreaders; i++) {
        sqlite3_finalize(db->readers[i].hydrate);
        sqlite3_finalize(db->readers[i].lexical);
        sqlite3_close_v2(db->readers[i].sql);
    }
    sqlite3_close_v2(db->sql);
    for (uint32_t i = 0; i < db->nbatchers; i++) {
        batcher_destroy(&db->batchers[i]);
    }
    pthread_cond_destroy(&db->rcv);
    pthread_mutex_destroy(&db->rmu);
    pthread_mutex_destroy(&db->mu);
    free(db->path);
    free(db);
}

/* ---------------------------------------------------------------- append */

static mem_status validate_event(const mem_db *db, const mem_event_input *e, uint32_t idx,
                                 mem_error *err) {
    if (!mem_id_valid(e->namespace_, MEM_MAX_ID_BYTES))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid namespace", idx);
    if (!mem_id_valid(e->event_id, MEM_MAX_ID_BYTES))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid event_id", idx);
    if (!mem_id_valid(e->conversation_id, MEM_MAX_ID_BYTES))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid conversation_id", idx);
    if (!mem_id_valid(e->role, 64))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid role", idx);
    if (!mem_id_valid(e->tokenizer, MEM_MAX_ID_BYTES))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid tokenizer", idx);
    if (!mem_id_valid(e->profile_id, MEM_MAX_ID_BYTES))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid profile_id", idx);
    if (strcmp(e->profile_id, db->profile.id) != 0)
        return mem_fail(err, MEM_ERR_INVALID,
                        "event %u: profile_id does not match the database profile", idx);
    if (e->created_at_ms < 0)
        return mem_fail(err, MEM_ERR_INVALID, "event %u: created_at_ms must be >= 0", idx);
    if (e->expires_at_ms < 0)
        return mem_fail(err, MEM_ERR_INVALID, "event %u: expires_at_ms must be >= 0", idx);
    if (e->text_len > MEM_MAX_TEXT_BYTES || (e->text == NULL && e->text_len != 0))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid text length", idx);
    if (e->text_len > 0 && !mem_utf8_valid(e->text, e->text_len))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: text is not valid UTF-8", idx);
    if (e->metadata_len > MEM_MAX_METADATA_BYTES || (e->metadata == NULL && e->metadata_len))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid metadata length", idx);
    if (e->metadata_len > 0 && !mem_utf8_valid(e->metadata, e->metadata_len))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: metadata is not valid UTF-8", idx);
    if (e->chunk_count > MEM_MAX_CHUNKS_PER_EVENT || (e->chunks == NULL && e->chunk_count))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid chunk count", idx);
    if (e->supersedes_count > MEM_MAX_SUPERSEDES || (e->supersedes == NULL && e->supersedes_count))
        return mem_fail(err, MEM_ERR_INVALID, "event %u: supersedes must list at most %u event_ids",
                        idx, MEM_MAX_SUPERSEDES);
    for (uint32_t k = 0; k < e->supersedes_count; k++) {
        if (!mem_id_valid(e->supersedes[k], MEM_MAX_ID_BYTES))
            return mem_fail(err, MEM_ERR_INVALID, "event %u: invalid supersedes event_id", idx);
        if (strcmp(e->supersedes[k], e->event_id) == 0)
            return mem_fail(err, MEM_ERR_INVALID, "event %u: an event cannot supersede itself", idx);
    }
    uint32_t prev_end = 0;
    for (uint32_t c = 0; c < e->chunk_count; c++) {
        const mem_chunk_input *ch = &e->chunks[c];
        if (ch->byte_start >= ch->byte_end || ch->byte_end > e->text_len)
            return mem_fail(err, MEM_ERR_INVALID, "event %u chunk %u: bad byte range", idx, c);
        if (ch->byte_start < prev_end)
            return mem_fail(err, MEM_ERR_INVALID,
                            "event %u chunk %u: chunks must be sorted and non-overlapping", idx,
                            c);
        if (!mem_utf8_boundary(e->text, e->text_len, ch->byte_start) ||
            !mem_utf8_boundary(e->text, e->text_len, ch->byte_end))
            return mem_fail(err, MEM_ERR_INVALID,
                            "event %u chunk %u: offsets split a UTF-8 sequence", idx, c);
        if (ch->token_count < 1 || ch->token_count > MEM_MAX_CHUNK_TOKENS)
            return mem_fail(err, MEM_ERR_INVALID, "event %u chunk %u: token_count out of range",
                            idx, c);
        if (ch->vector == NULL)
            return mem_fail(err, MEM_ERR_INVALID, "event %u chunk %u: vector missing", idx, c);
        prev_end = ch->byte_end;
    }
    return MEM_OK;
}

typedef struct stmts {
    sqlite3_stmt *find, *ins_event, *ins_chunk, *ins_emb, *old_chunks, *ins_fts;
} stmts;

static void stmts_free(stmts *s) {
    sqlite3_finalize(s->find);
    sqlite3_finalize(s->ins_event);
    sqlite3_finalize(s->ins_chunk);
    sqlite3_finalize(s->ins_emb);
    sqlite3_finalize(s->old_chunks);
    sqlite3_finalize(s->ins_fts);
}

static bool stmts_prepare(sqlite3 *sql, stmts *s) {
    return sqlite3_prepare_v2(sql,
                              "SELECT pk, conversation_id, ordinal, role, text, created_at_ms, "
                              "metadata FROM events WHERE namespace = ? AND event_id = ?",
                              -1, &s->find, NULL) == SQLITE_OK &&
           sqlite3_prepare_v2(sql,
                              "INSERT INTO events (namespace, event_id, conversation_id, "
                              "ordinal, role, text, created_at_ms, metadata, expires_at_ms, writer) "
                              "VALUES (?,?,?,?,?,?,?,?,?,?)",
                              -1, &s->ins_event, NULL) == SQLITE_OK &&
           sqlite3_prepare_v2(sql,
                              "INSERT INTO chunks (event_pk, seq, byte_start, byte_end, "
                              "token_count, tokenizer) VALUES (?,?,?,?,?,?)",
                              -1, &s->ins_chunk, NULL) == SQLITE_OK &&
           sqlite3_prepare_v2(sql,
                              "INSERT INTO embeddings (chunk_id, profile_id, dim, vector) "
                              "VALUES (?,?,?,?)",
                              -1, &s->ins_emb, NULL) == SQLITE_OK &&
           sqlite3_prepare_v2(sql,
                              "SELECT c.id, c.byte_start, c.byte_end, c.token_count, "
                              "c.tokenizer, m.profile_id, m.vector FROM chunks c "
                              "LEFT JOIN embeddings m ON m.chunk_id = c.id "
                              "WHERE c.event_pk = ? ORDER BY c.seq",
                              -1, &s->old_chunks, NULL) == SQLITE_OK &&
           sqlite3_prepare_v2(sql, "INSERT INTO chunks_fts (rowid, text) VALUES (?, ?)", -1,
                              &s->ins_fts, NULL) == SQLITE_OK;
}

static bool blob_eq(sqlite3_stmt *st, int col, const void *p, size_t n) {
    if (sqlite3_column_type(st, col) == SQLITE_NULL) {
        return n == 0;
    }
    const void *b = sqlite3_column_blob(st, col);
    size_t bn = (size_t)sqlite3_column_bytes(st, col);
    return bn == n && (n == 0 || memcmp(b, p, n) == 0);
}

static int64_t count_vectors(mem_db *db) {
    sqlite3_stmt *st = NULL;
    int64_t v = 0;
    if (sqlite3_prepare_v2(db->sql, "SELECT count(*) FROM embeddings", -1, &st, NULL) ==
            SQLITE_OK &&
        sqlite3_step(st) == SQLITE_ROW) {
        v = sqlite3_column_int64(st, 0);
    }
    sqlite3_finalize(st);
    return v;
}

static bool text_eq(sqlite3_stmt *st, int col, const char *s) {
    const unsigned char *v = sqlite3_column_text(st, col);
    return v != NULL && strcmp((const char *)v, s) == 0;
}

/* Compares an existing event row (find statement positioned on it) and its
 * chunks against the input. vecs holds the normalized LE vectors. */
static mem_status compare_existing(stmts *s, const mem_event_input *e, const uint8_t *vecs,
                                   size_t vec_bytes, const char *profile_id, int64_t pk,
                                   mem_append_result *res) {
    sqlite3_stmt *f = s->find;
    bool same = text_eq(f, 1, e->conversation_id) && sqlite3_column_int64(f, 2) == e->ordinal &&
                text_eq(f, 3, e->role) && blob_eq(f, 4, e->text, e->text_len) &&
                sqlite3_column_int64(f, 5) == e->created_at_ms &&
                (e->metadata_len == 0 ? sqlite3_column_type(f, 6) == SQLITE_NULL
                                      : blob_eq(f, 6, e->metadata, e->metadata_len));
    if (!same) {
        return MEM_ERR_CONFLICT;
    }
    sqlite3_stmt *oc = s->old_chunks;
    sqlite3_reset(oc);
    sqlite3_bind_int64(oc, 1, pk);
    uint32_t n = 0;
    int64_t first = 0, prev = 0;
    int rc;
    while ((rc = sqlite3_step(oc)) == SQLITE_ROW) {
        if (n >= e->chunk_count) {
            return MEM_ERR_CONFLICT;
        }
        const mem_chunk_input *ch = &e->chunks[n];
        int64_t id = sqlite3_column_int64(oc, 0);
        if (sqlite3_column_int64(oc, 1) != ch->byte_start ||
            sqlite3_column_int64(oc, 2) != ch->byte_end ||
            sqlite3_column_int64(oc, 3) != ch->token_count || !text_eq(oc, 4, e->tokenizer) ||
            !text_eq(oc, 5, profile_id) ||
            !blob_eq(oc, 6, vecs + (size_t)n * vec_bytes, vec_bytes)) {
            return MEM_ERR_CONFLICT;
        }
        if (n == 0) {
            first = id;
        } else if (id != prev + 1) {
            return MEM_ERR_INTERNAL;
        }
        prev = id;
        n++;
    }
    if (rc != SQLITE_DONE) {
        return MEM_ERR_IO;
    }
    if (n != e->chunk_count) {
        return MEM_ERR_CONFLICT;
    }
    *res = (mem_append_result){
        .event_pk = pk, .first_chunk_id = first, .chunk_count = n, .replayed = true};
    return MEM_OK;
}

static mem_status insert_event(mem_db *db, stmts *s, const mem_event_input *e,
                               const uint8_t *vecs, size_t vec_bytes, mem_append_result *res,
                               mem_error *err, uint32_t idx, const char *writer) {
    sqlite3_stmt *ie = s->ins_event;
    sqlite3_reset(ie);
    sqlite3_bind_text(ie, 1, e->namespace_, -1, SQLITE_STATIC);
    sqlite3_bind_text(ie, 2, e->event_id, -1, SQLITE_STATIC);
    sqlite3_bind_text(ie, 3, e->conversation_id, -1, SQLITE_STATIC);
    sqlite3_bind_int64(ie, 4, e->ordinal);
    sqlite3_bind_text(ie, 5, e->role, -1, SQLITE_STATIC);
    sqlite3_bind_blob64(ie, 6, e->text_len ? (const void *)e->text : "", e->text_len,
                        SQLITE_STATIC);
    sqlite3_bind_int64(ie, 7, e->created_at_ms);
    if (e->metadata_len > 0) {
        sqlite3_bind_blob64(ie, 8, e->metadata, e->metadata_len, SQLITE_STATIC);
    } else {
        sqlite3_bind_null(ie, 8);
    }
    if (e->expires_at_ms > 0) {
        sqlite3_bind_int64(ie, 9, e->expires_at_ms);
    } else {
        sqlite3_bind_null(ie, 9);
    }
    if (writer != NULL) {
        sqlite3_bind_text(ie, 10, writer, -1, SQLITE_STATIC);
    } else {
        sqlite3_bind_null(ie, 10);
    }
    int rc = sqlite3_step(ie);
    if (rc != SQLITE_DONE) {
        return mem_fail(err, mem_sqlite_status(rc), "event %u: insert failed: %s", idx,
                        sqlite3_errmsg(db->sql));
    }
    int64_t pk = sqlite3_last_insert_rowid(db->sql);
    int64_t first = 0;
    for (uint32_t c = 0; c < e->chunk_count; c++) {
        const mem_chunk_input *ch = &e->chunks[c];
        sqlite3_stmt *ic = s->ins_chunk;
        sqlite3_reset(ic);
        sqlite3_bind_int64(ic, 1, pk);
        sqlite3_bind_int64(ic, 2, c);
        sqlite3_bind_int64(ic, 3, ch->byte_start);
        sqlite3_bind_int64(ic, 4, ch->byte_end);
        sqlite3_bind_int64(ic, 5, ch->token_count);
        sqlite3_bind_text(ic, 6, e->tokenizer, -1, SQLITE_STATIC);
        if ((rc = sqlite3_step(ic)) != SQLITE_DONE) {
            return mem_fail(err, mem_sqlite_status(rc), "event %u: chunk insert failed: %s",
                            idx, sqlite3_errmsg(db->sql));
        }
        int64_t cid = sqlite3_last_insert_rowid(db->sql);
        if (c == 0) {
            first = cid;
        } else if (cid != first + c) {
            return mem_fail(err, MEM_ERR_INTERNAL, "event %u: non-contiguous chunk ids", idx);
        }
        /* Lexical index of the chunk's exact text, same transaction. */
        sqlite3_stmt *ifts = s->ins_fts;
        sqlite3_reset(ifts);
        sqlite3_bind_int64(ifts, 1, cid);
        sqlite3_bind_text64(ifts, 2, (const char *)e->text + ch->byte_start,
                            ch->byte_end - ch->byte_start, SQLITE_STATIC, SQLITE_UTF8);
        if ((rc = sqlite3_step(ifts)) != SQLITE_DONE) {
            return mem_fail(err, mem_sqlite_status(rc), "event %u: lexical index insert failed: %s",
                            idx, sqlite3_errmsg(db->sql));
        }
        sqlite3_stmt *im = s->ins_emb;
        sqlite3_reset(im);
        sqlite3_bind_int64(im, 1, cid);
        sqlite3_bind_text(im, 2, db->profile.id, -1, SQLITE_STATIC);
        sqlite3_bind_int64(im, 3, db->profile.dim);
        sqlite3_bind_blob64(im, 4, vecs + (size_t)c * vec_bytes, vec_bytes, SQLITE_STATIC);
        if ((rc = sqlite3_step(im)) != SQLITE_DONE) {
            return mem_fail(err, mem_sqlite_status(rc), "event %u: embedding insert failed: %s",
                            idx, sqlite3_errmsg(db->sql));
        }
    }
    *res = (mem_append_result){
        .event_pk = pk, .first_chunk_id = first, .chunk_count = e->chunk_count};
    return MEM_OK;
}

/* Publication helpers. Data is already committed when these run; any
 * failure leaves the index dirty (rebuilt from SQLite before the next
 * successful search) and is reported as UNAVAILABLE "committed; ...". */
static mem_status publish_failed(mem_db *db, mem_error *err, const char *why) {
    mem_snapshot_drop(db);
    return mem_fail(err, MEM_ERR_UNAVAILABLE,
                    "committed; snapshot publication failed, index dirty: %s", why);
}

static mem_status publish_append(mem_db *db, const mem_event_input *events, uint32_t count,
                                 const mem_append_result *res, mem_error *err) {
    if (HOOK(db, MEM_DEBUG_FAIL_PUBLISH_ONCE)) {
        db->debug_flags &= ~MEM_DEBUG_FAIL_PUBLISH_ONCE;
        return publish_failed(db, err, "test hook");
    }
    mem_error tmp = {{0}};
    mem_status st = mem_snapshot_append(db, events, count, res, &tmp);
    return st == MEM_OK ? MEM_OK : publish_failed(db, err, tmp.message);
}

static mem_status publish_delete(mem_db *db, const char *ns, const char *conv,
                                 const int64_t *ids, uint32_t n, mem_error *err) {
    if (HOOK(db, MEM_DEBUG_FAIL_PUBLISH_ONCE)) {
        db->debug_flags &= ~MEM_DEBUG_FAIL_PUBLISH_ONCE;
        return publish_failed(db, err, "test hook");
    }
    mem_error tmp = {{0}};
    mem_status st = mem_snapshot_tombstone(db, ns, conv, ids, n, &tmp);
    return st == MEM_OK ? MEM_OK : publish_failed(db, err, tmp.message);
}

/* ---------------------------------------------------------- supersede */

/* Marks e's supersedes targets (same namespace) as superseded by pk, inside
 * the append transaction. For an identical replay, verifies instead. */
static mem_status apply_supersedes(mem_db *db, const mem_event_input *e, int64_t pk,
                                   bool replayed, uint32_t idx, mem_error *err) {
    if (e->supersedes_count == 0) {
        return MEM_OK;
    }
    sqlite3_stmt *find = NULL, *upd = NULL;
    mem_status st = MEM_OK;
    if (sqlite3_prepare_v2(db->sql,
                           "SELECT pk, superseded_by FROM events WHERE namespace = ? AND event_id = ?",
                           -1, &find, NULL) != SQLITE_OK ||
        sqlite3_prepare_v2(db->sql, "UPDATE events SET superseded_by = ? WHERE pk = ?", -1, &upd,
                           NULL) != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(db->sql));
    }
    for (uint32_t k = 0; st == MEM_OK && k < e->supersedes_count; k++) {
        sqlite3_reset(find);
        sqlite3_bind_text(find, 1, e->namespace_, -1, SQLITE_STATIC);
        sqlite3_bind_text(find, 2, e->supersedes[k], -1, SQLITE_STATIC);
        int rc = sqlite3_step(find);
        if (rc == SQLITE_DONE) {
            st = mem_fail(err, MEM_ERR_NOT_FOUND,
                          "event %u: supersedes an event_id that does not exist in the namespace", idx);
            break;
        }
        if (rc != SQLITE_ROW) {
            st = mem_fail(err, MEM_ERR_IO, "supersede lookup: %s", sqlite3_errmsg(db->sql));
            break;
        }
        int64_t target = sqlite3_column_int64(find, 0);
        int64_t cur = sqlite3_column_type(find, 1) == SQLITE_NULL ? 0 : sqlite3_column_int64(find, 1);
        if (replayed) {
            if (cur != pk) {
                st = mem_fail(err, MEM_ERR_CONFLICT,
                              "event %u: conflicting replay (supersedes differs)", idx);
            }
            continue;
        }
        sqlite3_reset(upd);
        sqlite3_bind_int64(upd, 1, pk);
        sqlite3_bind_int64(upd, 2, target);
        if ((rc = sqlite3_step(upd)) != SQLITE_DONE) {
            st = mem_fail(err, mem_sqlite_status(rc), "supersede: %s", sqlite3_errmsg(db->sql));
        }
    }
    sqlite3_finalize(find);
    sqlite3_finalize(upd);
    return st;
}

/* Chunks (with vectors) of the events superseded by pk, grouped by
 * conversation, for publishing the snapshot flag. */
typedef struct sup_item {
    char conv[MEM_MAX_ID_BYTES + 1];
    int64_t id;
} sup_item;

typedef struct sup_list {
    sup_item *v;
    uint32_t n, cap;
} sup_list;

static mem_status sup_collect(mem_db *db, int64_t pk, sup_list *out, mem_error *err) {
    sqlite3_stmt *q = NULL;
    int rc = sqlite3_prepare_v2(db->sql,
                                "SELECT e.conversation_id, c.id FROM events e "
                                "JOIN chunks c ON c.event_pk = e.pk JOIN embeddings m ON m.chunk_id = c.id "
                                "WHERE e.superseded_by = ? ORDER BY e.conversation_id, c.id",
                                -1, &q, NULL);
    if (rc == SQLITE_OK) {
        sqlite3_bind_int64(q, 1, pk);
        while ((rc = sqlite3_step(q)) == SQLITE_ROW) {
            if (out->n == out->cap) {
                uint32_t cap = out->cap ? out->cap * 2 : 16;
                sup_item *nv = realloc(out->v, (size_t)cap * sizeof *nv);
                if (nv == NULL) {
                    rc = SQLITE_NOMEM;
                    break;
                }
                out->v = nv;
                out->cap = cap;
            }
            sup_item *it = &out->v[out->n++];
            snprintf(it->conv, sizeof it->conv, "%s", (const char *)sqlite3_column_text(q, 0));
            it->id = sqlite3_column_int64(q, 1);
        }
    }
    sqlite3_finalize(q);
    if (rc != SQLITE_DONE) {
        return mem_fail(err, MEM_ERR_IO, "supersede lookup: %s", sqlite3_errstr(rc));
    }
    return MEM_OK;
}

static mem_status sup_apply(mem_db *db, const char *ns, const sup_list *l, bool on, mem_error *err) {
    int64_t *ids = l->n ? malloc((size_t)l->n * sizeof *ids) : NULL;
    if (l->n && ids == NULL) {
        return mem_fail(err, MEM_ERR_RESOURCE, "out of memory");
    }
    mem_status st = MEM_OK;
    for (uint32_t i = 0; st == MEM_OK && i < l->n;) {
        uint32_t j = i, k = 0;
        while (j < l->n && strcmp(l->v[j].conv, l->v[i].conv) == 0) {
            ids[k++] = l->v[j++].id;
        }
        st = mem_snapshot_set_superseded(db, ns, l->v[i].conv, ids, k, on, err);
        i = j;
    }
    free(ids);
    return st;
}

/* ------------------------------------------------- hygiene (ABI 8) */

#define MS_PER_DAY 86400000LL

static int64_t wall_ms(void) {
    struct timespec ts;
    clock_gettime(CLOCK_REALTIME, &ts);
    return (int64_t)ts.tv_sec * 1000 + ts.tv_nsec / 1000000;
}

static int64_t day_of(int64_t now_ms) {
    return now_ms / MS_PER_DAY;
}

/* Statements and running totals for dedupe and quota checks in one append. */
typedef struct hygiene {
    sqlite3_stmt *dup, *usage_upsert, *usage_prune;
    int64_t now_ms;
    uint64_t events, bytes_today; /* writer's totals including this batch so far */
    uint64_t added_bytes;
} hygiene;

static void hygiene_free(hygiene *h) {
    sqlite3_finalize(h->dup);
    sqlite3_finalize(h->usage_upsert);
    sqlite3_finalize(h->usage_prune);
}

static mem_status writer_totals(sqlite3 *sql, const char *writer, int64_t now_ms,
                                uint64_t *events, uint64_t *bytes, mem_error *err) {
    sqlite3_stmt *a = NULL, *b = NULL;
    mem_status st = MEM_OK;
    if (sqlite3_prepare_v2(sql, "SELECT count(*) FROM events WHERE writer = ?", -1, &a, NULL) !=
            SQLITE_OK ||
        sqlite3_prepare_v2(sql,
                           "SELECT coalesce(sum(bytes), 0) FROM writer_usage "
                           "WHERE writer = ? AND day = ?",
                           -1, &b, NULL) != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(sql));
    } else {
        sqlite3_bind_text(a, 1, writer, -1, SQLITE_STATIC);
        sqlite3_bind_text(b, 1, writer, -1, SQLITE_STATIC);
        sqlite3_bind_int64(b, 2, day_of(now_ms));
        if (sqlite3_step(a) != SQLITE_ROW || sqlite3_step(b) != SQLITE_ROW) {
            st = mem_fail(err, MEM_ERR_IO, "writer usage: %s", sqlite3_errmsg(sql));
        } else {
            *events = (uint64_t)sqlite3_column_int64(a, 0);
            *bytes = (uint64_t)sqlite3_column_int64(b, 0);
        }
    }
    sqlite3_finalize(a);
    sqlite3_finalize(b);
    return st;
}

/* Inside the append transaction: prepares statements and reads the writer's
 * current totals. */
static mem_status hygiene_begin(mem_db *db, const mem_append_options *o, hygiene *h,
                                mem_error *err) {
    h->now_ms = o->now_ms > 0 ? o->now_ms : wall_ms();
    if (o->dedupe &&
        sqlite3_prepare_v2(db->sql,
                           "SELECT e.pk, e.event_id, "
                           "  (SELECT min(id) FROM chunks WHERE event_pk = e.pk), "
                           "  (SELECT count(*) FROM chunks WHERE event_pk = e.pk) "
                           "FROM events e WHERE e.namespace = ? AND e.role = ? "
                           "AND length(e.text) = ? AND e.text = ? AND e.superseded_by IS NULL "
                           "AND (e.expires_at_ms IS NULL OR e.expires_at_ms > ?) "
                           "ORDER BY e.pk LIMIT 1",
                           -1, &h->dup, NULL) != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(db->sql));
    }
    if (o->writer == NULL) {
        return MEM_OK;
    }
    if (sqlite3_prepare_v2(db->sql,
                           "INSERT INTO writer_usage (writer, day, bytes) VALUES (?, ?, ?) "
                           "ON CONFLICT (writer, day) DO UPDATE SET bytes = bytes + excluded.bytes",
                           -1, &h->usage_upsert, NULL) != SQLITE_OK ||
        sqlite3_prepare_v2(db->sql, "DELETE FROM writer_usage WHERE writer = ? AND day < ?", -1,
                           &h->usage_prune, NULL) != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(db->sql));
    }
    return writer_totals(db->sql, o->writer, h->now_ms, &h->events, &h->bytes_today, err);
}

/* Looks for a stored live event equal to e; fills res if found. */
static mem_status find_duplicate(mem_db *db, hygiene *h, const mem_event_input *e,
                                 mem_append_result *res, uint32_t idx, mem_error *err) {
    sqlite3_stmt *q = h->dup;
    sqlite3_reset(q);
    sqlite3_bind_text(q, 1, e->namespace_, -1, SQLITE_STATIC);
    sqlite3_bind_text(q, 2, e->role, -1, SQLITE_STATIC);
    sqlite3_bind_int64(q, 3, (int64_t)e->text_len);
    sqlite3_bind_blob64(q, 4, e->text_len ? (const void *)e->text : "", e->text_len,
                        SQLITE_STATIC);
    sqlite3_bind_int64(q, 5, h->now_ms);
    int rc = sqlite3_step(q);
    mem_status st = MEM_OK;
    if (rc == SQLITE_ROW) {
        *res = (mem_append_result){.event_pk = sqlite3_column_int64(q, 0),
                                   .first_chunk_id = sqlite3_column_int64(q, 2),
                                   .chunk_count = (uint32_t)sqlite3_column_int64(q, 3),
                                   .duplicate = true};
        snprintf(res->duplicate_of, sizeof res->duplicate_of, "%s",
                 (const char *)sqlite3_column_text(q, 1));
    } else if (rc != SQLITE_DONE) {
        st = mem_fail(err, mem_sqlite_status(rc), "event %u: duplicate lookup: %s", idx,
                      sqlite3_errmsg(db->sql));
    }
    sqlite3_reset(q);
    return st;
}

/* Admits one new event against the writer's quotas. */
static mem_status quota_admit(const mem_append_options *o, hygiene *h, const mem_event_input *e,
                              uint32_t idx, mem_error *err) {
    if (o->max_events > 0 && h->events + 1 > o->max_events) {
        return mem_fail(err, MEM_ERR_RESOURCE,
                        "event %u: quota exceeded: writer has %llu of max %llu stored events", idx,
                        (unsigned long long)h->events, (unsigned long long)o->max_events);
    }
    if (o->max_bytes_per_day > 0 && h->bytes_today + e->text_len > o->max_bytes_per_day) {
        return mem_fail(err, MEM_ERR_RESOURCE,
                        "event %u: quota exceeded: %llu + %zu text bytes today exceeds max %llu",
                        idx, (unsigned long long)h->bytes_today, e->text_len,
                        (unsigned long long)o->max_bytes_per_day);
    }
    h->events++;
    h->bytes_today += e->text_len;
    h->added_bytes += e->text_len;
    return MEM_OK;
}

static mem_status hygiene_commit_usage(mem_db *db, const mem_append_options *o, hygiene *h,
                                       mem_error *err) {
    if (o->writer == NULL || h->added_bytes == 0) {
        return MEM_OK;
    }
    sqlite3_bind_text(h->usage_upsert, 1, o->writer, -1, SQLITE_STATIC);
    sqlite3_bind_int64(h->usage_upsert, 2, day_of(h->now_ms));
    sqlite3_bind_int64(h->usage_upsert, 3, (int64_t)h->added_bytes);
    sqlite3_bind_text(h->usage_prune, 1, o->writer, -1, SQLITE_STATIC);
    sqlite3_bind_int64(h->usage_prune, 2, day_of(h->now_ms));
    int rc = sqlite3_step(h->usage_upsert);
    if (rc == SQLITE_DONE) {
        rc = sqlite3_step(h->usage_prune);
    }
    if (rc != SQLITE_DONE) {
        return mem_fail(err, mem_sqlite_status(rc), "writer usage: %s", sqlite3_errmsg(db->sql));
    }
    return MEM_OK;
}

static mem_status append_locked(mem_db *db, const mem_event_input *events, uint32_t count,
                                const mem_append_options *o, mem_append_result *out,
                                mem_error *err) {
    if (!db->profile.present) {
        return mem_fail(err, MEM_ERR_INVALID, "no embedding profile configured");
    }
    const uint32_t dim = db->profile.dim;
    const size_t vec_bytes = (size_t)dim * sizeof(float);
    size_t max_chunks = 0;
    for (uint32_t i = 0; i < count; i++) {
        mem_status st = validate_event(db, &events[i], i, err);
        if (st != MEM_OK) {
            return st;
        }
        if (events[i].chunk_count > max_chunks) {
            max_chunks = events[i].chunk_count;
        }
    }

    /* Scratch: normalized LE vectors for one event at a time. */
    size_t scratch_bytes = max_chunks * vec_bytes;
    float *norm = NULL;
    uint8_t *le = NULL;
    if (scratch_bytes > 0) {
        norm = mem_talloc(&db->alloc, vec_bytes);
        le = mem_talloc(&db->alloc, scratch_bytes);
        if (norm == NULL || le == NULL) {
            mem_tfree(&db->alloc, norm, vec_bytes);
            mem_tfree(&db->alloc, le, scratch_bytes);
            return mem_fail(err, MEM_ERR_RESOURCE, "append scratch exceeds native memory budget");
        }
    }
    /* Validate all vectors before opening the transaction. */
    mem_status st = MEM_OK;
    for (uint32_t i = 0; i < count && st == MEM_OK; i++) {
        for (uint32_t c = 0; c < events[i].chunk_count; c++) {
            if (!mem_normalize(events[i].chunks[c].vector, dim, norm)) {
                st = mem_fail(err, MEM_ERR_INVALID,
                              "event %u chunk %u: vector has NaN/Inf or zero norm", i, c);
                break;
            }
        }
    }
    stmts s = {0};
    hygiene h = {0};
    bool in_tx = false;
    uint64_t new_rows = 0, new_groups = 0, new_strings = 0;
    bool any_sup = false;
    if (st != MEM_OK) {
        goto done;
    }
    if (!stmts_prepare(db->sql, &s)) {
        st = mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    int rc = sqlite3_exec(db->sql, "BEGIN IMMEDIATE", NULL, NULL, NULL);
    if (rc != SQLITE_OK) {
        st = mem_fail(err, mem_sqlite_status(rc), "begin: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    in_tx = true;
    if ((st = hygiene_begin(db, o, &h, err)) != MEM_OK) {
        goto done;
    }
    for (uint32_t i = 0; i < count; i++) {
        const mem_event_input *e = &events[i];
        for (uint32_t c = 0; c < e->chunk_count; c++) {
            mem_normalize(e->chunks[c].vector, dim, norm);
            mem_store_le_f32(norm, dim, le + (size_t)c * vec_bytes);
        }
        sqlite3_reset(s.find);
        sqlite3_bind_text(s.find, 1, e->namespace_, -1, SQLITE_STATIC);
        sqlite3_bind_text(s.find, 2, e->event_id, -1, SQLITE_STATIC);
        rc = sqlite3_step(s.find);
        if (rc == SQLITE_ROW) {
            int64_t pk = sqlite3_column_int64(s.find, 0);
            st = compare_existing(&s, e, le, vec_bytes, db->profile.id, pk, &out[i]);
            if (st == MEM_ERR_CONFLICT) {
                mem_set_err(err, "event %u: conflicting replay of an existing event_id", i);
            } else if (st != MEM_OK) {
                mem_set_err(err, "event %u: replay comparison failed", i);
            }
        } else if (rc == SQLITE_DONE) {
            sqlite3_reset(s.find);
            out[i] = (mem_append_result){0};
            if (o->dedupe && e->supersedes_count == 0) {
                st = find_duplicate(db, &h, e, &out[i], i, err);
            }
            if (st == MEM_OK && !out[i].duplicate) {
                st = quota_admit(o, &h, e, i, err);
            }
            if (st == MEM_OK && !out[i].duplicate) {
                st = insert_event(db, &s, e, le, vec_bytes, &out[i], err, i, o->writer);
                new_rows += e->chunk_count;
                new_groups += e->chunk_count ? 1 : 0;
                new_strings += strlen(e->namespace_) + strlen(e->conversation_id) + 2;
            }
        } else {
            st = mem_fail(err, mem_sqlite_status(rc), "lookup: %s", sqlite3_errmsg(db->sql));
        }
        sqlite3_reset(s.find);
        if (st == MEM_OK) {
            st = apply_supersedes(db, e, out[i].event_pk, out[i].replayed, i, err);
            if (!out[i].replayed && e->supersedes_count > 0) {
                any_sup = true;
            }
        }
        if (st != MEM_OK) {
            goto done;
        }
    }
    /* Reject over-budget operations before commit. The old snapshot and the
     * append scratch are released before the rebuild, so the projection
     * counts only other live allocations plus the new snapshot. */
    if (new_rows > 0) {
        uint64_t cur_rows = 0;
        if (db->snap == NULL) {
            cur_rows = (uint64_t)count_vectors(db);
        } else {
            cur_rows = db->snap->rows + db->snap->delta_rows - db->snap->tomb_count;
        }
        size_t est = 0;
        uint64_t other = db->alloc.current - (db->snap ? db->snap->total_bytes : 0) -
                         (scratch_bytes > 0 ? scratch_bytes + vec_bytes : 0);
        if (!mem_snapshot_estimate(cur_rows + new_rows, dim, db->snap_groups + new_groups,
                                   db->snap_string_bytes + new_strings, &est) ||
            est > db->alloc.budget || other > db->alloc.budget - est) {
            st = mem_fail(err, MEM_ERR_RESOURCE,
                          "append would grow the vector snapshot to %llu vectors, exceeding the "
                          "native memory budget (%llu bytes)",
                          (unsigned long long)(cur_rows + new_rows),
                          (unsigned long long)db->alloc.budget);
            goto done;
        }
    }

    if ((st = hygiene_commit_usage(db, o, &h, err)) != MEM_OK) {
        goto done;
    }
    if (HOOK(db, MEM_DEBUG_CRASH_BEFORE_COMMIT)) {
        _exit(77);
    }
    rc = sqlite3_exec(db->sql, "COMMIT", NULL, NULL, NULL);
    if (rc != SQLITE_OK) {
        st = mem_fail(err, mem_sqlite_status(rc), "commit: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    in_tx = false;
    mem_tfree(&db->alloc, norm, vec_bytes);
    mem_tfree(&db->alloc, le, scratch_bytes);
    norm = NULL;
    le = NULL;
    if (new_rows > 0) {
        st = publish_append(db, events, count, out, err);
    }
    if (st == MEM_OK && any_sup && !db->dirty) {
        /* Flag the superseded events' rows; on failure the index is dirty and
         * the rebuild reads superseded_by from SQLite. */
        for (uint32_t i = 0; st == MEM_OK && i < count; i++) {
            if (out[i].replayed || events[i].supersedes_count == 0) {
                continue;
            }
            sup_list l = {0};
            mem_error tmp = {{0}};
            mem_status ss = sup_collect(db, out[i].event_pk, &l, &tmp);
            if (ss == MEM_OK) {
                ss = sup_apply(db, events[i].namespace_, &l, true, &tmp);
            }
            free(l.v);
            if (ss != MEM_OK) {
                st = publish_failed(db, err, tmp.message);
            }
        }
    }
    if (st == MEM_OK && new_rows == 0 && db->dirty) {
        mem_error tmp = {{0}};
        if (mem_snapshot_rebuild(db, &tmp) != MEM_OK) {
            st = publish_failed(db, err, tmp.message);
        }
    }

done:
    if (in_tx) {
        sqlite3_exec(db->sql, "ROLLBACK", NULL, NULL, NULL);
    }
    stmts_free(&s);
    hygiene_free(&h);
    mem_tfree(&db->alloc, norm, vec_bytes);
    mem_tfree(&db->alloc, le, scratch_bytes);
    return st;
}

mem_status mem_append(mem_db *db, const mem_event_input *events, uint32_t count,
                      mem_append_result *out, mem_error *err) {
    return mem_append_ex(db, events, count, NULL, out, err);
}

mem_status mem_append_ex(mem_db *db, const mem_event_input *events, uint32_t count,
                         const mem_append_options *opts, mem_append_result *out,
                         mem_error *err) {
    if (db == NULL || events == NULL || out == NULL || count == 0) {
        return mem_fail(err, MEM_ERR_INVALID, "db, events and out are required; count >= 1");
    }
    mem_append_options o = {.struct_size = sizeof o};
    if (opts != NULL) {
        if (opts->struct_size < sizeof o) {
            return mem_fail(err, MEM_ERR_INVALID, "append options: struct_size too small");
        }
        o = *opts;
    }
    if (o.writer != NULL && !mem_id_valid(o.writer, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "append options: invalid writer");
    }
    if (o.writer == NULL && (o.max_events > 0 || o.max_bytes_per_day > 0)) {
        return mem_fail(err, MEM_ERR_INVALID, "append options: quotas need a writer");
    }
    if (o.now_ms < 0) {
        return mem_fail(err, MEM_ERR_INVALID, "append options: now_ms must be >= 0");
    }
    pthread_mutex_lock(&db->mu);
    mem_status st = append_locked(db, events, count, &o, out, err);
    pthread_mutex_unlock(&db->mu);
    return st;
}

/* ---------------------------------------------------------------- search */

typedef struct hit_row {
    int64_t chunk_id, event_pk, ordinal, created;
    uint32_t bs, be;
    float score;
    const unsigned char *s[4]; /* event_id, namespace, conversation, role */
    size_t sl[4];
    const void *span;
    size_t span_len;
} hit_row;

/* ------------------------------------------------- reader pool (hydration) */

static mem_status reader_acquire(mem_db *db, mem_reader **out, mem_error *err) {
    pthread_mutex_lock(&db->rmu);
    while (db->nidle == 0 && db->nreaders == MEM_READERS_MAX) {
        pthread_cond_wait(&db->rcv, &db->rmu);
    }
    if (db->nidle > 0) {
        *out = db->readers_idle[--db->nidle];
        pthread_mutex_unlock(&db->rmu);
        return MEM_OK;
    }
    mem_reader *r = &db->readers[db->nreaders];
    int rc = sqlite3_open_v2(db->path, &r->sql,
                             SQLITE_OPEN_READONLY | SQLITE_OPEN_NOMUTEX | SQLITE_OPEN_EXRESCODE,
                             NULL);
    if (rc == SQLITE_OK) {
        sqlite3_busy_timeout(r->sql, 5000);
        rc = sqlite3_prepare_v3(r->sql, k_hydrate_sql, -1, SQLITE_PREPARE_PERSISTENT, &r->hydrate,
                                NULL);
    }
    if (rc == SQLITE_OK) {
        rc = sqlite3_prepare_v3(r->sql, k_lexical_sql, -1, SQLITE_PREPARE_PERSISTENT, &r->lexical,
                                NULL);
    }
    if (rc != SQLITE_OK) {
        mem_status st = mem_fail(err, MEM_ERR_IO, "read connection: %s",
                                 r->sql ? sqlite3_errmsg(r->sql) : sqlite3_errstr(rc));
        sqlite3_finalize(r->hydrate);
        sqlite3_finalize(r->lexical);
        sqlite3_close_v2(r->sql);
        *r = (mem_reader){0};
        pthread_mutex_unlock(&db->rmu);
        return st;
    }
    db->nreaders++;
    pthread_mutex_unlock(&db->rmu);
    *out = r;
    return MEM_OK;
}

static void reader_release(mem_db *db, mem_reader *r) {
    pthread_mutex_lock(&db->rmu);
    db->readers_idle[db->nidle++] = r;
    pthread_cond_signal(&db->rcv);
    pthread_mutex_unlock(&db->rmu);
}

/* Copies hit provenance from SQLite into one caller-owned allocation. Runs
 * in a read transaction (one consistent WAL snapshot). Hits whose chunk was
 * deleted after the search pinned its snapshot are skipped: they were
 * deleted concurrently, and deleted data is never returned. */
/* A final ranked hit with per-signal provenance (rank 0 = absent). */
typedef struct mem_ranked {
    float score;
    int64_t chunk_id;
    uint32_t dense_rank, lexical_rank;
    float dense_score, lexical_score;
} mem_ranked;

static mem_status hydrate(mem_db *db, mem_reader *rd, const char *backend,
                          const mem_ranked *items, uint32_t n, mem_results **out,
                          mem_error *err) {
    sqlite3_stmt *st = rd->hydrate;
    if (sqlite3_exec(rd->sql, "BEGIN", NULL, NULL, NULL) != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_IO, "hydrate: %s", sqlite3_errmsg(rd->sql));
    }
    size_t total = sizeof(mem_results) + (size_t)n * sizeof(mem_hit);
    size_t backend_len = strlen(backend) + 1, prof_len = strlen(db->profile.id) + 1;
    total += backend_len + prof_len;
    mem_status result = MEM_OK;
    for (int pass = 0; pass < 2 && result == MEM_OK; pass++) {
        mem_results *r = NULL;
        char *cursor = NULL;
        if (pass == 1) {
            r = calloc(1, total);
            if (r == NULL) {
                result = mem_fail(err, MEM_ERR_RESOURCE, "out of memory for results");
                break;
            }
            r->hits = (mem_hit *)(r + 1);
            cursor = (char *)(r->hits + n);
            memcpy(cursor, backend, backend_len);
            r->backend = cursor;
            cursor += backend_len;
            memcpy(cursor, db->profile.id, prof_len);
            r->profile_id = cursor;
            cursor += prof_len;
        }
        uint32_t found = 0;
        for (uint32_t i = 0; i < n; i++) {
            sqlite3_reset(st);
            sqlite3_bind_int64(st, 1, items[i].chunk_id);
            int rc = sqlite3_step(st);
            if (rc == SQLITE_DONE) {
                continue; /* deleted after the snapshot was pinned */
            }
            if (rc != SQLITE_ROW) {
                free(r);
                result = mem_fail(err, MEM_ERR_IO, "hydrate: %s", sqlite3_errmsg(rd->sql));
                break;
            }
            const int str_cols[4] = {1, 2, 3, 4};
            if (pass == 0) {
                for (int k = 0; k < 4; k++) {
                    total += (size_t)sqlite3_column_bytes(st, str_cols[k]) + 1;
                }
                total += (size_t)sqlite3_column_bytes(st, 9) + 1;
                if (sqlite3_column_type(st, 10) != SQLITE_NULL) {
                    total += (size_t)sqlite3_column_bytes(st, 10) + 1;
                }
            } else {
                mem_hit *h = &r->hits[found];
                const char **dst[4] = {&h->event_id, &h->namespace_, &h->conversation_id,
                                       &h->role};
                for (int k = 0; k < 4; k++) {
                    const unsigned char *v = sqlite3_column_text(st, str_cols[k]);
                    size_t len = (size_t)sqlite3_column_bytes(st, str_cols[k]);
                    if (len) memcpy(cursor, v, len);
                    cursor[len] = '\0';
                    *dst[k] = cursor;
                    cursor += len + 1;
                }
                const void *span = sqlite3_column_blob(st, 9);
                size_t sl = (size_t)sqlite3_column_bytes(st, 9);
                if (sl) memcpy(cursor, span, sl);
                cursor[sl] = '\0';
                h->span = (const uint8_t *)cursor;
                h->span_len = sl;
                cursor += sl + 1;
                h->chunk_id = items[i].chunk_id;
                h->score = items[i].score;
                h->dense_rank = items[i].dense_rank;
                h->lexical_rank = items[i].lexical_rank;
                h->dense_score = items[i].dense_score;
                h->lexical_score = items[i].lexical_score;
                if (sqlite3_column_type(st, 10) != SQLITE_NULL) {
                    const unsigned char *sb = sqlite3_column_text(st, 10);
                    size_t sbl = (size_t)sqlite3_column_bytes(st, 10);
                    memcpy(cursor, sb, sbl);
                    cursor[sbl] = '\0';
                    h->superseded_by = cursor;
                    cursor += sbl + 1;
                }
                h->event_pk = sqlite3_column_int64(st, 0);
                h->ordinal = sqlite3_column_int64(st, 5);
                h->created_at_ms = sqlite3_column_int64(st, 6);
                h->byte_start = (uint32_t)sqlite3_column_int64(st, 7);
                h->byte_end = (uint32_t)sqlite3_column_int64(st, 8);
            }
            found++;
        }
        if (pass == 1 && result == MEM_OK) {
            r->count = found;
            *out = r;
        }
    }
    sqlite3_reset(st);
    sqlite3_exec(rd->sql, "COMMIT", NULL, NULL, NULL);
    return result;
}

/* ------------------------------------------------------- scratch pool */

/* Takes a page-aligned score buffer of at least `rows` floats (caller holds
 * mu). Reuses the smallest idle buffer that fits. */
static mem_status scratch_get(mem_db *db, uint64_t rows, mem_scratch *out, mem_error *err) {
    size_t need = (size_t)rows * sizeof(float);
    int best = -1;
    for (uint32_t i = 0; i < db->nscratch; i++) {
        if (db->scratch[i].alloc >= need &&
            (best < 0 || db->scratch[i].alloc < db->scratch[best].alloc)) {
            best = (int)i;
        }
    }
    if (best >= 0) {
        *out = db->scratch[best];
        db->scratch[best] = db->scratch[--db->nscratch];
        return MEM_OK;
    }
    out->buf = mem_talloc_pages(&db->alloc, need, &out->alloc);
    if (out->buf == NULL) {
        return mem_fail(err, MEM_ERR_RESOURCE,
                        "search scratch (%zu bytes) exceeds native memory budget", need);
    }
    return MEM_OK;
}

static void scratch_put(mem_db *db, mem_scratch sc) {
    if (db->nscratch < MEM_SCRATCH_POOL) {
        db->scratch[db->nscratch++] = sc;
        return;
    }
    /* Pool full: evict the smallest buffer to keep the larger one. */
    uint32_t small = 0;
    for (uint32_t i = 1; i < db->nscratch; i++) {
        if (db->scratch[i].alloc < db->scratch[small].alloc) small = i;
    }
    if (db->scratch[small].alloc < sc.alloc) {
        mem_tfree(&db->alloc, db->scratch[small].buf, db->scratch[small].alloc);
        db->scratch[small] = sc;
    } else {
        mem_tfree(&db->alloc, sc.buf, sc.alloc);
    }
}

/* ------------------------------------------------------------ batching */

static mem_status batcher_init(mem_batcher *b, uint32_t lanes) {
    if (pthread_mutex_init(&b->mu, NULL) != 0) {
        return MEM_ERR_INTERNAL;
    }
    if (pthread_cond_init(&b->cv, NULL) != 0) {
        pthread_mutex_destroy(&b->mu);
        return MEM_ERR_INTERNAL;
    }
    b->lanes = lanes;
    b->running = 0;
    b->pending = NULL;
    return MEM_OK;
}

static void batcher_destroy(mem_batcher *b) {
    pthread_cond_destroy(&b->cv);
    pthread_mutex_destroy(&b->mu);
}

/* Adds a member's ranges to the batch union if compatible: every range the
 * two share by index must start at the same row. Union ends are the max. */
static bool union_add(mem_batch *b, const mem_row_range *r, uint32_t n) {
    uint32_t common = n < b->nuni ? n : b->nuni;
    for (uint32_t i = 0; i < common; i++) {
        if (r[i].lo != b->uni[i].lo) {
            return false;
        }
    }
    for (uint32_t i = 0; i < common; i++) {
        if (r[i].hi > b->uni[i].hi) {
            b->uni[i].hi = r[i].hi;
        }
    }
    for (uint32_t i = common; i < n; i++) {
        b->uni[b->nuni++] = r[i];
    }
    return true;
}

/* Executes a batch (caller is its leader and holds a lane): scores the
 * union of ranges for all members in one backend submission, publishes
 * per-member results and frees the lane. The leader must then run its own
 * top-k (member_finish) and call batch_release, which waits for every
 * member before returning the score buffer. */
static mem_scratch run_batch(mem_db *db, uint32_t slot, mem_batch *b, mem_batcher *bt,
                             size_t *offs) {
    const struct mem_backend_slot *be = &db->slots[slot];
    const uint32_t dim = b->snap->dim;
    uint64_t total = 0;
    for (uint32_t i = 0; i < b->nuni; i++) {
        offs[i] = (size_t)total;
        total += b->uni[i].hi - b->uni[i].lo;
    }
    mem_status st = MEM_OK;
    char msg[200] = {0};
    mem_backend_timing tm = {0};
    mem_scratch sc = {0};
    float *qs = NULL;
    mem_error err = {{0}};
    pthread_mutex_lock(&db->mu);
    st = scratch_get(db, total * b->n, &sc, &err);
    pthread_mutex_unlock(&db->mu);
    if (st != MEM_OK) {
        snprintf(msg, sizeof msg, "%s", err.message);
    } else if (b->n == 1) {
        st = be->ops->score(be->state, b->snap->backend_snap[slot], b->m[0]->q, b->uni, b->nuni,
                            sc.buf, sc.alloc, &tm, msg, sizeof msg);
    } else {
        qs = malloc((size_t)b->n * dim * sizeof(float));
        if (qs == NULL) {
            st = MEM_ERR_RESOURCE;
            snprintf(msg, sizeof msg, "out of memory for batched queries");
        } else {
            for (uint32_t j = 0; j < b->n; j++) {
                memcpy(qs + (size_t)j * dim, b->m[j]->q, (size_t)dim * sizeof(float));
            }
            st = be->ops->score_batch(be->state, b->snap->backend_snap[slot], qs, b->n, b->uni,
                                      b->nuni, sc.buf, sc.alloc, total, &tm, msg, sizeof msg);
        }
    }
    free(qs);

    /* Per-member offsets: a member's range i maps to union range i. */
    pthread_mutex_lock(&bt->mu);
    b->remaining = b->n;
    for (uint32_t j = 0; j < b->n; j++) {
        mem_batch_member *m = b->m[j];
        m->st = st;
        snprintf(m->msg, sizeof m->msg, "%s", msg);
        m->bt = tm;
        m->batch_size = b->n;
        m->scores = st == MEM_OK ? sc.buf + (size_t)j * total : NULL;
        m->offs = offs;
        m->done = true;
    }
    bt->running--; /* the lane is free while members run top-k */
    pthread_cond_broadcast(&bt->cv);
    pthread_mutex_unlock(&bt->mu);
    return sc;
}

/* Leader: waits until every member has consumed the shared scores, then
 * returns the score buffer and counts the submission. */
static void batch_release(mem_db *db, mem_batch *b, mem_batcher *bt, mem_scratch sc) {
    pthread_mutex_lock(&bt->mu);
    while (b->remaining > 0) {
        pthread_cond_wait(&bt->cv, &bt->mu);
    }
    pthread_mutex_unlock(&bt->mu);
    pthread_mutex_lock(&db->mu);
    if (sc.buf != NULL) {
        scratch_put(db, sc);
    }
    db->submissions++;
    if (b->n > 1) {
        db->batched_queries += b->n;
    }
    pthread_mutex_unlock(&db->mu);
}

/* Member side after results are published: top-k over its own ranges. */
static void member_finish(mem_batcher *bt, mem_batch *b, mem_batch_member *m, mem_snapshot *s,
                          uint32_t top_k, mem_topk_item *items, uint32_t *n, uint64_t *live) {
    if (m->st == MEM_OK) {
        *n = mem_topk(s, m->scores, m->ranges, m->nranges, m->offs, top_k, m->include_sup, items,
                      live);
    }
    pthread_mutex_lock(&bt->mu);
    b->remaining--;
    pthread_cond_broadcast(&bt->cv);
    pthread_mutex_unlock(&bt->mu);
}

/* Scores one search, coalescing it with concurrent compatible searches when
 * every lane of the backend is busy. Returns the backend status. */
static mem_status batched_score(mem_db *db, uint32_t slot, mem_snapshot *s, const float *q,
                                const mem_row_range *ranges, uint32_t nranges, uint32_t top_k,
                                bool include_sup, mem_topk_item *items, uint32_t *n,
                                uint64_t *live, mem_batch_member *me) {
    mem_batcher *bt = &db->batchers[slot];
    *me = (mem_batch_member){.q = q, .ranges = ranges, .nranges = nranges, .include_sup = include_sup};
    mem_batch mine;
    mem_batch *b = NULL;
    bool leader = false;

    pthread_mutex_lock(&bt->mu);
    if (bt->running < bt->lanes && bt->pending == NULL) {
        /* Idle lane: score now, alone. */
        bt->running++;
        mine.snap = s;
        mine.n = 0;
        mine.nuni = 0;
        b = &mine;
        leader = true;
    } else if (bt->pending != NULL && bt->pending->snap == s && bt->pending->n < db->batch_max &&
               union_add(bt->pending, ranges, nranges)) {
        b = bt->pending; /* follower */
    } else if (bt->pending == NULL && db->batch_max > 1) {
        /* All lanes busy: start the next batch and lead it. */
        mine.snap = s;
        mine.n = 0;
        mine.nuni = 0;
        b = &mine;
        leader = true;
        bt->pending = b;
        union_add(b, ranges, nranges);
        b->m[b->n++] = me;
        while (bt->running >= bt->lanes) {
            pthread_cond_wait(&bt->cv, &bt->mu);
        }
        bt->pending = NULL;
        bt->running++;
        pthread_mutex_unlock(&bt->mu);
        size_t offs[1 + MEM_DELTA_MAX_RUNS];
        mem_scratch sc = run_batch(db, slot, b, bt, offs);
        member_finish(bt, b, me, s, top_k, items, n, live);
        batch_release(db, b, bt, sc);
        return me->st;
    } else {
        /* Incompatible with the pending batch, batch full, or batching
         * disabled: wait for a lane without batching. */
        while (bt->running >= bt->lanes) {
            pthread_cond_wait(&bt->cv, &bt->mu);
        }
        bt->running++;
        mine.snap = s;
        mine.n = 0;
        mine.nuni = 0;
        b = &mine;
        leader = true;
    }
    if (leader) {
        union_add(b, ranges, nranges);
        b->m[b->n++] = me;
        pthread_mutex_unlock(&bt->mu);
        size_t offs[1 + MEM_DELTA_MAX_RUNS];
        mem_scratch sc = run_batch(db, slot, b, bt, offs);
        member_finish(bt, b, me, s, top_k, items, n, live);
        batch_release(db, b, bt, sc);
        return me->st;
    }
    /* Follower: wait for the leader to publish results. */
    b->m[b->n++] = me;
    while (!me->done) {
        pthread_cond_wait(&bt->cv, &bt->mu);
    }
    pthread_mutex_unlock(&bt->mu);
    member_finish(bt, b, me, s, top_k, items, n, live);
    return me->st;
}

/* ---------------------------------------------------------------- search */

/* Search protocol: (1) under mu: rebuild if dirty, pin the current
 * snapshot, copy the eligible row ranges and take a scratch buffer;
 * (2) without locks: score and select top-k; (3) with a pooled read
 * connection: hydrate; (4) under mu: return scratch, unpin, count.
 * Rows a search scores are immutable while pinned: appends only write
 * beyond the copied ranges, compaction installs a new generation, and
 * tombstones are atomic bits. */
/* Builds a safe FTS5 MATCH expression: every whitespace-separated word that
 * contains a letter or digit becomes a double-quoted phrase (embedded quotes
 * doubled), joined with OR. User text can never inject FTS5 operators,
 * column filters or NEAR groups. Returns the number of terms (0 = none). */
static uint32_t fts_query(const char *text, char *out, size_t cap) {
    size_t o = 0;
    uint32_t terms = 0;
    const unsigned char *p = (const unsigned char *)text;
    while (*p != '\0' && terms < 64) {
        while (*p == ' ' || *p == '\t' || *p == '\n' || *p == '\r' || *p == '\f' || *p == '\v') {
            p++;
        }
        const unsigned char *w = p;
        bool word = false;
        while (*p != '\0' && !(*p == ' ' || *p == '\t' || *p == '\n' || *p == '\r' || *p == '\f' ||
                               *p == '\v')) {
            if ((*p >= '0' && *p <= '9') || ((*p | 32) >= 'a' && (*p | 32) <= 'z') || *p >= 0x80) {
                word = true;
            }
            p++;
        }
        if (!word) {
            continue;
        }
        size_t need = 6 + 2 * (size_t)(p - w); /* " OR " + quotes + doubled quotes */
        if (o + need + 1 > cap) {
            break;
        }
        if (terms > 0) {
            memcpy(out + o, " OR ", 4);
            o += 4;
        }
        out[o++] = '"';
        for (const unsigned char *c = w; c < p; c++) {
            if (*c == '"') {
                out[o++] = '"';
            }
            out[o++] = (char)*c;
        }
        out[o++] = '"';
        terms++;
    }
    out[o] = '\0';
    return terms;
}

/* Lexical top-`limit` candidates for a namespace/conversation, best first. */
static mem_status lexical_candidates(mem_reader *rd, const char *ns, const char *conv,
                                     const char *match, uint32_t limit, bool include_sup,
                                     mem_ranked *out, uint32_t *n, mem_error *err) {
    sqlite3_stmt *q = rd->lexical;
    sqlite3_reset(q);
    sqlite3_bind_text(q, 1, match, -1, SQLITE_STATIC);
    sqlite3_bind_text(q, 2, ns, -1, SQLITE_STATIC);
    if (conv != NULL) {
        sqlite3_bind_text(q, 3, conv, -1, SQLITE_STATIC);
    } else {
        sqlite3_bind_null(q, 3);
    }
    sqlite3_bind_int64(q, 4, limit);
    sqlite3_bind_int(q, 5, include_sup ? 1 : 0);
    uint32_t k = 0;
    int rc;
    while ((rc = sqlite3_step(q)) == SQLITE_ROW && k < limit) {
        double bm = sqlite3_column_double(q, 1);
        out[k] = (mem_ranked){.chunk_id = sqlite3_column_int64(q, 0), .lexical_rank = k + 1,
                              .lexical_score = (float)-bm, .score = (float)-bm};
        k++;
    }
    mem_status st = MEM_OK;
    if (rc != SQLITE_DONE && rc != SQLITE_ROW) {
        st = mem_fail(err, MEM_ERR_IO, "lexical search: %s", sqlite3_errmsg(rd->sql));
    }
    sqlite3_reset(q);
    *n = k;
    return st;
}

static int ranked_cmp(const void *a, const void *b) {
    const mem_ranked *x = a, *y = b;
    if (x->score != y->score) return x->score > y->score ? -1 : 1;
    return x->chunk_id < y->chunk_id ? -1 : (x->chunk_id > y->chunk_id);
}

static int ranked_by_id(const void *a, const void *b) {
    const mem_ranked *x = a, *y = b;
    return x->chunk_id < y->chunk_id ? -1 : (x->chunk_id > y->chunk_id);
}

/* Reciprocal rank fusion of two ranked lists (each best first) into out
 * (capacity nd + nl); returns the fused count, sorted by fused score desc,
 * chunk id asc. */
static uint32_t rrf_fuse(const mem_ranked *dense, uint32_t nd, const mem_ranked *lex, uint32_t nl,
                         mem_ranked *out) {
    uint32_t n = 0;
    for (uint32_t i = 0; i < nd; i++) {
        out[n++] = (mem_ranked){.chunk_id = dense[i].chunk_id, .dense_rank = i + 1,
                                .dense_score = dense[i].dense_score};
    }
    qsort(out, n, sizeof *out, ranked_by_id);
    uint32_t base = n;
    for (uint32_t i = 0; i < nl; i++) {
        mem_ranked key = {.chunk_id = lex[i].chunk_id};
        mem_ranked *hit = bsearch(&key, out, base, sizeof *out, ranked_by_id);
        if (hit == NULL) {
            hit = &out[n++];
            *hit = (mem_ranked){.chunk_id = lex[i].chunk_id};
        }
        hit->lexical_rank = i + 1;
        hit->lexical_score = lex[i].lexical_score;
    }
    for (uint32_t i = 0; i < n; i++) {
        double f = 0.0;
        if (out[i].dense_rank) f += 1.0 / (MEM_RRF_K + out[i].dense_rank);
        if (out[i].lexical_rank) f += 1.0 / (MEM_RRF_K + out[i].lexical_rank);
        out[i].score = (float)f;
    }
    qsort(out, n, sizeof *out, ranked_cmp);
    return n;
}

static mem_status search_impl(mem_db *db, const mem_search_request *req, mem_search_mode mode,
                              const char *qtext, bool include_sup, mem_results **out,
                              mem_error *err) {
    uint64_t t0 = mem_now_ns();
    const bool want_dense = mode != MEM_SEARCH_LEXICAL;
    const bool want_lex = mode != MEM_SEARCH_DENSE;
    float q[MEM_MAX_DIM];
    if (want_dense) {
        if (!db->profile.present) {
            return mem_fail(err, MEM_ERR_INVALID, "no embedding profile configured");
        }
        if (req->dim != db->profile.dim) {
            return mem_fail(err, MEM_ERR_INVALID, "query dim %u does not match profile dim %u",
                            req->dim, db->profile.dim);
        }
        if (!mem_normalize(req->query, req->dim, q)) {
            return mem_fail(err, MEM_ERR_INVALID, "query vector has NaN/Inf or zero norm");
        }
    }
    char match[2 * MEM_MAX_QUERY_TEXT_BYTES + 512];
    if (want_lex && fts_query(qtext, match, sizeof match) == 0) {
        return mem_fail(err, MEM_ERR_INVALID, "query_text has no searchable words");
    }
    /* Candidate depth: top_k alone for single-signal modes, N for fusion. */
    const uint32_t cand = mode == MEM_SEARCH_HYBRID
                              ? (req->top_k * 5 > MEM_HYBRID_MIN_CANDIDATES ? req->top_k * 5
                                                                             : MEM_HYBRID_MIN_CANDIDATES)
                              : req->top_k;
    mem_topk_item *items = calloc(cand, sizeof *items);
    mem_ranked *dense = calloc(cand, sizeof *dense);
    mem_ranked *lex = calloc(cand, sizeof *lex);
    mem_ranked *fused = calloc(2 * (size_t)cand, sizeof *fused);
    if (items == NULL || dense == NULL || lex == NULL || fused == NULL) {
        free(items);
        free(dense);
        free(lex);
        free(fused);
        return mem_fail(err, MEM_ERR_RESOURCE, "out of memory for search candidates");
    }

    mem_timings tm = {0};
    mem_row_range ranges[1 + MEM_DELTA_MAX_RUNS];
    uint64_t scan = 0, live = 0;
    uint32_t nranges = 0, n = 0, nlex = 0;
    mem_snapshot *s = NULL;
    mem_status st = MEM_OK;
    bool dispatched = false, gpu = false;
    uint32_t slot = 0;

    if (want_dense) {
        pthread_mutex_lock(&db->mu);
        if (db->dirty) {
            uint64_t r0 = mem_now_ns();
            st = mem_snapshot_rebuild(db, err);
            if (st != MEM_OK) {
                pthread_mutex_unlock(&db->mu);
                free(items);
                free(dense);
                free(lex);
                free(fused);
                return st == MEM_ERR_RESOURCE ? st : MEM_ERR_UNAVAILABLE;
            }
            tm.rebuild_ns = mem_now_ns() - r0;
        }
        s = db->snap;
        nranges = mem_snapshot_ranges(s, req->namespace_, req->conversation_id, ranges, &scan);
        s->refs++;
        pthread_mutex_unlock(&db->mu);
        slot = (db->nslots > 1 && scan < db->auto_gpu_min_rows) ? 1 : 0;
    }
    const struct mem_backend_slot *b = &db->slots[slot];
    if (want_dense && scan > 0) {
        uint64_t s0 = mem_now_ns();
        mem_batch_member me;
        st = batched_score(db, slot, s, q, ranges, nranges, cand, include_sup, items, &n, &live, &me);
        dispatched = true;
        if (st != MEM_OK) {
            mem_fail(err, st, "backend %s: score failed: %s", b->caps.name, me.msg);
        } else {
            gpu = me.bt.gpu_completed != 0;
            tm.gpu_ns = me.bt.gpu_ns;
            /* score_ns includes any wait for a lane or batch; top-k is folded in. */
            tm.score_ns = mem_now_ns() - s0;
            tm.dispatch_ns = me.bt.dispatch_ns;
            tm.sync_ns = me.bt.sync_ns;
            tm.batch_size = me.batch_size;
            for (uint32_t i = 0; i < n; i++) {
                dense[i] = (mem_ranked){.chunk_id = items[i].chunk_id, .score = items[i].score,
                                        .dense_rank = i + 1, .dense_score = items[i].score};
            }
        }
    }
    mem_reader *rd = NULL;
    if (st == MEM_OK) {
        st = reader_acquire(db, &rd, err);
    }
    if (st == MEM_OK && want_lex) {
        uint64_t l0 = mem_now_ns();
        st = lexical_candidates(rd, req->namespace_, req->conversation_id, match, cand, include_sup,
                                lex, &nlex, err);
        tm.lexical_ns = mem_now_ns() - l0;
    }
    const mem_ranked *final = dense;
    uint32_t nfinal = n;
    if (mode == MEM_SEARCH_LEXICAL) {
        final = lex;
        nfinal = nlex;
        live = nlex;
    } else if (mode == MEM_SEARCH_HYBRID) {
        final = fused;
        nfinal = rrf_fuse(dense, n, lex, nlex, fused);
    }
    if (nfinal > req->top_k) {
        nfinal = req->top_k;
    }
    if (st == MEM_OK) {
        uint64_t h0 = mem_now_ns();
        const char *label = mode == MEM_SEARCH_LEXICAL ? "lexical" : b->caps.name;
        st = hydrate(db, rd, label, final, nfinal, out, err);
        tm.hydrate_ns = mem_now_ns() - h0;
    }
    if (rd != NULL) {
        reader_release(db, rd);
    }
    free(items);
    free(dense);
    free(lex);
    free(fused);

    pthread_mutex_lock(&db->mu);
    if (s != NULL) {
        mem_snapshot_unpin(db, s);
    }
    if (dispatched) {
        db->dispatches++;
        if (gpu) {
            db->gpu_dispatches++;
        } else if (!b->caps.gpu) {
            db->cpu_dispatches++;
        }
    }
    if (st == MEM_OK) {
        db->searches++;
    }
    pthread_mutex_unlock(&db->mu);
    if (st != MEM_OK) {
        return st;
    }
    (*out)->eligible = live;
    tm.total_ns = mem_now_ns() - t0;
    (*out)->timings = tm;
    return MEM_OK;
}

mem_status mem_search(mem_db *db, const mem_search_request *req, mem_results **out,
                      mem_error *err) {
    if (out != NULL) {
        *out = NULL;
    }
    if (db == NULL || req == NULL || out == NULL ||
        req->struct_size < offsetof(mem_search_request, mode)) { /* ABI 4 minimum */
        return mem_fail(err, MEM_ERR_INVALID, "db, req (with struct_size) and out are required");
    }
    if (!mem_id_valid(req->namespace_, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "namespace is required");
    }
    if (req->conversation_id != NULL && !mem_id_valid(req->conversation_id, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "invalid conversation_id");
    }
    if (req->top_k < 1 || req->top_k > MEM_MAX_TOP_K) {
        return mem_fail(err, MEM_ERR_INVALID, "top_k must be in 1..%u", MEM_MAX_TOP_K);
    }
    /* ABI < 5 callers (smaller struct) get dense search. */
    const bool v5 = req->struct_size >= offsetof(mem_search_request, query_text) + sizeof(char *);
    const mem_search_mode mode = v5 ? req->mode : MEM_SEARCH_DENSE;
    const char *qtext = v5 ? req->query_text : NULL;
    if (mode != MEM_SEARCH_DENSE && mode != MEM_SEARCH_LEXICAL && mode != MEM_SEARCH_HYBRID) {
        return mem_fail(err, MEM_ERR_INVALID, "unknown search mode %d", (int)mode);
    }
    if (mode != MEM_SEARCH_LEXICAL && (req->query == NULL || req->dim == 0 || req->dim > MEM_MAX_DIM)) {
        return mem_fail(err, MEM_ERR_INVALID, "query vector and dim are required for dense/hybrid");
    }
    if (mode != MEM_SEARCH_DENSE) {
        if (qtext == NULL || qtext[0] == '\0') {
            return mem_fail(err, MEM_ERR_INVALID, "query_text is required for lexical/hybrid");
        }
        size_t ql = strnlen(qtext, MEM_MAX_QUERY_TEXT_BYTES + 1);
        if (ql > MEM_MAX_QUERY_TEXT_BYTES || !mem_utf8_valid((const uint8_t *)qtext, ql)) {
            return mem_fail(err, MEM_ERR_INVALID, "query_text must be valid UTF-8 of at most %u bytes",
                            MEM_MAX_QUERY_TEXT_BYTES);
        }
    }
    const bool v6 = req->struct_size >= offsetof(mem_search_request, include_superseded) + sizeof(bool);
    return search_impl(db, req, mode, qtext, v6 && req->include_superseded, out, err);
}

void mem_free_results(mem_results *results) { free(results); }

/* -------------------------------------------------- conversation window */

typedef struct ctx_row {
    char *event_id, *role, *sup;
    uint8_t *text;
    size_t text_len;
    int64_t ordinal, created;
    int32_t position;
} ctx_row;

static char *dup_col(sqlite3_stmt *q, int col) {
    if (sqlite3_column_type(q, col) == SQLITE_NULL) {
        return NULL;
    }
    const unsigned char *v = sqlite3_column_text(q, col);
    size_t n = (size_t)sqlite3_column_bytes(q, col);
    char *d = malloc(n + 1);
    if (d != NULL) {
        memcpy(d, v, n);
        d[n] = '\0';
    }
    return d;
}

static const char k_window_sql[2][420] = {
    "SELECT e.event_id, e.role, e.ordinal, e.created_at_ms, e.text, "
    "(SELECT s.event_id FROM events s WHERE s.pk = e.superseded_by) FROM events e "
    "WHERE e.namespace = ?1 AND e.conversation_id = ?2 AND (e.ordinal, e.pk) < (?3, ?4) "
    "AND (?5 OR e.superseded_by IS NULL) ORDER BY e.ordinal DESC, e.pk DESC LIMIT ?6",
    "SELECT e.event_id, e.role, e.ordinal, e.created_at_ms, e.text, "
    "(SELECT s.event_id FROM events s WHERE s.pk = e.superseded_by) FROM events e "
    "WHERE e.namespace = ?1 AND e.conversation_id = ?2 AND (e.ordinal, e.pk) > (?3, ?4) "
    "AND (?5 OR e.superseded_by IS NULL) ORDER BY e.ordinal ASC, e.pk ASC LIMIT ?6",
};

mem_status mem_conversation_window(mem_db *db, const char *namespace_, const char *event_id,
                                   uint32_t before, uint32_t after, bool include_superseded,
                                   mem_context **out, mem_error *err) {
    if (out != NULL) {
        *out = NULL;
    }
    if (db == NULL || out == NULL || !mem_id_valid(namespace_, MEM_MAX_ID_BYTES) ||
        !mem_id_valid(event_id, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "db, namespace, event_id and out are required");
    }
    if (before > MEM_MAX_CONTEXT || after > MEM_MAX_CONTEXT) {
        return mem_fail(err, MEM_ERR_INVALID, "context window is limited to %u events each side",
                        MEM_MAX_CONTEXT);
    }
    mem_reader *rd = NULL;
    mem_status st = reader_acquire(db, &rd, err);
    if (st != MEM_OK) {
        return st;
    }
    ctx_row rows[2 * MEM_MAX_CONTEXT];
    uint32_t nrows = 0;
    sqlite3_stmt *q = NULL;
    char *conv = NULL;
    int64_t ordinal = 0, pk = 0;
    if (sqlite3_exec(rd->sql, "BEGIN", NULL, NULL, NULL) != SQLITE_OK) {
        reader_release(db, rd);
        return mem_fail(err, MEM_ERR_IO, "window: %s", sqlite3_errmsg(rd->sql));
    }
    int rc = sqlite3_prepare_v2(rd->sql,
                                "SELECT conversation_id, ordinal, pk FROM events "
                                "WHERE namespace = ? AND event_id = ?",
                                -1, &q, NULL);
    if (rc == SQLITE_OK) {
        sqlite3_bind_text(q, 1, namespace_, -1, SQLITE_STATIC);
        sqlite3_bind_text(q, 2, event_id, -1, SQLITE_STATIC);
        rc = sqlite3_step(q);
    }
    if (rc == SQLITE_ROW) {
        conv = dup_col(q, 0);
        ordinal = sqlite3_column_int64(q, 1);
        pk = sqlite3_column_int64(q, 2);
    } else if (rc == SQLITE_DONE) {
        st = mem_fail(err, MEM_ERR_NOT_FOUND, "event not found");
    } else {
        st = mem_fail(err, MEM_ERR_IO, "window: %s", sqlite3_errmsg(rd->sql));
    }
    sqlite3_finalize(q);
    q = NULL;
    for (int dir = 0; st == MEM_OK && dir < 2; dir++) {
        uint32_t lim = dir == 0 ? before : after;
        if (lim == 0) {
            continue;
        }
        rc = sqlite3_prepare_v2(rd->sql, k_window_sql[dir], -1, &q, NULL);
        if (rc == SQLITE_OK) {
            sqlite3_bind_text(q, 1, namespace_, -1, SQLITE_STATIC);
            sqlite3_bind_text(q, 2, conv, -1, SQLITE_STATIC);
            sqlite3_bind_int64(q, 3, ordinal);
            sqlite3_bind_int64(q, 4, pk);
            sqlite3_bind_int(q, 5, include_superseded ? 1 : 0);
            sqlite3_bind_int64(q, 6, lim);
        }
        uint32_t start = nrows, k = 0;
        while (rc == SQLITE_OK || rc == SQLITE_ROW) {
            if ((rc = sqlite3_step(q)) != SQLITE_ROW) {
                break;
            }
            ctx_row *r = &rows[nrows++];
            k++;
            *r = (ctx_row){.event_id = dup_col(q, 0), .role = dup_col(q, 1),
                           .ordinal = sqlite3_column_int64(q, 2),
                           .created = sqlite3_column_int64(q, 3), .sup = dup_col(q, 5),
                           .position = dir == 0 ? -(int32_t)k : (int32_t)k};
            r->text_len = (size_t)sqlite3_column_bytes(q, 4);
            r->text = malloc(r->text_len + 1);
            if (r->text != NULL) {
                if (r->text_len) memcpy(r->text, sqlite3_column_blob(q, 4), r->text_len);
                r->text[r->text_len] = 0;
            }
            if (r->event_id == NULL || r->role == NULL || r->text == NULL) {
                rc = SQLITE_NOMEM;
                break;
            }
        }
        if (rc != SQLITE_DONE) {
            st = mem_fail(err, rc == SQLITE_NOMEM ? MEM_ERR_RESOURCE : MEM_ERR_IO, "window: %s",
                          sqlite3_errstr(rc));
        }
        if (dir == 0) { /* preceding rows were fetched nearest-first: reverse */
            for (uint32_t a = start, b = nrows; b > a + 1; a++, b--) {
                ctx_row t = rows[a];
                rows[a] = rows[b - 1];
                rows[b - 1] = t;
            }
        }
        sqlite3_finalize(q);
        q = NULL;
    }
    sqlite3_exec(rd->sql, "COMMIT", NULL, NULL, NULL);
    reader_release(db, rd);
    free(conv);

    if (st == MEM_OK) { /* pack into one caller-owned allocation */
        size_t total = sizeof(mem_context) + nrows * sizeof(mem_context_event);
        for (uint32_t i = 0; i < nrows; i++) {
            total += strlen(rows[i].event_id) + strlen(rows[i].role) + rows[i].text_len + 3 +
                     (rows[i].sup ? strlen(rows[i].sup) + 1 : 0);
        }
        mem_context *c = calloc(1, total);
        if (c == NULL) {
            st = mem_fail(err, MEM_ERR_RESOURCE, "out of memory for context");
        } else {
            c->count = nrows;
            c->events = (mem_context_event *)(c + 1);
            char *cur = (char *)(c->events + nrows);
            for (uint32_t i = 0; i < nrows; i++) {
                mem_context_event *e = &c->events[i];
                size_t l = strlen(rows[i].event_id) + 1;
                memcpy(cur, rows[i].event_id, l);
                e->event_id = cur;
                cur += l;
                l = strlen(rows[i].role) + 1;
                memcpy(cur, rows[i].role, l);
                e->role = cur;
                cur += l;
                memcpy(cur, rows[i].text, rows[i].text_len + 1);
                e->text = (const uint8_t *)cur;
                e->text_len = rows[i].text_len;
                cur += rows[i].text_len + 1;
                if (rows[i].sup) {
                    l = strlen(rows[i].sup) + 1;
                    memcpy(cur, rows[i].sup, l);
                    e->superseded_by = cur;
                    cur += l;
                }
                e->ordinal = rows[i].ordinal;
                e->created_at_ms = rows[i].created;
                e->position = rows[i].position;
            }
            *out = c;
        }
    }
    for (uint32_t i = 0; i < nrows; i++) {
        free(rows[i].event_id);
        free(rows[i].role);
        free(rows[i].sup);
        free(rows[i].text);
    }
    return st;
}

void mem_free_context(mem_context *ctx) { free(ctx); }

/* ---------------------------------------------------------------- delete */

static mem_status delete_locked(mem_db *db, const char *ns, const char *event_id,
                                mem_error *err) {
    sqlite3_stmt *st = NULL;
    mem_status out = MEM_OK;
    int rc = sqlite3_exec(db->sql, "BEGIN IMMEDIATE", NULL, NULL, NULL);
    if (rc != SQLITE_OK) {
        return mem_fail(err, mem_sqlite_status(rc), "begin: %s", sqlite3_errmsg(db->sql));
    }
    rc = sqlite3_prepare_v2(db->sql,
                            "SELECT pk, conversation_id FROM events WHERE namespace = ? AND "
                            "event_id = ?",
                            -1, &st, NULL);
    int64_t pk = 0;
    char conv[MEM_MAX_ID_BYTES + 1] = {0};
    int64_t *ids = NULL;
    uint32_t nids = 0;
    if (rc == SQLITE_OK) {
        sqlite3_bind_text(st, 1, ns, -1, SQLITE_STATIC);
        sqlite3_bind_text(st, 2, event_id, -1, SQLITE_STATIC);
        rc = sqlite3_step(st);
    }
    if (rc == SQLITE_ROW) {
        pk = sqlite3_column_int64(st, 0);
        snprintf(conv, sizeof conv, "%s", (const char *)sqlite3_column_text(st, 1));
    } else if (rc == SQLITE_DONE) {
        out = mem_fail(err, MEM_ERR_NOT_FOUND, "event not found");
    } else {
        out = mem_fail(err, MEM_ERR_IO, "lookup: %s", sqlite3_errmsg(db->sql));
    }
    sqlite3_finalize(st);
    st = NULL;
    /* Chunk IDs to tombstone after commit (vectors only: chunks without an
     * embedding are not in the snapshot). */
    if (out == MEM_OK) {
        ids = malloc(MEM_MAX_CHUNKS_PER_EVENT * sizeof *ids);
        rc = ids ? sqlite3_prepare_v2(db->sql,
                                      "SELECT c.id FROM chunks c JOIN embeddings m ON m.chunk_id "
                                      "= c.id WHERE c.event_pk = ? ORDER BY c.id",
                                      -1, &st, NULL)
                 : SQLITE_NOMEM;
        if (rc == SQLITE_OK) {
            sqlite3_bind_int64(st, 1, pk);
            while ((rc = sqlite3_step(st)) == SQLITE_ROW && nids < MEM_MAX_CHUNKS_PER_EVENT) {
                ids[nids++] = sqlite3_column_int64(st, 0);
            }
        }
        if (rc != SQLITE_DONE) {
            out = mem_fail(err, MEM_ERR_IO, "lookup chunks: %s", sqlite3_errmsg(db->sql));
        }
        sqlite3_finalize(st);
        st = NULL;
    }
    /* Events this one superseded become visible again (FK ON DELETE SET
     * NULL); collect their rows now, clear the flags after commit. */
    sup_list unsup = {0};
    if (out == MEM_OK) {
        out = sup_collect(db, pk, &unsup, err);
    }
    static const char *const dels[] = {
        "DELETE FROM embeddings WHERE chunk_id IN (SELECT id FROM chunks WHERE event_pk = ?)",
        "DELETE FROM chunks_fts WHERE rowid IN (SELECT id FROM chunks WHERE event_pk = ?)",
        "DELETE FROM chunks WHERE event_pk = ?",
        "DELETE FROM events WHERE pk = ?",
    };
    for (size_t i = 0; out == MEM_OK && i < sizeof dels / sizeof dels[0]; i++) {
        rc = sqlite3_prepare_v2(db->sql, dels[i], -1, &st, NULL);
        if (rc == SQLITE_OK) {
            sqlite3_bind_int64(st, 1, pk);
            rc = sqlite3_step(st);
        }
        if (rc != SQLITE_DONE) {
            out = mem_fail(err, mem_sqlite_status(rc), "delete: %s", sqlite3_errmsg(db->sql));
        }
        sqlite3_finalize(st);
        st = NULL;
    }
    if (out != MEM_OK) {
        sqlite3_exec(db->sql, "ROLLBACK", NULL, NULL, NULL);
        free(ids);
        free(unsup.v);
        return out;
    }
    rc = sqlite3_exec(db->sql, "COMMIT", NULL, NULL, NULL);
    if (rc != SQLITE_OK) {
        sqlite3_exec(db->sql, "ROLLBACK", NULL, NULL, NULL);
        free(ids);
        free(unsup.v);
        return mem_fail(err, mem_sqlite_status(rc), "commit: %s", sqlite3_errmsg(db->sql));
    }
    out = publish_delete(db, ns, conv, ids, nids, err);
    if (out == MEM_OK && unsup.n > 0 && !db->dirty) {
        mem_error tmp = {{0}};
        if (sup_apply(db, ns, &unsup, false, &tmp) != MEM_OK) {
            out = publish_failed(db, err, tmp.message);
        }
    }
    free(ids);
    free(unsup.v);
    return out;
}

mem_status mem_delete(mem_db *db, const char *namespace_, const char *event_id,
                      mem_error *err) {
    if (db == NULL || !mem_id_valid(namespace_, MEM_MAX_ID_BYTES) ||
        !mem_id_valid(event_id, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "db, namespace and event_id are required");
    }
    pthread_mutex_lock(&db->mu);
    mem_status st = delete_locked(db, namespace_, event_id, err);
    pthread_mutex_unlock(&db->mu);
    return st;
}

static int64_t count_rows(mem_db *db, const char *sql);

/* Next expired event (namespace, event_id) at or before now, or 0 rows. */
static mem_status next_expired(sqlite3 *sql, int64_t now_ms, char *ns, char *id, bool *found,
                               mem_error *err) {
    sqlite3_stmt *q = NULL;
    *found = false;
    if (sqlite3_prepare_v2(sql,
                           "SELECT namespace, event_id FROM events WHERE expires_at_ms IS NOT NULL "
                           "AND expires_at_ms <= ? ORDER BY expires_at_ms, pk LIMIT 1",
                           -1, &q, NULL) != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_INTERNAL, "prepare: %s", sqlite3_errmsg(sql));
    }
    sqlite3_bind_int64(q, 1, now_ms);
    int rc = sqlite3_step(q);
    mem_status st = MEM_OK;
    if (rc == SQLITE_ROW) {
        snprintf(ns, MEM_MAX_ID_BYTES + 1, "%s", (const char *)sqlite3_column_text(q, 0));
        snprintf(id, MEM_MAX_ID_BYTES + 1, "%s", (const char *)sqlite3_column_text(q, 1));
        *found = true;
    } else if (rc != SQLITE_DONE) {
        st = mem_fail(err, mem_sqlite_status(rc), "expiry scan: %s", sqlite3_errmsg(sql));
    }
    sqlite3_finalize(q);
    return st;
}

mem_status mem_delete_expired(mem_db *db, int64_t now_ms, uint32_t max, uint64_t *deleted,
                              int64_t *next_expiry_ms, mem_error *err) {
    if (db == NULL || deleted == NULL || next_expiry_ms == NULL || now_ms < 0) {
        return mem_fail(err, MEM_ERR_INVALID, "db and outputs are required; now_ms >= 0");
    }
    if (now_ms == 0) {
        now_ms = wall_ms();
    }
    *deleted = 0;
    *next_expiry_ms = 0;
    char ns[MEM_MAX_ID_BYTES + 1], id[MEM_MAX_ID_BYTES + 1];
    mem_status st = MEM_OK;
    pthread_mutex_lock(&db->mu);
    while (max == 0 || *deleted < max) {
        bool found = false;
        if ((st = next_expired(db->sql, now_ms, ns, id, &found, err)) != MEM_OK || !found) {
            break;
        }
        if ((st = delete_locked(db, ns, id, err)) != MEM_OK) {
            break;
        }
        (*deleted)++;
    }
    if (st == MEM_OK) {
        int64_t next = count_rows(db, "SELECT coalesce(min(expires_at_ms), 0) FROM events "
                                      "WHERE expires_at_ms IS NOT NULL");
        if (next < 0) {
            st = mem_fail(err, MEM_ERR_IO, "expiry scan: %s", sqlite3_errmsg(db->sql));
        } else {
            *next_expiry_ms = next;
        }
    }
    pthread_mutex_unlock(&db->mu);
    return st;
}

mem_status mem_writer_usage(mem_db *db, const char *writer, int64_t now_ms, uint64_t *events,
                            uint64_t *bytes_today, mem_error *err) {
    if (db == NULL || events == NULL || bytes_today == NULL ||
        !mem_id_valid(writer, MEM_MAX_ID_BYTES) || now_ms < 0) {
        return mem_fail(err, MEM_ERR_INVALID, "db, writer and outputs are required; now_ms >= 0");
    }
    pthread_mutex_lock(&db->mu);
    mem_status st = writer_totals(db->sql, writer, now_ms > 0 ? now_ms : wall_ms(), events,
                                  bytes_today, err);
    pthread_mutex_unlock(&db->mu);
    return st;
}

/* ----------------------------------------------------------------- stats */

static int64_t count_rows(mem_db *db, const char *sql) {
    sqlite3_stmt *st = NULL;
    int64_t v = -1;
    if (sqlite3_prepare_v2(db->sql, sql, -1, &st, NULL) == SQLITE_OK &&
        sqlite3_step(st) == SQLITE_ROW) {
        v = sqlite3_column_int64(st, 0);
    }
    sqlite3_finalize(st);
    return v;
}

mem_status mem_stats(mem_db *db, mem_stats_out *out, mem_error *err) {
    if (db == NULL || out == NULL || out->struct_size < sizeof(mem_stats_out)) {
        return mem_fail(err, MEM_ERR_INVALID, "db and out (with struct_size) are required");
    }
    pthread_mutex_lock(&db->mu);
    int64_t ev = count_rows(db, "SELECT count(*) FROM events");
    int64_t ch = count_rows(db, "SELECT count(*) FROM chunks");
    int64_t ve = count_rows(db, "SELECT count(*) FROM embeddings");
    int64_t pages = count_rows(db, "PRAGMA page_count");
    int64_t psize = count_rows(db, "PRAGMA page_size");
    mem_status st = MEM_OK;
    if (ev < 0 || ch < 0 || ve < 0 || pages < 0 || psize < 0) {
        st = mem_fail(err, MEM_ERR_IO, "stats: %s", sqlite3_errmsg(db->sql));
    } else {
        size_t sz = out->struct_size;
        *out = (mem_stats_out){
            .struct_size = sz,
            .events = (uint64_t)ev,
            .chunks = (uint64_t)ch,
            .vectors = (uint64_t)ve,
            .dim = db->profile.present ? db->profile.dim : 0,
            .index_dirty = db->dirty,
            .native_bytes = db->alloc.current,
            .native_bytes_peak = db->alloc.peak,
            .native_bytes_budget = db->alloc.budget,
            .native_allocs = db->alloc.count,
            .snapshot_rebuilds = db->rebuilds,
            .searches = db->searches,
            .backend_dispatches = db->dispatches,
            .gpu_dispatches = db->gpu_dispatches,
            .cpu_dispatches = db->cpu_dispatches,
            .delta_rows = db->snap ? db->snap->delta_rows : 0,
            .tombstones = db->snap ? db->snap->tomb_count : 0,
            .compactions = db->compactions,
            .delta_publishes = db->delta_publishes,
            .submissions = db->submissions,
            .batched_queries = db->batched_queries,
            .db_bytes = (uint64_t)(pages * psize),
        };
        snprintf(out->profile_id, sizeof out->profile_id, "%s",
                 db->profile.present ? db->profile.id : "");
        snprintf(out->backend, sizeof out->backend, "%s", db->slots[0].caps.name);
        snprintf(out->backend_device, sizeof out->backend_device, "%s",
                 db->slots[0].caps.device);
        snprintf(out->backend_reason, sizeof out->backend_reason, "%s", db->backend_reason);
    }
    pthread_mutex_unlock(&db->mu);
    return st;
}

mem_status mem_namespace_stats(mem_db *db, const char *namespace_, uint64_t *events,
                               uint64_t *vectors, mem_error *err) {
    if (db == NULL || events == NULL || vectors == NULL ||
        !mem_id_valid(namespace_, MEM_MAX_ID_BYTES)) {
        return mem_fail(err, MEM_ERR_INVALID, "db, namespace and outputs are required");
    }
    pthread_mutex_lock(&db->mu);
    sqlite3_stmt *q = NULL;
    mem_status st = MEM_OK;
    int rc = sqlite3_prepare_v2(
        db->sql,
        "SELECT (SELECT count(*) FROM events WHERE namespace = ?1), "
        "(SELECT count(*) FROM events e JOIN chunks c ON c.event_pk = e.pk "
        "JOIN embeddings m ON m.chunk_id = c.id WHERE e.namespace = ?1)",
        -1, &q, NULL);
    if (rc == SQLITE_OK) {
        sqlite3_bind_text(q, 1, namespace_, -1, SQLITE_STATIC);
        rc = sqlite3_step(q);
    }
    if (rc == SQLITE_ROW) {
        *events = (uint64_t)sqlite3_column_int64(q, 0);
        *vectors = (uint64_t)sqlite3_column_int64(q, 1);
    } else {
        st = mem_fail(err, MEM_ERR_IO, "namespace stats: %s", sqlite3_errmsg(db->sql));
    }
    sqlite3_finalize(q);
    pthread_mutex_unlock(&db->mu);
    return st;
}

mem_status mem_ready(mem_db *db, mem_error *err) {
    if (db == NULL) {
        return mem_fail(err, MEM_ERR_INVALID, "db is required");
    }
    pthread_mutex_lock(&db->mu);
    mem_status st = MEM_OK;
    sqlite3_stmt *q = NULL;
    int rc = sqlite3_prepare_v2(db->sql, "SELECT 1 FROM events LIMIT 1", -1, &q, NULL);
    if (rc == SQLITE_OK) {
        rc = sqlite3_step(q);
    }
    if (rc != SQLITE_ROW && rc != SQLITE_DONE) {
        st = mem_fail(err, MEM_ERR_UNAVAILABLE, "storage not ready: %s", sqlite3_errmsg(db->sql));
    } else if (db->nslots == 0) {
        st = mem_fail(err, MEM_ERR_UNAVAILABLE, "backend not initialized");
    }
    sqlite3_finalize(q);
    pthread_mutex_unlock(&db->mu);
    return st;
}

/* ---------------------------------------------------------------- backup */

mem_status mem_backup(mem_db *db, const char *dest_path, mem_error *err) {
    if (db == NULL || dest_path == NULL || dest_path[0] == '\0') {
        return mem_fail(err, MEM_ERR_INVALID, "db and dest_path are required");
    }
    int fd = open(dest_path, O_WRONLY | O_CREAT | O_EXCL, 0600);
    if (fd < 0) {
        return mem_fail(err, errno == EEXIST ? MEM_ERR_CONFLICT : MEM_ERR_IO,
                        "backup destination: %s", strerror(errno));
    }
    close(fd);
    sqlite3 *dst = NULL;
    int rc = sqlite3_open_v2(dest_path, &dst, SQLITE_OPEN_READWRITE, NULL);
    mem_status st = MEM_OK;
    if (rc != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_IO, "backup open: %s", sqlite3_errstr(rc));
    } else {
        pthread_mutex_lock(&db->mu);
        sqlite3_backup *b = sqlite3_backup_init(dst, "main", db->sql, "main");
        if (b == NULL) {
            st = mem_fail(err, MEM_ERR_IO, "backup init: %s", sqlite3_errmsg(dst));
        } else {
            rc = sqlite3_backup_step(b, -1);
            int frc = sqlite3_backup_finish(b);
            if (rc != SQLITE_DONE || frc != SQLITE_OK) {
                st = mem_fail(err, mem_sqlite_status(rc == SQLITE_DONE ? frc : rc),
                              "backup: %s", sqlite3_errstr(rc == SQLITE_DONE ? frc : rc));
            }
        }
        pthread_mutex_unlock(&db->mu);
    }
    sqlite3_close_v2(dst);
    if (st != MEM_OK) {
        unlink(dest_path);
    }
    return st;
}
