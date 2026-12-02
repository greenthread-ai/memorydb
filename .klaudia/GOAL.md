# MemoryDB — V0.3 Goal Spec: retrieval quality and safe sharing

Status: complete (2026-12-02, see Progress) | Target: Apple Silicon M2 Air, 16 GB | Predecessors: V0 (`docs/goal-v0.md`), V0.1 (`docs/goal-v01.md`), V0.2 (`docs/goal-v02.md`)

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
  - *Amended by user decisions (2026-12-02, Phase 6b):* the default search mode is dense; with auth off the team namespace is `team/<MEMORY_MCP_TEAM>`; non-loopback listeners are allowed with a stdout warning (`MEMORY_REQUIRE_SECURE=1` restores the gate).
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
    - *Amended 2026-12-02 (Phase 6b, user decision after H3 was not met):* the default is now `dense` for all queries; hybrid is opt-in.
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
- [x] **Security stays opt-in; the default just works.** No token file, no TLS, loopback only. The README gets a "Securing MemoryDB" section covering:
  - when you need security;
  - creating tokens (`memoryctl token add`);
  - setting `MEMORY_AUTH_FILE`;
  - scopes and read-only agents;
  - TLS cert and key;
  - listening beyond loopback;
  - a clear statement that auth plus TLS are essential for distributed or production deployments.

### Phase 7 — Docs and final verification
- [x] README: search modes, rerank and recency, supersede, context, auth/tokens/scopes, quotas/TTL, and the long-memory evaluation results with their limits.
- [x] The full Verify block passes on a quiet machine. `make demo-mcp` is re-run with auth on (two tokens, project scope) and recorded in `docs/mcp-demo.md`.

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
- [x] Phase 6b — User decisions: dense default, admin-only global stats, `team/<name>` in both modes, security docs
- [x] Phase 7 — README, quiet-machine Verify, `demo-mcp` with auth recorded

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
- **README done** (0e21983):
  - V0.3 summary;
  - MCP tools table (project scope, `supersedes`, `ttl_days`, duplicate, recall options);
  - new sections: Retrieval (modes, rerank, recency, supersede, context, why dense is the default), Securing MemoryDB (opt-in tokens, scopes, read-only, admin, MCP headers, TLS, `MEMORY_REQUIRE_SECURE`, production warning), Memory hygiene, and Long-memory evaluation (table, H1–H3, limits);
  - env table (rerank, quota and sweep vars), error table (401/403), SDK options and layout.
- **demo-mcp with auth done** (4590ea9):
  - two `memoryctl` tokens (team core, project apollo); klaudia agents send only `Authorization`;
  - checks: 403 cross-agent and 401 no-token over HTTP, project-scope sharing, no tokens in the log;
  - live PASS recorded in `docs/mcp-demo.md` (klaudia 2.1.66, claude-opus-5-5). The embed server was stopped afterwards.
- **Final verification done** (cda7d5c, 2026-12-02, M2 Air on AC power):
  - **Correctness, all pass:** `make doctor build test sanitize tsan test-metal verify sdk-test` (`verify: OK`; 16 SDK tests).
  - **Quality:** embed and rerank servers started; `bench-real` and `bench-longmem` re-run; `make report` regenerated `docs/decision.md`; servers stopped afterwards. Every quality number reproduced the first run exactly (H1 met at the ceiling, H2 met, H3 not met); only latencies moved (rerank p50 2.1 s vs 2.4 s). V0 verdict unchanged: ITERATE (provisional).
  - `make demo-mcp` with auth passed at 4590ea9. Only docs and results changed after it.
  - **Caveat (quiet machine):** the machine was idle apart from a browser and the desktop (load average about 1.8–2.5). The correctness checks do not depend on load; the reported latencies are from that state and are informational.
  - **Caveat (stale benchmark):** the report notes that the V0 performance matrix (`make bench`, run a6ff59c) predates the V0.3 code changes. Re-running it is outside this spec's Verify block.
- **Independent review (2026-12-02):** every spec-body item was rechecked against code and tests. Two follow-ups:
  - The LongMemEval dataset licence (MIT) was missing from LICENSE.md's third-party notes, which the constraints require; it has been added.
  - Notes recorded where the spec says "or": the token file is JSON only (spec: TOML or JSON); TTL is per remember/event with no per-scope default; `max_events` counts the writer's stored events, including superseded ones.
- **Status:** every acceptance criterion is met.
