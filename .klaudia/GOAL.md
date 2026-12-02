# MemoryDB — V0.3 Goal Spec: retrieval quality and safe sharing

Status: in progress | Target: Apple Silicon M2 Air, 16 GB | Predecessors: V0 (`docs/goal-v0.md`), V0.1 (`docs/goal-v01.md`), V0.2 (`docs/goal-v02.md`)

## Objective

Make MemoryDB good enough to be the shared memory of real agents, rather than a fast vector store.

**Retrieval quality**
- **Hybrid search:** exact lexical matching (SQLite FTS5, BM25) fused with exact dense search, so IDs, codes and names are found reliably.
- **Optional reranking:** a cross-encoder served locally by llama.cpp reorders the top candidates.
- **Time awareness:** a recency signal, plus explicit *supersede*, so a newer fact replaces an older one.
- **Context:** recall can return the neighbouring turns of a hit's conversation.

Every quality change is measured on a public long-memory benchmark as well as the existing fixture, with fixed metrics and same-run baselines, and never tuned to the result.

**Safe sharing**
- **Authentication:** per-agent bearer tokens that bind each agent's identity.
- **Scoping:** project namespaces alongside private and team, plus read-only agents.
- **Memory hygiene:** per-agent write quotas and time-to-live expiry.

All of it is exposed consistently through the HTTP API, gRPC, MCP and the Python SDK.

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
- [ ] Engine keeps an FTS5 index of every chunk's exact text.
  - Rowid = chunk ID; tokenizer `unicode61 remove_diacritics 2`.
  - Maintained in the same transaction as append and delete.
  - Migration v2 backfills existing databases.
  - A rebuild from SQLite reproduces it.
- [ ] Search modes `dense` | `lexical` | `hybrid`.
  - Namespace and conversation filters applied **before** ranking in every mode.
  - Lexical: BM25 over FTS5, user text safely quoted (no FTS query-syntax injection).
  - Hybrid: reciprocal rank fusion (k = 60) of the dense and lexical top-N (N = max(50, 5·k)), deterministic tie-break by chunk ID.
  - The C ABI gains the query text and mode, with an ABI version bump.
- [ ] Exposure and defaults:
  - HTTP, gRPC, Python SDK and MCP `recall` expose `mode`.
  - **Text queries default to `hybrid`**; vector-only queries are `dense`.
  - Results report per-hit dense and lexical ranks/scores.
- [ ] Tests:
  - correctness of each mode against a brute-force reference (lexical via a direct FTS5 query, fusion recomputed in the test);
  - filter-before-rank isolation;
  - FTS syntax injection;
  - migration of a V0.2 database;
  - transactional consistency under crash and publish failure;
  - `make test`, `sanitize`, `tsan` and `test-metal` all pass.

### Phase 2 — Recency, supersede and conversation context
- [ ] `remember` / append can **supersede** earlier events (`supersedes: [event_id…]`, same namespace).
  - Superseded events stay stored, exact bytes intact, but are excluded from recall by default (`include_superseded` to opt in).
  - The chain is visible in results (`superseded_by`).
  - Engine column plus migration.
- [ ] Optional **recency** ranking.
  - `recency_half_life` (duration; off by default).
  - Final score = relevance × 2^(−age/half-life), applied after fusion and reranking.
  - Recall always returns `created_at`.
- [ ] Optional **context window**: `context = n` returns up to n preceding and n following events of each hit's conversation (by ordinal, same namespace), marked as context, not hits.
- [ ] Exposed in HTTP, gRPC, SDK and MCP (`remember.supersedes`, `recall.recency_half_life`, `recall.context`). Tests for each, including supersede across a restart and namespace isolation of the context window.

### Phase 3 — Optional reranker
- [ ] `scripts/rerank-server.sh` runs llama-server in reranking mode on loopback, with a pinned rerank GGUF (revision plus SHA-256), mirroring `embed-server.sh`.
- [ ] Go provider (`MEMORY_RERANK_PROVIDER=llamacpp`, URL, model, revision verified against the served file like embeddings):
  - reranks the top `rerank_candidates` (default 30) of a text query;
  - `rerank` per request (default on when a reranker is configured);
  - timings reported separately;
  - provider failure gives a clear error, never silently skipped.
- [ ] Exposed in HTTP, gRPC, SDK and MCP. Tests use a fake reranker plus a live test against the real one when running.

### Phase 4 — Public long-memory evaluation
- [ ] `bench/longmem` (`make bench-longmem`): a pinned public long-term-conversational-memory benchmark (LongMemEval, or an equivalent with per-question evidence labels).
  - Downloaded on demand with revision plus SHA-256; licence recorded; not committed unless the licence allows.
  - Each question's history sessions are ingested **as raw events** (every turn verbatim) into a namespace per question.
  - Retrieval is scored against the evidence labels.
- [ ] Fixed metrics: Recall@1/5/10, NDCG@10 and MRR, overall and per question type. Variants measured **in one run on identical ingested data**:
  1. dense
  2. lexical
  3. hybrid
  4. hybrid + rerank
  5. hybrid + rerank + recency (fixed half-life of 30 days)
- [ ] The same variants run on the existing `fixtures/real` suite.
- [ ] Results go to `bench/results/<run-id>-longmem/` and a new section in `docs/decision.md` (V0 gates unchanged).
- [ ] **Hypotheses**, recorded as met or not:
  - hybrid ≥ dense on Recall@5 (LongMemEval);
  - hybrid + rerank > hybrid on Recall@1 (LongMemEval);
  - no variant regresses `fixtures/real` Recall@10 below 1.0 or MRR by more than 0.02 vs dense.

### Phase 5 — Authentication, project scope, read-only agents
- [ ] Optional token file `MEMORY_AUTH_FILE` (TOML or JSON). Each entry: token SHA-256 (tokens never stored in plain text), agent name, team, projects[], read-only flag.
  - When configured, every HTTP/gRPC/MCP request needs `Authorization: Bearer <token>`.
  - Identity comes from the token, and a conflicting `X-Memory-Agent` is rejected.
  - Comparisons are constant time.
  - `memoryctl token add|list|revoke` manages the file and prints a new token once.
- [ ] Scopes: `private` (`agent/<name>`), `team` (`team/<team>` from the token, or `MEMORY_MCP_TEAM` when auth is off), and **`project`** (`project/<p>`, only projects listed for the agent).
  - Read-only agents cannot remember or forget (permission error).
  - The raw HTTP/gRPC API enforces the same namespace authorisation when auth is on.
- [ ] Non-loopback listen addresses are allowed **only** with auth plus TLS configured (`MEMORY_TLS_CERT`/`KEY`); otherwise they are still rejected.
- [ ] Tests:
  - token validation;
  - cross-agent/team/project isolation over HTTP, gRPC and MCP;
  - read-only enforcement;
  - header spoof rejected;
  - auth-off unchanged.

### Phase 6 — Memory hygiene
- [ ] Per-agent quotas (when auth is on: from the token entry; else global defaults): maximum remembered bytes per day and maximum live events. Exceeding them gives 429 / `RESOURCE_EXHAUSTED` with a clear message.
- [ ] Time-to-live: `ttl` on remember (or a per-scope default). Expired events are deleted by a background sweeper through the normal delete path (tombstones, transactional) and never returned after expiry.
- [ ] Exact-duplicate detection within a namespace: same text and author → returns the existing `event_id` (`duplicate: true`) instead of storing again.
- [ ] Tests for quotas, TTL expiry (with an injectable clock) and duplicates. `make verify` passes.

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

- [ ] Phase 1 — Hybrid lexical (FTS5/BM25) + dense search with RRF; modes; migration; tests
- [ ] Phase 2 — Supersede, recency ranking, conversation context window
- [ ] Phase 3 — Optional llama.cpp reranker provider + rerank-server script
- [ ] Phase 4 — Public long-memory evaluation (pinned dataset), fixed variants in one run, decision section
- [ ] Phase 5 — Bearer-token auth, project scope, read-only agents, TLS gate for non-loopback
- [ ] Phase 6 — Quotas, TTL sweeper, duplicate detection
- [ ] Phase 7 — README, quiet-machine Verify, `demo-mcp` with auth recorded

### Notes

- **Starting point:** V0.2 complete at 621da40; licence and gitignore in b6117b5; the V0.2 spec is archived as `docs/goal-v02.md`.
- **Engine facts:**
  - The schema has one migration (`src/core/schema.c`, `k_migrations`, `user_version` = 1). FTS5 is already compiled into the vendored SQLite (`-DSQLITE_ENABLE_FTS5`).
  - Chunks store byte offsets into `events.text`; the FTS content is the chunk span.
  - Search runs: pin snapshot, score (batched), top-k, hydrate on a pooled read connection. Lexical candidates come from SQLite on the read connection, filtered by namespace and conversation through a join.
- **Local llama.cpp build:** `llama-server --help` lists `--reranking`/`--rerank` and `--pooling rank`. Verify the endpoint (`/v1/rerank`) and pick a pinned GGUF reranker (e.g. bge-reranker-v2-m3) in Phase 3.
- **Next step:** Phase 1.
  1. Migration v2 adds `chunks_fts` (FTS5, contentless or external-content) and backfills from `events.text` spans.
  2. Maintain it in the append/delete transactions.
  3. Add a lexical candidate query (BM25, namespace/conversation join) on the reader pool.
  4. Extend `mem_search_request` with `query_text` and `mode`; implement RRF in the engine.
  5. Tests, then service/HTTP/gRPC/SDK/MCP plumbing.
