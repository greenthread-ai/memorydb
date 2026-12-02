#include <stdio.h>
#include <string.h>

#include "internal.h"

/* Versioned migrations. Index i upgrades user_version i -> i+1.
 * Never edit a shipped migration; append a new one. */
static const char *const k_migrations[] = {
    /* 1: initial schema */
    "CREATE TABLE meta ("
    "  key TEXT PRIMARY KEY,"
    "  value TEXT NOT NULL"
    ") STRICT;"
    "CREATE TABLE profiles ("
    "  id TEXT PRIMARY KEY,"
    "  dim INTEGER NOT NULL CHECK (dim BETWEEN 1 AND 4096),"
    "  provider TEXT NOT NULL,"
    "  model TEXT NOT NULL,"
    "  revision TEXT NOT NULL,"
    "  tokenizer TEXT NOT NULL,"
    "  normalization TEXT NOT NULL"
    ") STRICT;"
    "CREATE TABLE events ("
    "  pk INTEGER PRIMARY KEY AUTOINCREMENT,"
    "  namespace TEXT NOT NULL,"
    "  event_id TEXT NOT NULL,"
    "  conversation_id TEXT NOT NULL,"
    "  ordinal INTEGER NOT NULL,"
    "  role TEXT NOT NULL,"
    "  text BLOB NOT NULL,"
    "  created_at_ms INTEGER NOT NULL CHECK (created_at_ms >= 0),"
    "  metadata BLOB,"
    "  UNIQUE (namespace, event_id)"
    ") STRICT;"
    "CREATE INDEX events_by_conversation ON events (namespace, conversation_id, ordinal);"
    "CREATE TABLE chunks ("
    "  id INTEGER PRIMARY KEY AUTOINCREMENT,"
    "  event_pk INTEGER NOT NULL REFERENCES events (pk) ON DELETE CASCADE,"
    "  seq INTEGER NOT NULL,"
    "  byte_start INTEGER NOT NULL,"
    "  byte_end INTEGER NOT NULL,"
    "  token_count INTEGER NOT NULL,"
    "  tokenizer TEXT NOT NULL,"
    "  UNIQUE (event_pk, seq),"
    "  CHECK (byte_start >= 0 AND byte_end > byte_start),"
    "  CHECK (token_count BETWEEN 1 AND 256)"
    ") STRICT;"
    "CREATE TABLE embeddings ("
    "  chunk_id INTEGER PRIMARY KEY REFERENCES chunks (id) ON DELETE CASCADE,"
    "  profile_id TEXT NOT NULL REFERENCES profiles (id),"
    "  dim INTEGER NOT NULL,"
    "  vector BLOB NOT NULL"
    ") STRICT;",
    /* 2: lexical index over each chunk's exact text (BM25). Contentless:
     * the text stays only in events.text; rowid = chunks.id. Backfilled from
     * the stored byte spans (chunk offsets are on UTF-8 boundaries). */
    "CREATE VIRTUAL TABLE chunks_fts USING fts5("
    "  text, content='', contentless_delete=1,"
    "  tokenize='unicode61 remove_diacritics 2'"
    ");"
    "INSERT INTO chunks_fts (rowid, text) "
    "SELECT c.id, CAST(substr(e.text, c.byte_start + 1, c.byte_end - c.byte_start) AS TEXT) "
    "FROM chunks c JOIN events e ON e.pk = c.event_pk;",
    /* 3: supersede. A newer event in the same namespace can replace older
     * ones; deleting the newer event un-supersedes them (SET NULL). */
    "ALTER TABLE events ADD COLUMN superseded_by INTEGER "
    "  REFERENCES events (pk) ON DELETE SET NULL;"
    "CREATE INDEX events_superseded_by ON events (superseded_by) "
    "  WHERE superseded_by IS NOT NULL;",
    /* 4: hygiene. Per-event expiry (NULL = never), the writing identity for
     * quotas, per-writer daily byte usage (kept across deletes so deleting
     * does not refund the day's budget) and an exact-duplicate lookup. */
    "ALTER TABLE events ADD COLUMN expires_at_ms INTEGER CHECK (expires_at_ms > 0);"
    "ALTER TABLE events ADD COLUMN writer TEXT;"
    "CREATE INDEX events_expiry ON events (expires_at_ms) WHERE expires_at_ms IS NOT NULL;"
    "CREATE INDEX events_by_writer ON events (writer) WHERE writer IS NOT NULL;"
    "CREATE INDEX events_dedupe ON events (namespace, role, length(text));"
    "CREATE TABLE writer_usage ("
    "  writer TEXT NOT NULL,"
    "  day INTEGER NOT NULL,"
    "  bytes INTEGER NOT NULL,"
    "  PRIMARY KEY (writer, day)"
    ") STRICT, WITHOUT ROWID;",
};

#define MIGRATION_COUNT ((int)(sizeof k_migrations / sizeof k_migrations[0]))

static mem_status exec(mem_db *db, const char *sql, mem_error *err) {
    char *msg = NULL;
    int rc = sqlite3_exec(db->sql, sql, NULL, NULL, &msg);
    if (rc != SQLITE_OK) {
        mem_status st = mem_sqlite_status(rc);
        mem_set_err(err, "sqlite: %s", msg ? msg : sqlite3_errstr(rc));
        sqlite3_free(msg);
        return st == MEM_OK ? MEM_ERR_INTERNAL : st;
    }
    return MEM_OK;
}

static mem_status pragma_int(mem_db *db, const char *sql, int64_t *out, mem_error *err) {
    sqlite3_stmt *st = NULL;
    int rc = sqlite3_prepare_v2(db->sql, sql, -1, &st, NULL);
    if (rc == SQLITE_OK) {
        rc = sqlite3_step(st);
    }
    if (rc != SQLITE_ROW) {
        mem_set_err(err, "sqlite: %s", sqlite3_errmsg(db->sql));
        sqlite3_finalize(st);
        return MEM_ERR_IO;
    }
    *out = sqlite3_column_int64(st, 0);
    sqlite3_finalize(st);
    return MEM_OK;
}

static mem_status pragma_text_eq(mem_db *db, const char *sql, const char *want, mem_error *err) {
    sqlite3_stmt *st = NULL;
    int rc = sqlite3_prepare_v2(db->sql, sql, -1, &st, NULL);
    if (rc == SQLITE_OK) {
        rc = sqlite3_step(st);
    }
    if (rc != SQLITE_ROW) {
        mem_set_err(err, "sqlite: %s", sqlite3_errmsg(db->sql));
        sqlite3_finalize(st);
        return mem_sqlite_status(rc) == MEM_OK ? MEM_ERR_IO : mem_sqlite_status(rc);
    }
    const unsigned char *v = sqlite3_column_text(st, 0);
    bool ok = v != NULL && strcmp((const char *)v, want) == 0;
    sqlite3_finalize(st);
    if (!ok) {
        return mem_fail(err, MEM_ERR_IO, "pragma did not take effect: %s", sql);
    }
    return MEM_OK;
}

static mem_status migrate(mem_db *db, mem_error *err) {
    int64_t version = 0, app_id = 0, objects = 0;
    mem_status st;
    if ((st = pragma_int(db, "PRAGMA user_version", &version, err)) != MEM_OK ||
        (st = pragma_int(db, "PRAGMA application_id", &app_id, err)) != MEM_OK ||
        (st = pragma_int(db, "SELECT count(*) FROM sqlite_schema", &objects, err)) != MEM_OK) {
        return st;
    }
    if (app_id != 0 && app_id != MEM_APPLICATION_ID) {
        return mem_fail(err, MEM_ERR_INVALID, "not a memorydb database (application_id)");
    }
    if (app_id == 0 && (version != 0 || objects != 0)) {
        return mem_fail(err, MEM_ERR_INVALID, "not a memorydb database (foreign schema)");
    }
    if (version > MIGRATION_COUNT) {
        return mem_fail(err, MEM_ERR_UNAVAILABLE,
                        "database schema version %lld is newer than this library (%d)",
                        (long long)version, MIGRATION_COUNT);
    }
    for (int v = (int)version; v < MIGRATION_COUNT; v++) {
        if ((st = exec(db, "BEGIN IMMEDIATE", err)) != MEM_OK) {
            return st;
        }
        char tail[96];
        snprintf(tail, sizeof tail, "PRAGMA user_version = %d; PRAGMA application_id = %d;",
                 v + 1, MEM_APPLICATION_ID);
        if ((st = exec(db, k_migrations[v], err)) != MEM_OK ||
            (st = exec(db, tail, err)) != MEM_OK || (st = exec(db, "COMMIT", err)) != MEM_OK) {
            sqlite3_exec(db->sql, "ROLLBACK", NULL, NULL, NULL);
            return st;
        }
    }
    return MEM_OK;
}

static bool profile_valid(const mem_profile *p) {
    return p->id != NULL && mem_id_valid(p->id, MEM_MAX_ID_BYTES) && p->dim >= 1 &&
           p->dim <= MEM_MAX_DIM && mem_id_valid(p->provider, MEM_MAX_ID_BYTES) &&
           mem_id_valid(p->model, MEM_MAX_ID_BYTES) &&
           mem_id_valid(p->revision, MEM_MAX_ID_BYTES) &&
           mem_id_valid(p->tokenizer, MEM_MAX_ID_BYTES) &&
           mem_id_valid(p->normalization, MEM_MAX_ID_BYTES);
}

static bool col_eq(sqlite3_stmt *st, int col, const char *want) {
    const unsigned char *v = sqlite3_column_text(st, col);
    return v != NULL && strcmp((const char *)v, want) == 0;
}

static mem_status load_profile(mem_db *db, const mem_profile *want, mem_error *err) {
    sqlite3_stmt *st = NULL;
    int rc = sqlite3_prepare_v2(db->sql,
                                "SELECT id, dim, provider, model, revision, tokenizer, "
                                "normalization FROM profiles",
                                -1, &st, NULL);
    if (rc != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_IO, "sqlite: %s", sqlite3_errmsg(db->sql));
    }
    int rows = 0;
    mem_status out = MEM_OK;
    while ((rc = sqlite3_step(st)) == SQLITE_ROW) {
        rows++;
        const unsigned char *id = sqlite3_column_text(st, 0);
        int64_t dim = sqlite3_column_int64(st, 1);
        if (rows > 1 || id == NULL || !mem_id_valid((const char *)id, MEM_MAX_ID_BYTES) ||
            dim < 1 || dim > MEM_MAX_DIM) {
            out = mem_fail(err, MEM_ERR_CORRUPT, "malformed profiles table");
            break;
        }
        if (want != NULL &&
            !(col_eq(st, 0, want->id) && dim == want->dim && col_eq(st, 2, want->provider) &&
              col_eq(st, 3, want->model) && col_eq(st, 4, want->revision) &&
              col_eq(st, 5, want->tokenizer) && col_eq(st, 6, want->normalization))) {
            out = mem_fail(err, MEM_ERR_CONFLICT,
                           "embedding profile differs from the one stored in the database "
                           "(one profile per database)");
            break;
        }
        db->profile.present = true;
        snprintf(db->profile.id, sizeof db->profile.id, "%s", (const char *)id);
        db->profile.dim = (uint32_t)dim;
    }
    if (out == MEM_OK && rc != SQLITE_DONE) {
        out = mem_fail(err, MEM_ERR_IO, "sqlite: %s", sqlite3_errmsg(db->sql));
    }
    sqlite3_finalize(st);
    if (out != MEM_OK || rows > 0 || want == NULL) {
        return out;
    }

    rc = sqlite3_prepare_v2(db->sql,
                            "INSERT INTO profiles (id, dim, provider, model, revision, "
                            "tokenizer, normalization) VALUES (?,?,?,?,?,?,?)",
                            -1, &st, NULL);
    if (rc == SQLITE_OK) {
        sqlite3_bind_text(st, 1, want->id, -1, SQLITE_TRANSIENT);
        sqlite3_bind_int64(st, 2, want->dim);
        sqlite3_bind_text(st, 3, want->provider, -1, SQLITE_TRANSIENT);
        sqlite3_bind_text(st, 4, want->model, -1, SQLITE_TRANSIENT);
        sqlite3_bind_text(st, 5, want->revision, -1, SQLITE_TRANSIENT);
        sqlite3_bind_text(st, 6, want->tokenizer, -1, SQLITE_TRANSIENT);
        sqlite3_bind_text(st, 7, want->normalization, -1, SQLITE_TRANSIENT);
        rc = sqlite3_step(st);
    }
    sqlite3_finalize(st);
    if (rc != SQLITE_DONE) {
        return mem_fail(err, MEM_ERR_IO, "storing profile: %s", sqlite3_errmsg(db->sql));
    }
    db->profile.present = true;
    snprintf(db->profile.id, sizeof db->profile.id, "%s", want->id);
    db->profile.dim = want->dim;
    return MEM_OK;
}

mem_status mem_schema_open(mem_db *db, const mem_open_options *opts, mem_error *err) {
    if (opts->profile != NULL && !profile_valid(opts->profile)) {
        return mem_fail(err, MEM_ERR_INVALID, "invalid embedding profile");
    }
    int rc = sqlite3_open_v2(opts->path, &db->sql,
                             SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_FULLMUTEX |
                                 SQLITE_OPEN_EXRESCODE,
                             NULL);
    if (rc != SQLITE_OK) {
        return mem_fail(err, MEM_ERR_IO, "cannot open database: %s", sqlite3_errstr(rc));
    }
    sqlite3_busy_timeout(db->sql, opts->busy_timeout_ms ? (int)opts->busy_timeout_ms : 5000);
    sqlite3_db_config(db->sql, SQLITE_DBCONFIG_DQS_DDL, 0, NULL);
    sqlite3_db_config(db->sql, SQLITE_DBCONFIG_DQS_DML, 0, NULL);
    sqlite3_db_config(db->sql, SQLITE_DBCONFIG_TRUSTED_SCHEMA, 0, NULL);

    mem_status st;
    if ((st = pragma_text_eq(db, "PRAGMA journal_mode = WAL", "wal", err)) != MEM_OK ||
        (st = exec(db, "PRAGMA foreign_keys = ON", err)) != MEM_OK ||
        (st = exec(db, opts->synchronous_normal ? "PRAGMA synchronous = NORMAL"
                                                : "PRAGMA synchronous = FULL",
                   err)) != MEM_OK) {
        return st;
    }
    int64_t fk = 0;
    if ((st = pragma_int(db, "PRAGMA foreign_keys", &fk, err)) != MEM_OK) {
        return st;
    }
    if (fk != 1) {
        return mem_fail(err, MEM_ERR_INTERNAL, "foreign keys could not be enabled");
    }
    if ((st = migrate(db, err)) != MEM_OK) {
        return st;
    }
    return load_profile(db, opts->profile, err);
}
