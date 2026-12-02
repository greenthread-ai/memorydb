/* Vector snapshot: an immutable sorted base segment rebuilt from SQLite,
 * plus an append-only delta segment and a tombstone bitmap so that writes
 * publish in O(rows written) instead of O(N). Compaction merges base, delta
 * and tombstones into a new base in memory; if the transient duplicate does
 * not fit the native budget it falls back to a rebuild from SQLite (which
 * frees the old snapshot first). SQLite is always authoritative. */
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#include "internal.h"

/* ------------------------------------------------------------ sizing */

static bool sizes(uint64_t cap_rows, uint32_t dim, uint64_t groups, uint64_t nns,
                  uint64_t string_bytes, size_t *mat, size_t *ids, size_t *tomb, size_t *ns,
                  size_t *conv, size_t *runs) {
    size_t r = (size_t)cap_rows, cells;
    if (cap_rows > SIZE_MAX / 64 || groups > SIZE_MAX / 64 || nns > groups + 1 ||
        string_bytes > SIZE_MAX / 2 || !mem_mul_size(r, dim, &cells) ||
        !mem_mul_size(cells, sizeof(float), mat) || !mem_mul_size(r, sizeof(int64_t), ids)) {
        return false;
    }
    *tomb = (r + 63) / 64 * sizeof(uint64_t);
    *ns = (size_t)(nns ? nns : 1) * sizeof(mem_ns_range);
    *conv = (size_t)(groups ? groups : 1) * sizeof(mem_conv_range);
    *runs = MEM_DELTA_MAX_RUNS * sizeof(mem_delta_run);
    *mat = mem_round_page(*mat);
    return *mat != SIZE_MAX;
}

bool mem_snapshot_estimate(uint64_t rows, uint32_t dim, uint64_t groups, uint64_t string_bytes,
                           size_t *out) {
    size_t mat, ids, tomb, ns, conv, runs, total = sizeof(mem_snapshot);
    if (rows > UINT64_MAX / 2) {
        return false;
    }
    uint64_t cap = rows + mem_delta_capacity(rows);
    if (!sizes(cap, dim, groups, groups, string_bytes, &mat, &ids, &tomb, &ns, &conv, &runs)) {
        return false;
    }
    return mem_add_size(total, mat, &total) && mem_add_size(total, ids, &total) &&
           mem_add_size(total, tomb, &total) && mem_add_size(total, tomb, &total) && /* + sup */
           mem_add_size(total, ns, &total) && mem_add_size(total, conv, &total) &&
           mem_add_size(total, runs, &total) &&
           mem_add_size(total, (size_t)string_bytes + 1, &total) && (*out = total, true);
}

/* ------------------------------------------------------- alloc / free */

static void snapshot_free(mem_db *db, mem_snapshot *s) {
    if (s == NULL) {
        return;
    }
    for (uint32_t i = 0; i < db->nslots; i++) {
        if (s->backend_snap[i] != NULL) {
            db->slots[i].ops->release_snapshot(db->slots[i].state, s->backend_snap[i]);
        }
    }
    if (s->runs != NULL) {
        for (uint32_t i = 0; i < s->nruns; i++) {
            mem_tfree(&db->alloc, s->runs[i].ns, s->runs[i].names_alloc);
        }
    }
    mem_tfree(&db->alloc, s->matrix, s->matrix_alloc);
    mem_tfree(&db->alloc, s->chunk_ids, s->chunk_ids_alloc);
    mem_tfree(&db->alloc, s->tomb, s->tomb_alloc);
    mem_tfree(&db->alloc, s->sup, s->sup_alloc);
    mem_tfree(&db->alloc, s->ns, s->ns_alloc);
    mem_tfree(&db->alloc, s->conv, s->conv_alloc);
    mem_tfree(&db->alloc, s->strings, s->strings_alloc);
    mem_tfree(&db->alloc, s->runs, s->runs_alloc);
    mem_tfree(&db->alloc, s, sizeof *s);
}

/* Retires a snapshot that is no longer current: freed now if unpinned,
 * otherwise by the last mem_snapshot_unpin. Caller holds mu. */
static void retire(mem_db *db, mem_snapshot *s) {
    if (s == NULL) {
        return;
    }
    if (s->refs == 0) {
        snapshot_free(db, s);
    } else {
        s->retired = true;
    }
}

void mem_snapshot_unpin(mem_db *db, mem_snapshot *s) {
    if (--s->refs == 0 && s->retired) {
        snapshot_free(db, s);
    }
}

void mem_snapshot_drop(mem_db *db) {
    retire(db, db->snap);
    db->snap = NULL;
    db->dirty = true;
}

/* Allocates an empty snapshot for `base` base rows with at least
 * `min_delta` delta capacity. Returns MEM_ERR_RESOURCE if over budget. */
static mem_status snap_alloc(mem_db *db, uint64_t base, uint64_t min_delta, uint64_t groups,
                             uint64_t nns, uint64_t string_bytes, mem_snapshot **out,
                             mem_error *err) {
    const uint32_t dim = db->profile.present ? db->profile.dim : 1;
    uint64_t delta = mem_delta_capacity(base);
    if (delta < min_delta) {
        delta = min_delta;
    }
    uint64_t cap = base + delta;
    size_t mat, ids, tomb, ns, conv, runs;
    if (cap < base ||
        !sizes(cap, dim, groups, nns, string_bytes, &mat, &ids, &tomb, &ns, &conv, &runs)) {
        return mem_fail(err, MEM_ERR_RESOURCE, "snapshot size overflows");
    }
    mem_snapshot *s = mem_talloc(&db->alloc, sizeof *s);
    if (s == NULL) {
        goto budget;
    }
    s->rows = base;
    s->cap_rows = cap;
    s->dim = dim;
    s->matrix = mem_talloc_pages(&db->alloc, mat, &s->matrix_alloc);
    s->chunk_ids = mem_talloc(&db->alloc, ids);
    s->chunk_ids_alloc = s->chunk_ids ? ids : 0;
    s->tomb = mem_talloc(&db->alloc, tomb);
    s->tomb_alloc = s->tomb ? tomb : 0;
    s->sup = mem_talloc(&db->alloc, tomb);
    s->sup_alloc = s->sup ? tomb : 0;
    s->ns = mem_talloc(&db->alloc, ns);
    s->ns_alloc = s->ns ? ns : 0;
    s->conv = mem_talloc(&db->alloc, conv);
    s->conv_alloc = s->conv ? conv : 0;
    s->strings = mem_talloc(&db->alloc, (size_t)string_bytes + 1);
    s->strings_alloc = s->strings ? (size_t)string_bytes + 1 : 0;
    s->runs = mem_talloc(&db->alloc, runs);
    s->runs_alloc = s->runs ? runs : 0;
    if (s->matrix == NULL || s->chunk_ids == NULL || s->tomb == NULL || s->sup == NULL ||
        s->ns == NULL || s->conv == NULL || s->strings == NULL || s->runs == NULL) {
        snapshot_free(db, s);
        goto budget;
    }
    *out = s;
    return MEM_OK;
budget:;
    size_t est = 0;
    mem_snapshot_estimate(base, dim, groups, string_bytes, &est);
    return mem_fail(err, MEM_ERR_RESOURCE,
                    "snapshot of %llu vectors x %u dims (~%zu bytes incl. delta capacity) exceeds "
                    "native memory budget (%llu bytes, %llu in use)",
                    (unsigned long long)base, dim, est, (unsigned long long)db->alloc.budget,
                    (unsigned long long)db->alloc.current);
}

static void recount(mem_snapshot *s) {
    s->total_bytes = sizeof *s + s->matrix_alloc + s->chunk_ids_alloc +
                     s->tomb_alloc + s->sup_alloc + s->ns_alloc + s->conv_alloc + s->strings_alloc +
                     s->runs_alloc;
    for (uint32_t i = 0; i < s->nruns; i++) {
        s->total_bytes += s->runs[i].names_alloc;
    }
}

static mem_status load_backends(mem_db *db, mem_snapshot *s, mem_error *err) {
    char msg[200] = {0};
    mem_snapshot_view view = {
        .matrix = s->matrix,
        .matrix_alloc_bytes = s->matrix_alloc,
        .rows = s->cap_rows,
        .dim = s->dim,
    };
    for (uint32_t b = 0; b < db->nslots; b++) {
        mem_status st = db->slots[b].ops->load_snapshot(db->slots[b].state, &view,
                                                        &s->backend_snap[b], msg, sizeof msg);
        if (st != MEM_OK) {
            s->backend_snap[b] = NULL;
            return mem_fail(err, st, "backend %s: load snapshot failed: %s",
                            db->slots[b].caps.name, msg);
        }
    }
    return MEM_OK;
}

/* Installs s as the current snapshot (freeing any previous one). */
static void install(mem_db *db, mem_snapshot *s) {
    recount(s);
    retire(db, db->snap);
    db->snap = s;
    db->dirty = false;
    db->snap_groups = (uint64_t)s->conv_count + s->nruns;
    db->snap_string_bytes = s->strings_alloc;
}

/* --------------------------------------------------- rebuild from SQLite */

typedef struct group {
    size_t ns_off, conv_off; /* offsets into names arena */
    uint64_t count;
} group;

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
    "SELECT c.id, m.profile_id, m.dim, m.vector, e.superseded_by IS NOT NULL "
    "FROM embeddings m JOIN chunks c ON c.id = m.chunk_id JOIN events e ON e.pk = c.event_pk "
    "ORDER BY e.namespace, e.conversation_id, c.id";

static mem_status build(mem_db *db, mem_snapshot **out, mem_error *err) {
    mem_status st = MEM_OK;
    gbuf groups = {0}, names = {0};
    sqlite3_stmt *q = NULL;
    mem_snapshot *s = NULL;
    uint64_t rows = 0, ngroups = 0, nns = 0;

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
    const uint32_t dim = db->profile.present ? db->profile.dim : 1;
    if ((st = snap_alloc(db, rows, 0, ngroups, nns, names.len, &s, err)) != MEM_OK) {
        goto done;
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
        if (sqlite3_column_int(q, 4)) {
            s->sup[i >> 6] |= (uint64_t)1 << (i & 63);
            s->sup_count++;
        }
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
    if ((st = load_backends(db, s, err)) != MEM_OK) {
        goto done;
    }
    *out = s;
    s = NULL;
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
    install(db, s);
    db->rebuilds++;
    return MEM_OK;
}

/* ------------------------------------------------------------- lookup */

static const mem_ns_range *find_ns(const mem_snapshot *s, const char *ns) {
    uint32_t lo = 0, hi = s->ns_count;
    while (lo < hi) {
        uint32_t mid = lo + (hi - lo) / 2;
        int c = strcmp(s->ns[mid].name, ns);
        if (c == 0) return &s->ns[mid];
        if (c < 0) lo = mid + 1;
        else hi = mid;
    }
    return NULL;
}

static const mem_conv_range *find_conv(const mem_snapshot *s, const mem_ns_range *r,
                                       const char *cv) {
    uint32_t lo = r->conv_first, hi = r->conv_first + r->conv_count;
    while (lo < hi) {
        uint32_t mid = lo + (hi - lo) / 2;
        int c = strcmp(s->conv[mid].name, cv);
        if (c == 0) return &s->conv[mid];
        if (c < 0) lo = mid + 1;
        else hi = mid;
    }
    return NULL;
}

uint32_t mem_snapshot_ranges(const mem_snapshot *s, const char *ns, const char *conv,
                             mem_row_range *out, uint64_t *rows) {
    uint32_t n = 0;
    uint64_t total = 0;
    const mem_ns_range *nr = find_ns(s, ns);
    if (nr != NULL) {
        uint64_t lo = nr->lo, hi = nr->hi;
        if (conv != NULL) {
            const mem_conv_range *cr = find_conv(s, nr, conv);
            lo = cr ? cr->lo : 0;
            hi = cr ? cr->hi : 0;
        }
        if (hi > lo) {
            out[n++] = (mem_row_range){lo, hi};
            total += hi - lo;
        }
    }
    for (uint32_t i = 0; i < s->nruns; i++) {
        const mem_delta_run *r = &s->runs[i];
        if (strcmp(r->ns, ns) != 0 || (conv != NULL && strcmp(r->conv, conv) != 0)) {
            continue;
        }
        if (n > 0 && out[n - 1].hi == r->lo) {
            out[n - 1].hi = r->hi; /* adjacent runs of the same filter merge */
        } else {
            out[n++] = (mem_row_range){r->lo, r->hi};
        }
        total += r->hi - r->lo;
    }
    *rows = total;
    return n;
}

/* --------------------------------------------------------- compaction */

typedef struct segment {
    const char *ns, *conv;
    uint64_t lo, hi, live;
} segment;

static int seg_cmp(const void *a, const void *b) {
    const segment *x = a, *y = b;
    int c = strcmp(x->ns, y->ns);
    if (c == 0) c = strcmp(x->conv, y->conv);
    if (c == 0) c = x->lo < y->lo ? -1 : x->lo > y->lo;
    return c;
}

static uint64_t live_in(const mem_snapshot *s, uint64_t lo, uint64_t hi) {
    if (mem_tomb_count(s) == 0) {
        return hi - lo;
    }
    uint64_t n = 0;
    for (uint64_t i = lo; i < hi; i++) {
        n += !mem_tomb_get(s, i);
    }
    return n;
}

/* Merges base + delta - tombstones of db->snap into a new base in memory,
 * with at least `extra` delta capacity. Returns MEM_ERR_RESOURCE (old
 * snapshot untouched) if the transient duplicate does not fit. */
static mem_status compact(mem_db *db, uint64_t extra, mem_error *err) {
    mem_snapshot *old = db->snap;
    const uint32_t dim = old->dim;
    size_t nseg = (size_t)old->conv_count + old->nruns;
    segment *segs = calloc(nseg ? nseg : 1, sizeof *segs);
    if (segs == NULL) {
        return mem_fail(err, MEM_ERR_RESOURCE, "compaction: out of memory");
    }
    size_t k = 0;
    for (uint32_t n = 0; n < old->ns_count; n++) {
        const mem_ns_range *nr = &old->ns[n];
        for (uint32_t c = nr->conv_first; c < nr->conv_first + nr->conv_count; c++) {
            segs[k++] = (segment){nr->name, old->conv[c].name, old->conv[c].lo, old->conv[c].hi, 0};
        }
    }
    for (uint32_t r = 0; r < old->nruns; r++) {
        segs[k++] = (segment){old->runs[r].ns, old->runs[r].conv, old->runs[r].lo,
                              old->runs[r].hi, 0};
    }
    qsort(segs, nseg, sizeof *segs, seg_cmp);
    uint64_t live = 0, groups = 0, nns = 0, strbytes = 0;
    const segment *pg = NULL, *pn = NULL;
    for (size_t i = 0; i < nseg; i++) {
        segs[i].live = live_in(old, segs[i].lo, segs[i].hi);
        if (segs[i].live == 0) {
            continue;
        }
        live += segs[i].live;
        if (pn == NULL || strcmp(pn->ns, segs[i].ns) != 0) {
            nns++;
            strbytes += strlen(segs[i].ns) + 1;
            pn = &segs[i];
            pg = NULL;
        }
        if (pg == NULL || strcmp(pg->conv, segs[i].conv) != 0) {
            groups++;
            strbytes += strlen(segs[i].conv) + 1;
            pg = &segs[i];
        }
    }
    mem_snapshot *s = NULL;
    mem_status st = snap_alloc(db, live, extra, groups, nns, strbytes, &s, err);
    if (st != MEM_OK) {
        free(segs);
        return st;
    }
    size_t soff = 0;
    uint64_t row = 0;
    pg = pn = NULL;
    for (size_t i = 0; i < nseg; i++) {
        const segment *g = &segs[i];
        if (g->live == 0) {
            continue;
        }
        if (pn == NULL || strcmp(pn->ns, g->ns) != 0) {
            size_t l = strlen(g->ns) + 1;
            memcpy(s->strings + soff, g->ns, l);
            s->ns[s->ns_count++] = (mem_ns_range){
                .name = s->strings + soff, .lo = row, .hi = row, .conv_first = s->conv_count};
            soff += l;
            pn = g;
            pg = NULL;
        }
        if (pg == NULL || strcmp(pg->conv, g->conv) != 0) {
            size_t l = strlen(g->conv) + 1;
            memcpy(s->strings + soff, g->conv, l);
            s->conv[s->conv_count++] = (mem_conv_range){.name = s->strings + soff, .lo = row, .hi = row};
            s->ns[s->ns_count - 1].conv_count++;
            soff += l;
            pg = g;
        }
        for (uint64_t r = g->lo; r < g->hi; r++) {
            if (mem_tomb_count(old) > 0 && mem_tomb_get(old, r)) {
                continue;
            }
            memcpy(s->matrix + (size_t)row * dim, old->matrix + (size_t)r * dim,
                   (size_t)dim * sizeof(float));
            s->chunk_ids[row] = old->chunk_ids[r];
            if (mem_sup_count(old) > 0 && mem_sup_get(old, r)) {
                s->sup[row >> 6] |= (uint64_t)1 << (row & 63);
                s->sup_count++;
            }
            row++;
        }
        s->conv[s->conv_count - 1].hi = row;
        s->ns[s->ns_count - 1].hi = row;
    }
    free(segs);
#ifdef MEM_ENABLE_TEST_HOOKS
    if (db->debug_flags & MEM_DEBUG_CRASH_IN_COMPACTION) {
        _exit(78);
    }
#endif
    if ((st = load_backends(db, s, err)) != MEM_OK) {
        snapshot_free(db, s);
        return st;
    }
    install(db, s);
    db->compactions++;
    return MEM_OK;
}

/* Makes room for `rows` delta rows and `runs` new runs: compacts in memory,
 * or rebuilds from SQLite if the duplicate would not fit. *rebuilt is set
 * when the snapshot was rebuilt from SQLite (it then already contains every
 * committed row). */
static mem_status ensure_room(mem_db *db, uint64_t rows, uint32_t runs, bool *rebuilt,
                              mem_error *err) {
    mem_snapshot *s = db->snap;
    *rebuilt = false;
    if (s->rows + s->delta_rows + rows <= s->cap_rows && s->nruns + runs <= MEM_DELTA_MAX_RUNS) {
        return MEM_OK;
    }
    mem_error tmp = {{0}};
    mem_status st = compact(db, rows, &tmp);
    if (st == MEM_OK) {
        s = db->snap;
        if (s->rows + s->delta_rows + rows <= s->cap_rows && runs <= MEM_DELTA_MAX_RUNS) {
            return MEM_OK;
        }
    } else if (st != MEM_ERR_RESOURCE) {
        return mem_fail(err, st, "%s", tmp.message);
    }
    *rebuilt = true;
    return mem_snapshot_rebuild(db, err);
}

/* -------------------------------------------------------------- append */

mem_status mem_snapshot_append(mem_db *db, const mem_event_input *events, uint32_t count,
                               const mem_append_result *res, mem_error *err) {
    if (db->snap == NULL) {
        return mem_snapshot_rebuild(db, err);
    }
    uint64_t rows = 0;
    uint32_t runs = 0;
    const mem_event_input *prev = NULL;
    for (uint32_t i = 0; i < count; i++) {
        if (res[i].replayed || res[i].duplicate || events[i].chunk_count == 0) {
            continue;
        }
        rows += events[i].chunk_count;
        if (prev == NULL || strcmp(prev->namespace_, events[i].namespace_) != 0 ||
            strcmp(prev->conversation_id, events[i].conversation_id) != 0) {
            runs++;
        }
        prev = &events[i];
    }
    if (rows == 0) {
        return MEM_OK;
    }
    if (runs > MEM_DELTA_MAX_RUNS || rows > (uint64_t)UINT32_MAX) {
        return mem_snapshot_rebuild(db, err); /* very large mixed batch */
    }
    bool rebuilt = false;
    mem_status st = ensure_room(db, rows, runs, &rebuilt, err);
    if (st != MEM_OK || rebuilt) {
        return st;
    }
    mem_snapshot *s = db->snap;
    const uint32_t dim = s->dim;
    for (uint32_t i = 0; i < count; i++) {
        const mem_event_input *e = &events[i];
        if (res[i].replayed || res[i].duplicate || e->chunk_count == 0) {
            continue;
        }
        uint64_t at = s->rows + s->delta_rows;
        mem_delta_run *last = s->nruns ? &s->runs[s->nruns - 1] : NULL;
        if (last == NULL || last->hi != at || strcmp(last->ns, e->namespace_) != 0 ||
            strcmp(last->conv, e->conversation_id) != 0) {
            size_t nl = strlen(e->namespace_) + 1, cl = strlen(e->conversation_id) + 1;
            char *names = mem_talloc(&db->alloc, nl + cl);
            if (names == NULL) {
                mem_snapshot_drop(db);
                return mem_fail(err, MEM_ERR_RESOURCE, "delta run names exceed native budget");
            }
            memcpy(names, e->namespace_, nl);
            memcpy(names + nl, e->conversation_id, cl);
            last = &s->runs[s->nruns++];
            *last = (mem_delta_run){.ns = names, .conv = names + nl, .names_alloc = nl + cl,
                                    .lo = at, .hi = at};
            s->total_bytes += nl + cl;
        }
        for (uint32_t c = 0; c < e->chunk_count; c++) {
            float *row = s->matrix + (size_t)(at + c) * dim;
            if (!mem_normalize(e->chunks[c].vector, dim, row)) {
                mem_snapshot_drop(db); /* validated before commit; never expected */
                return mem_fail(err, MEM_ERR_INTERNAL, "delta normalization failed");
            }
            s->chunk_ids[at + c] = res[i].first_chunk_id + c;
        }
        s->delta_rows += e->chunk_count;
        last->hi = at + e->chunk_count;
    }
    db->snap_groups = (uint64_t)s->conv_count + s->nruns;
    db->delta_publishes++;
    return MEM_OK;
}

/* ---------------------------------------------------------- supersede */

static bool find_row(const mem_snapshot *s, uint64_t lo, uint64_t hi, int64_t id, uint64_t *row);

mem_status mem_snapshot_set_superseded(mem_db *db, const char *ns, const char *conv,
                                       const int64_t *chunk_ids, uint32_t n, bool on,
                                       mem_error *err) {
    mem_snapshot *s = db->snap;
    if (s == NULL || n == 0) {
        return MEM_OK; /* dirty index: the rebuild reads superseded_by from SQLite */
    }
    const mem_ns_range *nr = find_ns(s, ns);
    const mem_conv_range *cr = nr ? find_conv(s, nr, conv) : NULL;
    for (uint32_t i = 0; i < n; i++) {
        uint64_t row = 0;
        bool found = cr != NULL && find_row(s, cr->lo, cr->hi, chunk_ids[i], &row);
        for (uint32_t r = 0; !found && r < s->nruns; r++) {
            const mem_delta_run *run = &s->runs[r];
            if (strcmp(run->ns, ns) == 0 && strcmp(run->conv, conv) == 0) {
                found = find_row(s, run->lo, run->hi, chunk_ids[i], &row);
            }
        }
        if (!found) {
            mem_snapshot_drop(db);
            return mem_fail(err, MEM_ERR_INTERNAL, "superseded chunk %lld not in snapshot",
                            (long long)chunk_ids[i]);
        }
        uint64_t bit = (uint64_t)1 << (row & 63);
        bool was = mem_sup_get(s, row);
        if (on && !was) {
            __atomic_fetch_or(&s->sup[row >> 6], bit, __ATOMIC_RELAXED);
            __atomic_store_n(&s->sup_count, s->sup_count + 1, __ATOMIC_RELAXED);
        } else if (!on && was) {
            __atomic_fetch_and(&s->sup[row >> 6], ~bit, __ATOMIC_RELAXED);
            __atomic_store_n(&s->sup_count, s->sup_count - 1, __ATOMIC_RELAXED);
        }
    }
    return MEM_OK;
}

/* ----------------------------------------------------------- tombstone */

static bool find_row(const mem_snapshot *s, uint64_t lo, uint64_t hi, int64_t id, uint64_t *row) {
    while (lo < hi) {
        uint64_t mid = lo + (hi - lo) / 2;
        if (s->chunk_ids[mid] == id) {
            *row = mid;
            return true;
        }
        if (s->chunk_ids[mid] < id) lo = mid + 1;
        else hi = mid;
    }
    return false;
}

mem_status mem_snapshot_tombstone(mem_db *db, const char *ns, const char *conv,
                                  const int64_t *chunk_ids, uint32_t n, mem_error *err) {
    mem_snapshot *s = db->snap;
    if (s == NULL || n == 0) {
        return MEM_OK; /* dirty index is rebuilt from SQLite before any search */
    }
    const mem_ns_range *nr = find_ns(s, ns);
    const mem_conv_range *cr = nr ? find_conv(s, nr, conv) : NULL;
    for (uint32_t i = 0; i < n; i++) {
        uint64_t row = 0;
        bool found = cr != NULL && find_row(s, cr->lo, cr->hi, chunk_ids[i], &row);
        for (uint32_t r = 0; !found && r < s->nruns; r++) {
            const mem_delta_run *run = &s->runs[r];
            if (strcmp(run->ns, ns) == 0 && strcmp(run->conv, conv) == 0) {
                found = find_row(s, run->lo, run->hi, chunk_ids[i], &row);
            }
        }
        if (!found) {
            mem_snapshot_drop(db);
            return mem_fail(err, MEM_ERR_INTERNAL, "deleted chunk %lld not in snapshot",
                            (long long)chunk_ids[i]);
        }
        if (!mem_tomb_get(s, row)) {
            __atomic_fetch_or(&s->tomb[row >> 6], (uint64_t)1 << (row & 63), __ATOMIC_RELAXED);
            __atomic_store_n(&s->tomb_count, s->tomb_count + 1, __ATOMIC_RELAXED);
        }
    }
    uint64_t populated = s->rows + s->delta_rows;
    uint64_t limit = populated / 8 < MEM_DELTA_MIN_ROWS ? MEM_DELTA_MIN_ROWS : populated / 8;
    if (mem_tomb_count(s) > limit) {
        mem_error tmp = {{0}};
        mem_status st = compact(db, 0, &tmp);
        if (st == MEM_ERR_RESOURCE) {
            return mem_snapshot_rebuild(db, err);
        }
        if (st != MEM_OK) {
            return mem_fail(err, st, "%s", tmp.message);
        }
    }
    return MEM_OK;
}
