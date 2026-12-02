# MemoryDB — V0.3 Goal Spec: retrieval quality and safe sharing

Status: in progress | Target: Apple Silicon M2 Air, 16 GB | Predecessors: V0 (`docs/goal-v0.md`), V0.1 (`docs/goal-v01.md`), V0.2 (`docs/goal-v02.md`)

## Objective

Make MemoryDB good enough to be the shared memory of real agents, not just a fast vector store. Retrieval quality gains hybrid search (SQLite FTS5/BM25 fused with exact dense search, so IDs, codes and names are found reliably), an optional local cross-encoder reranker served by llama.cpp, time awareness (a recency signal and explicit *supersede*, so newer facts replace older ones) and optional conversation context around each hit. Every quality change is measured on a pinned public long-memory benchmark as well as the existing fixture, with fixed metrics and same-run baselines, never tuned to the result. Safe sharing gains per-agent bearer tokens that bind identity, project scopes beside private and team, read-only agents, per-agent write quotas, time-to-live expiry and duplicate detection. All of it is exposed consistently through the HTTP API, gRPC, MCP and the Python SDK.

## Constraints

- All earlier constraints apply.
  - C17 engine owns persistence: FTS5 and supersede live in the engine, with versioned SQLite migrations; existing databases upgrade in place.
  - Go service owns providers and orchestration; one business-logic path for all front ends.
  - No Docker/Python/cloud for build and tests; loopback by default; no request text in logs.
- **Backward compatibility:**
  - Existing V0–V0.2 behaviour and defaults are unchanged unless a criterion says otherwise.
  - Dense-only search stays available (`mode=dense`).
  - With auth unconfigured, V0.2 behaviour is exactly preserved (single trust domain).
- **Fixed evaluation discipline:**
  - Metrics, datasets (pinned revision plus SHA-256) and comparison baselines are fixed in this spec before results are seen.
  - Every quality claim compares variants **in the same run** on identical data.
  - Targets below are hypotheses. Results are recorded as measured, met or not, and never re-scoped afterwards.
- **External models and data:** the reranker GGUF and the benchmark dataset are downloaded on demand into git-ignored directories, pinned by revision and hash.
  - Their licences are recorded in `LICENSE.md`'s third-party notes.
  - Datasets whose licence forbids redistribution are never committed.
- **Out of scope:** FP16/int8 and ANN (V0.4), replication/HA, hosted deployment, GUI.

## Acceptance criteria

### Phase 1 — Hybrid lexical + dense search
- [x] Engine keeps an FTS5 index of every chunk's exact text.
  - Rowid = chunk ID; tokenizer `unicode61 remove_diacritics 2`.
  - Maintained in the same transaction as append and delete.
  - Migration v2 backfills existing databases.
  - A rebuild from SQLite reproduces it.
- [x] Search modes `dense` | `lexical` | `hybrid`.
  - Namespace and conversation filters applied **before** ranking in every mode.
  - Lexical: BM25 over FTS5, user text safely quoted (no FTS query-syntax injection).
  - Hybrid: reciprocal rank fusion (k = 60) of the dense and lexical top-N (N = max(50, 5·k)), deterministic tie-break by chunk ID.
  - The C ABI gains the query text and mode, with an ABI version bump.
- [x] Exposure and defaults:
  - HTTP, gRPC, Python SDK and MCP `recall` expose `mode`.
  - **Text queries default to `hybrid`**; vector-only queries are `dense`.
  - Results report per-hit dense and lexical ranks/scores.
- [x] Tests:
  - correctness of each mode against a brute-force reference (lexical via a direct FTS5 query, fusion recomputed in the test);
  - filter-before-rank isolation;
  - FTS syntax injection;
  - migration of a V0.2 database;
  - transactional consistency under crash and publish failure;
  - `make test`, `sanitize`, `tsan` and `test-metal` all pass.

### Phase 2 — Recency, supersede and conversation context
- [x] `remember` / append can **supersede** earlier events (`supersedes: [event_id…]`, same namespace).
  - Superseded events stay stored, exact bytes intact, but are excluded from recall by default (`include_superseded` to opt in).
  - The chain is visible in results (`superseded_by`).
  - Engine column plus migration.
- [x] Optional **recency** ranking.
  - `recency_half_life` (duration; off by default).
  - Final score = relevance × 2^(−age/half-life), applied after fusion and reranking.
  - Recall always returns `created_at`.
- [x] Optional **context window**: `context = n` returns up to n preceding and n following events of each hit's conversation (by ordinal, same namespace), marked as context, not hits.
- [x] Exposed in HTTP, gRPC, SDK and MCP (`remember.supersedes`, `recall.recency_half_life`, `recall.context`). Tests for each, including supersede across a restart and namespace isolation of the context window.

### Phase 3 — Optional reranker
- [x] `scripts/rerank-server.sh` runs llama-server in reranking mode on loopback, with a pinned rerank GGUF (revision plus SHA-256), mirroring `embed-server.sh`.
- [x] Go provider (`MEMORY_RERANK_PROVIDER=llamacpp`, URL, model, revision verified against the served file like embeddings):
  - reranks the top `rerank_candidates` (default 30) of a text query;
  - `rerank` per request (default on when a reranker is configured);
  - timings reported separately;
  - provider failure gives a clear error, never silently skipped.
- [x] Exposed in HTTP, gRPC, SDK and MCP. Tests use a fake reranker plus a live test against the real one when running.

### Phase 4 — Public long-memory evaluation
- [x] `bench/longmem` (`make bench-longmem`): a pinned public long-term-conversational-memory benchmark (LongMemEval, or an equivalent with per-question evidence labels).
  - Downloaded on demand with revision plus SHA-256; licence recorded; not committed unless the licence allows.
  - Each question's history sessions are ingested **as raw events** (every turn verbatim) into a namespace per question.
  - Retrieval is scored against the evidence labels.
- [x] Fixed metrics: Recall@1/5/10, NDCG@10 and MRR, overall and per question type. Variants measured **in one run on identical ingested data**:
  1. dense
  2. lexical
  3. hybrid
  4. hybrid + rerank
  5. hybrid + rerank + recency (fixed half-life of 30 days)
- [x] The same variants run on the existing `fixtures/real` suite.
- [x] Results go to `bench/results/<run-id>-longmem/` and a new section in `docs/decision.md` (V0 gates unchanged).
- [x] **Hypotheses**, recorded as met or not:
  - hybrid ≥ dense on Recall@5 (LongMemEval);
  - hybrid + rerank > hybrid on Recall@1 (LongMemEval);
  - no variant regresses `fixtures/real` Recall@10 below 1.0 or MRR by more than 0.02 vs dense.
- **Fixed evaluation design** (recorded 2026-12-02, before any result was seen):
  - **Dataset:** LongMemEval, cleaned release: `xiaowu0162/longmemeval-cleaned` at revision `98d7416c24c778c2fee6e6f3006e7a073259d48f`, file `longmemeval_s_cleaned.json`, SHA-256 `d6f21ea9d60a0d56f34a05b609c79c88a451d2ae03597821ea3d5a9678c3a442`, MIT licence. Downloaded on demand into `bench/data/longmem/`, not committed (277 MB).
  - **Subset:** the full S set is ~47M tokens of unique text (hours of local embedding at the measured ~7k tokens/s). Use a stratified, seeded subset of **10 questions per question type × 6 types = 60 questions**, seed `20261202`.
    - Excluded: abstention questions (`_abs`) and questions without `answer_session_ids`.
    - Selection is the first 10 per type after a deterministic shuffle (SHA-256 of seed + question_id).
    - The selected IDs are written into the results.
  - **Ingestion:** each haystack turn becomes one raw event, verbatim, in namespace `q/<question_id>`.
    - conversation = session id; ordinal = turn index; role as given.
    - created_at = session date (UTC) + turn index in seconds.
    - Chunked by the model tokenizer (≤ 256 tokens) and embedded with nomic-embed-text-v1.5 (the pinned GGUF). An embedding cache keyed by text hash is allowed; it changes cost, not results.
  - **Variants,** in one run on the same database, k = 10, default 30 rerank candidates:
    1. dense
    2. lexical
    3. hybrid
    4. hybrid + rerank (bge-reranker-v2-m3)
    5. hybrid + rerank + recency (half-life 30 days, "now" = the question date)
  - **Metrics:**
    - **Primary, session level.** Hits are mapped to distinct sessions in rank order; relevant = a session in `answer_session_ids`.
      - Recall@1/5/10 = at least one relevant session in the top k (recall_any).
      - NDCG@10 with binary relevance, ideal = min(#relevant, 10).
      - MRR within the top 10.
      - Supplementary: recall_all@5/10.
    - **Secondary, turn level:** the same metrics over distinct events, relevant = a turn with `has_answer`, for questions that have such turns.
    - Everything is reported overall and per question type.
  - **Hypotheses** (evaluated mechanically on the primary metrics):
    - **H1:** hybrid Recall@5 ≥ dense Recall@5.
    - **H2:** hybrid+rerank Recall@1 > hybrid Recall@1.
    - **H3 (`fixtures/real`, same 5 variants):** every variant has Recall@10 = 1.0 and MRR ≥ dense MRR − 0.02.

### Phase 5 — Authentication, project scope, read-only agents
- [x] Optional token file `MEMORY_AUTH_FILE` (TOML or JSON). Each entry: token SHA-256 (tokens never stored in plain text), agent name, team, projects[], read-only flag.
  - When configured, every HTTP/gRPC/MCP request needs `Authorization: Bearer <token>`.
  - Identity comes from the token, and a conflicting `X-Memory-Agent` is rejected.
  - Comparisons are constant time.
  - `memoryctl token add|list|revoke` manages the file and prints a new token once.
- [x] Scopes: `private` (`agent/<name>`), `team` (`team/<team>` from the token, or `MEMORY_MCP_TEAM` when auth is off), and **`project`** (`project/<p>`, only projects listed for the agent).
  - Read-only agents cannot remember or forget (permission error).
  - The raw HTTP/gRPC API enforces the same namespace authorisation when auth is on.
- [x] ~~Non-loopback only with auth+TLS~~ **Amended by user 2026-12-02:** insecure is the default. Non-loopback listeners are allowed without auth/TLS, and memoryd prints an `INSECURE` notice to stdout at startup (a `WARNING` naming the exposed addresses when beyond loopback; nothing when auth+TLS are configured). `MEMORY_REQUIRE_SECURE=1` restores the strict gate (non-loopback needs auth+TLS). Malformed addresses are always rejected. Tested in `internal/config` and `scripts/smoke.sh`.
- [x] Tests:
  - token validation;
  - cross-agent/team/project isolation over HTTP, gRPC and MCP;
  - read-only enforcement;
  - header spoof rejected;
  - auth-off unchanged.

### Phase 6 — Memory hygiene
- [x] Per-agent quotas (when auth is on: from the token entry; else global defaults): maximum remembered bytes per day and maximum live events. Exceeding them gives 429 / `RESOURCE_EXHAUSTED` with a clear message.
- [x] Time-to-live: `ttl` on remember (or a per-scope default). Expired events are deleted by a background sweeper through the normal delete path (tombstones, transactional) and never returned after expiry.
- [x] Exact-duplicate detection within a namespace: same text and author → returns the existing `event_id` (`duplicate: true`) instead of storing again.
- [x] Tests for quotas, TTL expiry (with an injectable clock) and duplicates. `make verify` passes.

### Phase 6b — User decisions (2026-12-02), implement after Phase 6
- [x] **Default search mode is dense** for text queries in HTTP, gRPC, MCP `recall` and the SDK. `mode=hybrid|lexical` stays available. H3 stays recorded as not met; any later hybrid tuning (dense-weighted RRF, stop words) needs a fresh run of both suites before it can become the default again.
- [x] **With auth on, global `Stats` counters are admin-only.** Non-admin tokens still get the backend and profile fields (MCP `memory_stats` keeps working) plus counts for their own namespaces. Test it.
- [x] **The team namespace is `team/<name>` in both modes.** With auth off, `<name>` is `MEMORY_MCP_TEAM` (default `team`, giving `team/team`). Turning auth on with a matching token team then keeps team notes reachable. Assume existing V0.2 team notes are demo data: note the change in the README. Add a `memoryctl` move command only if the user asks.
- [ ] **Security stays opt-in; the default just works.** No token file, no TLS, loopback only. The README gets a "Securing MemoryDB" section covering:
  - when you need security;
  - creating tokens (`memoryctl token add`);
  - setting `MEMORY_AUTH_FILE`;
  - scopes and read-only agents;
  - TLS cert and key;
  - listening beyond loopback;
  - a clear statement that auth plus TLS are essential for distributed or production deployments.

### Phase 7 — Docs and final verification
- [ ] README: search modes, rerank and recency, supersede, context, auth/tokens/scopes, quotas/TTL, and the long-memory evaluation results with their limits.
- [ ] The full Verify block passes on a quiet machine. `make demo-mcp` is re-run with auth on (two tokens, project scope) and recorded in `docs/mcp-demo.md`.

## Verify

```sh
make doctor && make build && make test && make sanitize && make tsan && make test-metal && make verify && make sdk-test
# Quality evaluation (needs embed + rerank servers; downloads the pinned dataset once):
scripts/embed-server.sh start && scripts/rerank-server.sh start && make bench-real && make bench-longmem && make report
# Live agents (needs klaudia + model credentials):
make demo-mcp
```

## Progress

- [x] Phase 1 — Hybrid lexical (FTS5/BM25) + dense search with RRF; modes; migration; tests
- [x] Phase 2 — Supersede, recency ranking, conversation context window
- [x] Phase 3 — Optional llama.cpp reranker provider + rerank-server script
- [x] Phase 4 — Public long-memory evaluation (pinned dataset), fixed variants in one run, decision section
- [x] Phase 5 — Bearer-token auth, project scope, read-only agents, TLS gate for non-loopback
- [x] Phase 6 — Quotas, TTL sweeper, duplicate detection
- [ ] Phase 6b — User decisions: dense default, admin-only global stats, `team/<name>` in both modes, security docs
- [ ] Phase 7 — README, quiet-machine Verify, `demo-mcp` with auth recorded

### Status at loop stop (after 8daff76)

- **Accomplished this run:**
  - 77f6b22: Go module renamed to `github.com/greenthread-ai/memorydb` (go.mod, imports, proto `go_package`, regenerated `memory.pb.go`, Makefile `GOPKG`). Historical paths in `bench/results/*.json` were deliberately left as they are.
  - Phase 5 completed:
    - 1886355: checkpoint.
    - c8ea4a0: config/TLS gate, memoryd auth+TLS wiring, `memoryctl token add|list|revoke`, HTTPS+gRPC isolation test.
    - 0917dd7: MCP auth tests.
  - Phase 6, engine half: 9ed0227 (ABI 8, schema 4, `tests/c/test_hygiene.c`). `make test`, `sanitize` and `tsan` all passed at that commit.
- **Phase 6 done** (a56a0bc, `make verify` OK): see Phase 6 progress in Notes.
- **Remaining:**
  - Phase 6 service wiring and tests (see "Next step" at the end of Notes), then `make verify`.
  - Phase 7: README; the full Verify block on a quiet machine; `make demo-mcp` with auth on (two tokens, project scope) recorded in `docs/mcp-demo.md`.
- **Blockers:** none technical.
- **User decisions (2026-12-02):** all three accepted; see Phase 6b. Security stays off by default with documentation on enabling it.
  - Insecure-by-default decided and implemented (see the amended Phase 5 item). The README trust-model bullets and env table were updated; the full "Securing MemoryDB" section is still Phase 6b.
- **Phase 6b code done** (e73ba9d): dense default (service `searchMode`, MCP `recall`, proto and SDK docs; tests updated); global `Stats` under auth for non-admins returns only dim/profile/backend/abi with `redacted: true` (proto field 27; tested in `cmd/memoryd/auth_test.go`); MCP team namespace `team/<name>` with auth off (`MEMORY_MCP_TEAM` must be a valid name); the demo script and README env table were updated. `make test` and `make sdk-test` pass.
- **Single best next step:** the README pass, which closes the last Phase 6b item and the Phase 7 README item together. It needs:
  - search modes (dense default; hybrid/lexical; rerank; recency; supersede; context);
  - a "Securing MemoryDB" section (opt-in auth, tokens, scopes, read-only, TLS, `MEMORY_REQUIRE_SECURE`, production warning);
  - quotas, TTL and dedupe;
  - the evaluation results with H3 not met.
  Then re-run `make demo-mcp` with auth on and record it in `docs/mcp-demo.md`; then the quiet-machine Verify block.

### Notes

- **Stale-fact warning:** the first engine bullet below says the schema has one migration; that is historical. The schema is now at `user_version` 4 and the ABI at v8.

- **Starting point:** V0.2 complete at 621da40; licence and gitignore in b6117b5; the V0.2 spec is archived as `docs/goal-v02.md`.
- **Engine facts:**
  - The schema has one migration (`src/core/schema.c`, `k_migrations`, `user_version` = 1). FTS5 is already compiled into the vendored SQLite (`-DSQLITE_ENABLE_FTS5`).
  - Chunks store byte offsets into `events.text`; the FTS content is the chunk span.
  - Search runs: pin snapshot, score (batched), top-k, hydrate on a pooled read connection. Lexical candidates come from SQLite on the read connection, filtered by namespace and conversation through a join.
- **Local llama.cpp build:** `llama-server --help` lists `--reranking`/`--rerank` and `--pooling rank`. Verify the endpoint (`/v1/rerank`) and pick a pinned GGUF reranker (e.g. bge-reranker-v2-m3) in Phase 3.
- **Phase 1 engine done (9f3d3d8):**
  - Migration v2 adds `chunks_fts` (contentless FTS5 with deletes, backfilled).
  - Index rows are maintained in the append/delete transactions.
  - Modes dense/lexical/hybrid in `mem_search_request`, ABI v5. Old-ABI callers fall back to dense.
  - Lexical BM25 runs on the reader pool, with namespace and conversation joined before ranking.
  - Hybrid is reciprocal rank fusion (k=60, N=max(50,5k)).
  - Per-hit `dense_rank`/`lexical_rank`/`dense_score`/`lexical_score`; `timings.lexical_ns`.
  - `tests/c/test_lexical.c` (6,409 checks) is in `make test` and `sanitize`. All suites pass, including tsan and test-metal.
  - Note: BM25 corpus statistics (IDF) are global to the database, not per namespace; only the ranked candidate set is per namespace.
- **Build fix (same commit):** the Makefile exports `CGO_CFLAGS` with a hash of `include/memory.h`. Go's cache ignored the header change and the binding read hits with the old layout (segfault). Use make targets for Go builds.
- **Phase 1 exposure done (30ddebc):**
  - Proto `SearchRequest.mode` is a plain string (dense|lexical|hybrid, friendly for HTTP JSON), plus `query_text` (lexical text beside a precomputed vector) and `SearchResponse.mode`.
  - Hits carry dense/lexical rank and score; timings carry `lexical_ns`.
  - Service defaults: text → hybrid, vector → dense (hybrid if `query_text` is given).
  - Text is embedded only when the mode needs a vector, so **lexical works with no embedding provider**.
  - MCP `recall.mode` defaults to hybrid; SDK `recall(mode=, query_text=)`.
  - Tests at every layer; the full suite passes.
- **Phase 1 complete.**
- **Phase 2 supersede (engine) done (ff90512):**
  - Migration v3 `events.superseded_by` (ON DELETE SET NULL, so deleting the newer event un-supersedes).
  - `mem_event_input.supersedes[]` is set in the append transaction; replays verify; an unknown target returns NOT_FOUND and rolls back the batch.
  - A snapshot `sup` bitmap mirrors tombstones: set after commit, rebuilt from SQLite, kept through compaction, cleared on delete of the newer event.
  - Search hides superseded events in every mode; `include_superseded` opts in (per batch member); hits carry `superseded_by`.
  - ABI v6. `tests/c/test_supersede.c` (265 checks on cpu-ref/cpu/metal, plus a mixed-filter concurrency test) is in test, sanitize and tsan.
  - `test_lexical`'s migration test now builds a genuine schema-1 database (frozen v1 DDL plus data copy).
- **Phase 2 done (see the git log for "V0.3 Phase 2"):**
  - `mem_conversation_window` (ABI v7).
  - Recency is applied in the service after fusion (so it can follow Phase 3 reranking), over-fetching max(50,5k) candidates; `Hit.relevance` keeps the pre-recency score.
  - Context per hit; `supersedes` / `include_superseded` everywhere.
  - Tests at C, binding, service (injectable clock), gRPC, MCP and SDK level; the full suite passes.
  - Caveat: recency multiplies the relevance, so a negative relevance (possible for dense cosine) moves toward 0 with age. Documented in the proto comment; only matters for anti-correlated hits.
- **Phase 3 done (326e9d3):**
  - `scripts/rerank-server.sh` on :8095 serves bge-reranker-v2-m3 Q8_0 (pinned, SHA-256 verified, Apache-2.0).
  - `internal/rerank` llamacpp provider.
  - The service reranks the top `rerank_candidates` (default 30, at least k). Relevance is sigmoid(logit) before recency; `rerank_score` keeps the logit.
  - No native slot is held during the provider call. Exposed in proto, HTTP, gRPC, MCP and SDK.
  - Live check with both real servers: the correct order, in 50 ms.
  - Both model servers are stopped after the run.
- **Phase 4 done (harness 3d0ef09, duplicate-session fix a0c074b, results and decision 9480ab6):**
  - Official run `bench/results/20261202T011102Z-a0c074b-longmem` (60 questions, 29,866 turns, 45,521 chunks, 19 min); `docs/decision.md` has a long-memory section.
  - **H1 met:** session R@5 is 1.0 for both dense and hybrid, a ceiling effect, so it doesn't discriminate.
  - **H2 met:** session R@1 0.917 → 0.967 with rerank.
  - **H3 NOT met:** on fixtures/real, hybrid R@10 0.848 and lexical 0.667 fall below dense 1.000; hybrid+rerank 1.000.
  - **Other findings:**
    - Rerank lowers turn-level R@1 (0.550 → 0.417).
    - Rerank costs p50 2.4 s vs 24 ms for hybrid.
    - Lexical alone is weak on preference questions (session R@5 0.60).
  - **Duplicate sessions:** 13/500 LongMemEval haystacks repeat a session with the same content and another date. Both occurrences are ingested (an ingestion fix, not a design change).
- **Product consequence to raise with the user (do not re-scope H3):** text queries default to hybrid (Phase 1), which helps on LongMemEval but hurts small memories like `fixtures/real`. The likely cause is that OR-ing every query word, including stop words, gives noisy lexical candidates in tiny namespaces.
  - Options for a later, separately measured change: drop stop words or require at least k matching terms in the lexical query, or weight RRF towards dense, or keep the dense default.
  - Any such change needs a fresh evaluation run.
- **Phase 5 progress:**
  - Checkpoint 1886355: `internal/auth` (JSON token file, SHA-256 only, constant-time compare, reload on change, `mdb_` tokens), service `authorize` (401/403; read-only cannot write; namespaces `agent/<a>`, `team/<t>`, listed `project/<p>` only; backup admin-only), HTTP bearer middleware on `/v1` and `/mcp` (health exempt), gRPC `AuthInterceptor`, MCP identity from the token with `X-Memory-Agent`/path conflicts rejected, scopes private|team|project|all.
  - c8ea4a0: config `MEMORY_AUTH_FILE`, `MEMORY_TLS_CERT`/`KEY` (pair required; non-loopback only with auth+TLS, tested); memoryd opens the store, serves HTTPS and gRPC TLS, logs auth/tls; `memoryctl token add|list|revoke` (`-file` or `$MEMORY_AUTH_FILE`, prints token once, list shows a 12-hex id, revoke by `-id` prefix or `-agent`); `cmd/memoryd/auth_test.go` checks HTTPS+gRPC isolation (agent/team/project), read-only, 401s, admin-only backup, health exempt.
  - Decision: global `Stats` stays open to any authenticated caller (aggregate counters only; MCP `stats` uses it for backend/profile).
  - 0917dd7: `internal/mcpapi/auth_test.go` — token identity, conflicting header/path 403, no/unknown token 401, team from token (configured MCP team ignored), listed-project only, scope `all` = private+team+listed projects, read-only remember/forget denied, cross-team forget cannot reach another team; auth-off unchanged.
  - Decision: with auth off the team namespace stays `MEMORY_MCP_TEAM` verbatim (default `team`, as in V0.2) so existing team notes remain reachable; with auth on it is `team/<team>` from the token. JSON only (no TOML) for the token file.
- **Phase 6 progress:**
  - 9ed0227 engine (ABI 8, schema 4): `mem_event_input.expires_at_ms`; `mem_append_ex(opts)` with `writer`, `now_ms`, `max_events`, `max_bytes_per_day`, `dedupe`; `mem_append_result.duplicate`/`duplicate_of`; `mem_delete_expired(now, max, &deleted, &next_expiry)` (normal delete path); `mem_writer_usage`. Dedupe = same namespace + role (MCP author) + exact text, live (not superseded/expired), via index `(namespace, role, length(text))`; events with supersedes never dedupe; replay by id wins. Quotas are checked inside the append transaction (batch all-or-nothing, concurrent writers cannot overshoot, MEM_ERR_RESOURCE); bytes/day per UTC day in `writer_usage` (deletes do not refund), max events = writer's stored events. `tests/c/test_hygiene.c` (also under sanitize and tsan).
  - Design for expiry visibility: the service keeps the earliest expiry (from `mem_delete_expired`'s `next_expiry_ms` and appends) and sweeps synchronously before any search/context when `now >= next`, plus a periodic background sweeper — so expired events are never returned through the service.
  - a56a0bc service wiring: binding `AppendWith(AppendOptions)`, `Event.ExpiresAtMs`, `AppendResult.Duplicate/DuplicateOf`, `DeleteExpired`, `WriterUsage`. Service: writer = token agent (auth on) or `service.WithWriter` (MCP with auth off); raw API with auth off has no writer and no quota. Quotas come from `MEMORY_QUOTA_MAX_EVENTS` and `MEMORY_QUOTA_BYTES_PER_DAY`, overridden by a token entry's non-zero `max_events`/`max_bytes_per_day`; exceeding one gives KindResource → HTTP 429 / gRPC RESOURCE_EXHAUSTED. Proto adds `Event.ttl_seconds` (bounded at 100 years), `AppendRequest.dedupe` and `AppendResult.duplicate`/`duplicate_of`. Expiry: `Options.Now` clock; the next expiry is tracked under a mutex; `Search` sweeps first whenever it is due, so expired events are never returned (tested at the exact millisecond); `RunSweeper` runs every `MEMORY_TTL_SWEEP_INTERVAL` (default 1m). MCP `remember` always dedupes and returns `duplicate: true` with the existing id; it takes `ttl_days`. SDK: `token=`, `ttl_seconds`, `dedupe`, `RememberResult.duplicate`, `Unauthenticated`/`PermissionDenied`, and quota 429s are not retried. Tests are in binding `TestHygiene`, `internal/service/hygiene_test.go` (fake clock, sweeper, quotas incl. token override), `httpapi/hygiene_test.go` (429 JSON), mcpapi `TestRememberDedupeTTLQuota` and SDK `test_dedupe_and_ttl` + `AuthServerTest`.
  - Known trade-off: dedupe runs after embedding, so a duplicate still costs one embed call.
