#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "internal.h"

/* Group metadata collected in pass 1. */
typedef struct group {
    size_t ns_off, conv_off; /* offsets into names arena */
    uint64_t count;
} group;

bool mem_snapshot_estimate(uint64_t rows, uint32_t dim, uint64_t groups, uint64_t string_bytes,
                           size_t *out) {
    size_t r = (size_t)rows, cells, mat, sc, ids, ns, conv, total;
    if (rows > SIZE_MAX / 64 || groups > SIZE_MAX / 64 ||
        !mem_mul_size(r, dim, &cells) || !mem_mul_size(cells, sizeof(float), &mat) ||
        !mem_mul_size(r, sizeof(float), &sc) || !mem_mul_size(r, sizeof(int64_t), &ids) ||
        !mem_mul_size((size_t)groups, sizeof(mem_ns_range), &ns) ||
        !mem_mul_size((size_t)groups, sizeof(mem_conv_range), &conv)) {
        return false;
    }
    mat = mem_round_page(mat);
    sc = mem_round_page(sc);
    if (mat == SIZE_MAX || sc == SIZE_MAX) {
        return false;
    }
    total = sizeof(mem_snapshot);
    return mem_add_size(total, mat, &total) && mem_add_size(total, sc, &total) &&
           mem_add_size(total, ids, &total) && mem_add_size(total, ns, &total) &&
           mem_add_size(total, conv, &total) &&
           mem_add_size(total, (size_t)string_bytes + 1, &total) && (*out = total, true);
}

static void snapshot_free(mem_db *db, mem_snapshot *s) {
    if (s == NULL) {
        return;
    }
    for (uint32_t i = 0; i < db->nslots; i++) {
        if (s->backend_snap[i] != NULL) {
            db->slots[i].ops->release_snapshot(db->slots[i].state, s->backend_snap[i]);
        }
    }
    mem_tfree(&db->alloc, s->matrix, s->matrix_alloc);
    mem_tfree(&db->alloc, s->scores, s->scores_alloc);
    mem_tfree(&db->alloc, s->chunk_ids, s->chunk_ids_alloc);
    mem_tfree(&db->alloc, s->ns, s->ns_alloc);
    mem_tfree(&db->alloc, s->conv, s->conv_alloc);
    mem_tfree(&db->alloc, s->strings, s->strings_alloc);
    mem_tfree(&db->alloc, s, sizeof *s);
}

void mem_snapshot_drop(mem_db *db) {
    snapshot_free(db, db->snap);
    db->snap = NULL;
    db->dirty = true;
}

/* Small untracked growable buffer used only while scanning group metadata;
 * it is bounded by the number of distinct (namespace, conversation) pairs. */
typedef struct gbuf {
    unsigned char *p;
    size_t len, cap;
} gbuf;

static bool gbuf_put(gbuf *b, const void *src, size_t n) {
    if (b->cap - b->len < n) {
        size_t cap = b->cap ? b->cap : 4096;
        while (cap - b->len < n) {
            if (cap > SIZE_MAX / 2) {
                return false;
            }
            cap *= 2;
        }
        unsigned char *np = realloc(b->p, cap);
        if (np == NULL) {
            return false;
        }
        b->p = np;
        b->cap = cap;
    }
    memcpy(b->p + b->len, src, n);
    b->len += n;
    return true;
}

static const char k_group_sql[] =
    "SELECT e.namespace, e.conversation_id, count(*) "
    "FROM embeddings m JOIN chunks c ON c.id = m.chunk_id JOIN events e ON e.pk = c.event_pk "
    "GROUP BY e.namespace, e.conversation_id ORDER BY e.namespace, e.conversation_id";

static const char k_rows_sql[] =
    "SELECT c.id, m.profile_id, m.dim, m.vector "
    "FROM embeddings m JOIN chunks c ON c.id = m.chunk_id JOIN events e ON e.pk = c.event_pk "
    "ORDER BY e.namespace, e.conversation_id, c.id";

static mem_status build(mem_db *db, mem_snapshot **out, mem_error *err) {
    mem_status st = MEM_OK;
    gbuf groups = {0}, names = {0};
    sqlite3_stmt *q = NULL;
    mem_snapshot *s = NULL;
    uint64_t rows = 0, ngroups = 0, nns = 0;
    const uint32_t dim = db->profile.present ? db->profile.dim : 1;

    /* Pass 1: namespace/conversation groups (sorted, BINARY collation). */
    int rc = sqlite3_prepare_v2(db->sql, k_group_sql, -1, &q, NULL);
    if (rc != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_IO, "snapshot: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    const char *prev_ns = NULL;
    size_t prev_ns_off = 0;
    while ((rc = sqlite3_step(q)) == SQLITE_ROW) {
        const char *ns = (const char *)sqlite3_column_text(q, 0);
        const char *cv = (const char *)sqlite3_column_text(q, 1);
        int64_t cnt = sqlite3_column_int64(q, 2);
        if (ns == NULL || cv == NULL || cnt <= 0) {
            st = mem_fail(err, MEM_ERR_CORRUPT, "snapshot: malformed event row");
            goto done;
        }
        group g = {.count = (uint64_t)cnt};
        if (prev_ns == NULL || strcmp(prev_ns, ns) != 0) {
            prev_ns_off = names.len;
            if (!gbuf_put(&names, ns, strlen(ns) + 1)) {
                goto oom;
            }
            nns++;
        }
        g.ns_off = prev_ns_off;
        g.conv_off = names.len;
        if (!gbuf_put(&names, cv, strlen(cv) + 1) || !gbuf_put(&groups, &g, sizeof g)) {
            goto oom;
        }
        prev_ns = (const char *)names.p + prev_ns_off;
        rows += g.count;
        ngroups++;
    }
    if (rc != SQLITE_DONE) {
        st = mem_fail(err, MEM_ERR_IO, "snapshot: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    sqlite3_finalize(q);
    q = NULL;
    if (rows > 0 && !db->profile.present) {
        st = mem_fail(err, MEM_ERR_CORRUPT, "vectors present without an embedding profile");
        goto done;
    }

    size_t est;
    if (!mem_snapshot_estimate(rows, dim, ngroups, names.len, &est)) {
        st = mem_fail(err, MEM_ERR_RESOURCE, "snapshot size overflows");
        goto done;
    }
    s = mem_talloc(&db->alloc, sizeof *s);
    if (s == NULL) {
        goto budget;
    }
    s->rows = rows;
    s->dim = dim;
    size_t cells = (size_t)rows * dim;
    s->matrix = mem_talloc_pages(&db->alloc, cells * sizeof(float), &s->matrix_alloc);
    if (s->matrix == NULL) {
        goto budget;
    }
    s->scores = mem_talloc_pages(&db->alloc, (size_t)rows * sizeof(float), &s->scores_alloc);
    if (s->scores == NULL) {
        goto budget;
    }
    s->chunk_ids_alloc = (size_t)rows * sizeof(int64_t);
    s->chunk_ids = mem_talloc(&db->alloc, s->chunk_ids_alloc);
    s->ns_alloc = (size_t)nns * sizeof(mem_ns_range);
    s->ns = mem_talloc(&db->alloc, s->ns_alloc);
    s->conv_alloc = (size_t)ngroups * sizeof(mem_conv_range);
    s->conv = mem_talloc(&db->alloc, s->conv_alloc);
    s->strings_alloc = names.len;
    s->strings = mem_talloc(&db->alloc, s->strings_alloc);
    if (s->chunk_ids == NULL || s->ns == NULL || s->conv == NULL || s->strings == NULL) {
        if (s->chunk_ids == NULL) s->chunk_ids_alloc = 0;
        if (s->ns == NULL) s->ns_alloc = 0;
        if (s->conv == NULL) s->conv_alloc = 0;
        if (s->strings == NULL) s->strings_alloc = 0;
        goto budget;
    }
    if (names.len > 0) {
        memcpy(s->strings, names.p, names.len);
    }

    /* Ranges. */
    const group *gs = (const group *)groups.p;
    uint64_t cursor = 0;
    for (uint64_t i = 0; i < ngroups; i++) {
        const char *nsname = s->strings + gs[i].ns_off;
        if (s->ns_count == 0 || s->ns[s->ns_count - 1].name != nsname) {
            s->ns[s->ns_count++] = (mem_ns_range){
                .name = nsname, .lo = cursor, .hi = cursor, .conv_first = (uint32_t)i};
        }
        mem_ns_range *r = &s->ns[s->ns_count - 1];
        s->conv[i] = (mem_conv_range){
            .name = s->strings + gs[i].conv_off, .lo = cursor, .hi = cursor + gs[i].count};
        cursor += gs[i].count;
        r->hi = cursor;
        r->conv_count++;
    }
    s->conv_count = (uint32_t)ngroups;

    /* Pass 2: vectors in the same order, validating persisted records. */
    rc = sqlite3_prepare_v2(db->sql, k_rows_sql, -1, &q, NULL);
    if (rc != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_IO, "snapshot: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    uint64_t i = 0;
    while ((rc = sqlite3_step(q)) == SQLITE_ROW) {
        if (i >= rows) {
            st = mem_fail(err, MEM_ERR_INTERNAL, "snapshot: row count changed during rebuild");
            goto done;
        }
        int64_t cid = sqlite3_column_int64(q, 0);
        const char *pid = (const char *)sqlite3_column_text(q, 1);
        int64_t rdim = sqlite3_column_int64(q, 2);
        const void *blob = sqlite3_column_blob(q, 3);
        int blen = sqlite3_column_bytes(q, 3);
        if (pid == NULL || strcmp(pid, db->profile.id) != 0 || rdim != dim || blob == NULL ||
            (size_t)blen != (size_t)dim * sizeof(float)) {
            st = mem_fail(err, MEM_ERR_CORRUPT,
                          "malformed embedding record for chunk %lld (profile/dim/length)",
                          (long long)cid);
            goto done;
        }
        float *row = s->matrix + (size_t)i * dim;
        mem_load_le_f32(blob, dim, row);
        double ss = 0.0;
        for (uint32_t j = 0; j < dim; j++) {
            if (!isfinite(row[j])) {
                ss = NAN;
                break;
            }
            ss += (double)row[j] * (double)row[j];
        }
        if (!(fabs(ss - 1.0) <= 1e-3)) {
            st = mem_fail(err, MEM_ERR_CORRUPT,
                          "malformed embedding record for chunk %lld (not finite/normalized)",
                          (long long)cid);
            goto done;
        }
        s->chunk_ids[i] = cid;
        i++;
    }
    if (rc != SQLITE_DONE) {
        st = mem_fail(err, MEM_ERR_IO, "snapshot: %s", sqlite3_errmsg(db->sql));
        goto done;
    }
    if (i != rows) {
        st = mem_fail(err, MEM_ERR_INTERNAL, "snapshot: row count changed during rebuild");
        goto done;
    }

    s->total_bytes = sizeof *s + s->matrix_alloc + s->scores_alloc + s->chunk_ids_alloc +
                     s->ns_alloc + s->conv_alloc + s->strings_alloc;
    char msg[200] = {0};
    mem_snapshot_view view = {
        .matrix = s->matrix,
        .matrix_alloc_bytes = s->matrix_alloc,
        .scores = s->scores,
        .scores_alloc_bytes = s->scores_alloc,
        .rows = rows,
        .dim = dim,
    };
    for (uint32_t b = 0; b < db->nslots; b++) {
        st = db->slots[b].ops->load_snapshot(db->slots[b].state, &view, &s->backend_snap[b], msg,
                                             sizeof msg);
        if (st != MEM_OK) {
            s->backend_snap[b] = NULL;
            mem_set_err(err, "backend %s: load snapshot failed: %s", db->slots[b].caps.name,
                        msg);
            goto done;
        }
    }
    db->snap_groups = ngroups;
    db->snap_string_bytes = names.len;
    *out = s;
    s = NULL;
    goto done;

budget:
    st = mem_fail(err, MEM_ERR_RESOURCE,
                  "snapshot of %llu vectors x %u dims (%zu bytes) exceeds native memory budget "
                  "(%llu bytes)",
                  (unsigned long long)rows, dim, est, (unsigned long long)db->alloc.budget);
    goto done;
oom:
    st = mem_fail(err, MEM_ERR_RESOURCE, "snapshot: out of memory");
done:
    sqlite3_finalize(q);
    free(groups.p);
    free(names.p);
    snapshot_free(db, s);
    return st;
}

mem_status mem_snapshot_rebuild(mem_db *db, mem_error *err) {
    mem_snapshot_drop(db); /* release old first: no transient duplication */
    mem_status st;
    char *emsg = NULL;
    int rc = sqlite3_exec(db->sql, "BEGIN", NULL, NULL, &emsg);
    if (rc != SQLITE_OK) {
        st = mem_fail(err, MEM_ERR_IO, "snapshot: %s", emsg ? emsg : sqlite3_errstr(rc));
        sqlite3_free(emsg);
        return st;
    }
    mem_snapshot *s = NULL;
    st = build(db, &s, err);
    sqlite3_exec(db->sql, "COMMIT", NULL, NULL, NULL);
    if (st != MEM_OK) {
        return st;
    }
    db->snap = s;
    db->dirty = false;
    db->rebuilds++;
    return MEM_OK;
}
