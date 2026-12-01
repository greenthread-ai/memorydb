# MemoryDB — V0.1 Goal Spec: fast writes, concurrent reads, agent SDK

Status: **closed 2026-12-02** (accepted by the user with one criterion unmet; see Closure) | Target: Apple Silicon M2 Air, 16 GB | Predecessor: V0 (complete, verdict ITERATE; see `docs/goal-v0.md`, `docs/decision.md`)

## Objective

Make MemoryDB usable as shared memory for multiple agent runs. Three changes to the C engine and Go service:

1. **Fast writes:** an append or delete becomes searchable in milliseconds. Today every write rebuilds the whole index from SQLite, which takes up to 2 s.
2. **Concurrent searches:** searches run in parallel instead of behind one lock.
3. **Agent SDK and demo:** a small Python SDK plus a multi-agent demo and benchmark, showing many agent processes sharing one `memoryd` with good performance.

Then re-benchmark on the M2, including an opt-in large synthetic tier to give Metal its best case, and regenerate `docs/decision.md` against the **unchanged** V0 gates (`docs/gates.md`). V0 guarantees still hold:
- raw bytes are preserved;
- a write is acknowledged only after commit and publish, and search never returns stale data;
- SQLite is authoritative;
- filtering happens before scoring;
- loopback only.

**Phase 5 (added 2026-12-01, user decision):** after the V0.1 measurements, the report recommended the batched-scoring cycle. The user chose to run it as the single optimisation cycle the gates allow, rather than re-scope the Phase 2 throughput criterion. The Phase 2 criterion stays exactly as written; Phase 5 has to meet it on the same 64K×384 corpus.

## Constraints

- All V0 constraints apply (C17/ObjC-ARC/MSL/Go, SQLite C API, CGO safety, Twelve-Factor, 2 GiB default budget, no network after deps, no Rust/Docker/cloud).
- **Python exception:** an optional client SDK and demo in `sdk/python/` only.
  - Stdlib only (`urllib`, `json`), so there are no pip dependencies. Python ≥ 3.10.
  - Not required to build or test the engine. `make test` must still pass without Python.
  - `make sdk-test` needs `python3`.
- No TypeScript.
- Gates in `docs/gates.md` are not changed. New metrics are reported in a separate section.

## Acceptance criteria

### Phase 1 — Incremental snapshot (base + delta + tombstones)
- [x] The snapshot is a sorted, immutable **base** segment plus an append-only **delta** segment. The delta is preallocated, page-aligned, and stores a namespace and conversation ID per row.
  - Append publishes by writing new delta rows: no SQLite reload, no matrix copy.
  - Metal wraps the delta region without copying.
- [x] Search scans the eligible base range plus the eligible delta rows. Namespace and conversation filters still apply before scoring. Results are identical to a full rebuild (tie-aware, score error ≤ 1e-4).
- [x] Delete marks chunks in a tombstone set, masked before top-k. No rebuild.
- [x] Compaction merges base, delta and tombstones into a new base **in memory**, triggered by a delta-size or tombstone threshold.
  - The budget accounts for the transient duplicate. Writes that would exceed the budget are rejected before commit.
  - A full rebuild from SQLite remains the path for open and for a dirty index.
- [x] Tests:
  - a randomized append/delete/compaction sequence matches a full rebuild across cpu-ref, cpu and metal;
  - existing core, parity and metal tests still pass;
  - publish failure still leaves the index dirty and triggers a rebuild;
  - a crash during compaction loses no committed data;
  - `make sanitize` passes.
- [x] Measured: median time for a 1-event append to become searchable at 256K×384 is **< 10 ms** (V0: ~1.8 s), recorded by `make bench`.

### Phase 2 — Concurrent searches
- [x] Searches pin a refcounted, immutable snapshot generation and score without holding the engine write lock.
  - Each in-flight search has its own score buffer (pooled; Metal buffers included).
  - A pool of SQLite read connections (WAL) is used for hit lookups.
  - Writes and publishes stay serialised.
  - The lock order is documented in `include/memory.h`.
- [x] Concurrent appends never affect rows a search is reading: readers capture the delta row count at pin time. Compaction swaps generations only after older pins are released.
- [x] A stress test with readers, writers, deletes and compaction running together has no errors, no stale results (read-your-write) and no cross-namespace hits. `make tsan` and `make sanitize` pass.
- [ ] **NOT MET — accepted by the user at closure (2026-12-02).** Final measurement after the optimisation cycle: 1.89× (794 vs 421 QPS, run 20261201T082448Z-a6ff59c). Criterion as written: CPU search throughput at 4 concurrent clients is **≥ 2.5×** single-client throughput at 64K×384. The sustained 4-client p95 is reported against V0 (59 ms CPU / 68 ms Metal at 256K×384).

### Phase 3 — Python agent SDK, multi-agent demo, agent benchmark
- [x] `sdk/python/memorydb/` is a stdlib-only HTTP client:
  - `MemoryClient(url)` with `remember(...)`, `recall(text=… | vector=…, k, conversation=…)`, `forget(event_id)`, `stats()`, `health()`;
  - typed exceptions mapped from the HTTP error codes;
  - request IDs, timeouts, and retries that rely on idempotent replay (identical retry → same IDs);
  - type hints and docstrings.
- [x] `sdk/python/tests` (stdlib `unittest`) run against a real `memoryd` started by the test harness. `make sdk-test` passes and fails clearly if `python3` is missing.
- [x] `examples/agents/` demo, runnable with one documented command:
  - N agent processes share one `memoryd`, each with a private namespace and a shared team namespace;
  - agent A remembers, a separate agent B recalls it;
  - after restarting the agents, memory persists;
  - private namespaces never leak;
  - the demo prints a verifiable PASS/FAIL summary.
- [x] `bench/agents` (`make bench-agents`) covers:
  - 1, 4, 8 and 16 concurrent agent processes;
  - an 80/20 recall/remember mix with cached vectors;
  - 4K, 64K and 256K×384 corpora, on cpu, metal and auto.

  It reports cross-process write-to-recall latency (p50/p95/p99), recall latency, throughput and errors. Results go in `bench/results/<run-id>/`.

### Phase 4 — Re-benchmark and decision
- [x] `make bench` (same matrix as V0, plus write-to-searchable and concurrency sections) runs on the M2 at HEAD. Chrome, Slack and the VM are closed and the run notes say so.
- [x] An opt-in large tier, `make bench-large`, runs 1M×768 and 2M×384 at batch 1, with `-budget-mib` up to 6144.
  - The available-memory guards stay. Cases that don't fit are skipped with a reason, never pushed into swap.
- [x] `make bench-real` and `make bench-agents` are rerun.
- [x] `make report` regenerates `docs/decision.md` with the **unchanged** gates.
  - A new "V0.1 measurements" section covers write-to-searchable, concurrent search, the agent benchmark, the large tier, and a comparison with V0.
  - It gives an explicit recommendation on whether the batched-GPU optimisation cycle is worth doing.
- [x] The README documents the Python SDK, the demo, `bench-agents` and `bench-large`.

### Phase 5 — Batched scoring (the single optimisation cycle)
- [x] Concurrent searches that pin the same snapshot generation with compatible row ranges are **coalesced** into one backend submission. Ranges are compatible when they have the same starts and differ only in how far delta runs have grown.
  - The submission reads the matrix once for up to 16 queries.
  - CPU: blocked scoring that streams each row block once and reuses it from cache for every query in the batch.
  - Metal: one dispatch that computes all queries per row.
- [x] Batching never waits for a timer and adds no latency when idle. A query batches only when all scoring lanes are busy; otherwise it runs immediately.
  - Lanes: CPU 2, Metal 1. Each query keeps its own filter, top-k and tombstone handling.
  - `mem_open_options.batch_max` (default 16; 1 disables) allows an A/B comparison within one build.
- [x] Results are identical to unbatched scoring: per-query top-k equals the scalar reference (tie-aware, score error ≤ 1e-4) under concurrent load on cpu, metal and auto. `make test`, `sanitize`, `tsan` and `test-metal` pass.
- [x] Stats report the number of backend submissions and the number of queries that shared one. GPU and CPU dispatch counters keep counting queries, so existing gate checks stay valid.
- [x] Measured with the same harnesses and datasets as Phase 4 (`make bench` concurrency section, `bench-agents`, `bench-large`), with batching on vs off in the same build.
  - The Phase 2 criterion (≥ 2.5× 4-client CPU throughput at 64K×384) is re-evaluated against these numbers.
  - `docs/decision.md` is regenerated with the unchanged gates.

## Verify

```sh
make doctor && make build && make test && make sanitize && make tsan && make test-metal && make verify && make sdk-test
# Decision phase (clean machine; real mode needs the embed server up):
scripts/embed-server.sh start && curl -sf 127.0.0.1:8092/health && \
make bench && make bench-large && make bench-agents && make bench-real && make report && test -s docs/decision.md
```

## Closure

V0.1 was closed on 2026-12-02 by user decision. All criteria are met except one: the Phase 2 throughput criterion (≥ 2.5× 4-client CPU throughput at 64K×384), measured at 1.89× after the single allowed optimisation cycle (batched scoring, Phase 5).

The criterion was not re-scoped to fit the result. It is recorded as unmet, with the finding: exact brute-force search on the M2 is memory-bandwidth bound; batching raises concurrent throughput (+60–122% at 8 clients) and halves tail latency, but needs ≥ 8 concurrent clients to clear 2.4×.

Further gains need a different lever (FP16/int8 vectors or ANN), which is V0.2 scope.

## Progress

- [x] Phase 1 — Incremental snapshot: base + delta + tombstones + in-memory compaction, parity vs full rebuild, write-to-searchable < 10 ms
- [x] Phase 2 — (closed with one criterion unmet, accepted) Concurrent searches: pinned generations, per-search buffers, read-connection pool, stress test, ≥ 2.5× 4-client CPU throughput
- [x] Phase 3 — Python stdlib SDK + tests, multi-agent demo, `make bench-agents`
- [x] Phase 4 — Clean-machine re-benchmark (matrix, large tier, agents, real), `make report` with unchanged gates, README
- [x] Phase 5 — Batched scoring: coalesce concurrent queries into one CPU-blocked / Metal submission, parity, A/B measurement, re-evaluate Phase 2 criterion, regenerate decision

### Notes

- **Phase 1 done** (bda3e1b engine, cc48883 Go fix):
  - Incremental publication: base + delta runs + tombstones + in-memory compaction. `tests/c/test_delta.c` passes (90,590 checks).
  - 1-event append ack at 256K×384 is ~0.3 ms; with a verifying full-namespace search it's metal 5.9 ms / cpu 10.0 ms (the scan dominates). V0 was ~1.8 s.
- **Phase 2 engine done (0bac46f):**
  - Searches pin a refcounted generation under `mu` (rebuild if dirty, copy ranges, take a pooled page-aligned score buffer), then score, run top-k and hydrate unlocked using a pool of read-only SQLite connections (hydration runs in a read transaction and skips hits deleted after the pin).
  - Backend `score()` writes sequentially into a caller buffer. Metal wraps it per call with a private query buffer.
  - Tombstones use relaxed atomics. Lock order and visibility rules are in `include/memory.h`.
  - `tests/c/test_concurrency.c` (4 writers with read-your-write and delete-not-returned checks, 4 readers, compactions under load, final state vs rebuild) is in `make test`, `sanitize` and `tsan` (cpu, cpu-ref; TSan clean) and in `test-metal` (metal, auto).
  - All suites pass.
- **Phase 2 throughput criterion not met.** The cause is the hardware ceiling, not the engine. CPU scaling at 4/8 clients (`bench/matrix -concurrency-*`, runs in `build/p2-conc*`):

  | corpus (bytes per query) | 4 clients | 8 clients |
  |---|---|---|
  | 4K×384 (6 MB, cache-resident) | 3.10× | 3.96× |
  | 16K×384 | 2.49× | 2.48× |
  | 64K×384 (96 MB) | 2.09× (≈97 GB/s) | 1.49× |
  | 256K×384 | 1.89× (≈87 GB/s) | 1.32× |

  - One core streams ≈47 GB/s; four saturate the M2's ≈100 GB/s LPDDR5. Near-linear scaling on cache-resident data shows the engine isn't serializing.
  - Metal shares the same unified-memory bandwidth: at 64K it does 808 qps at 4 clients (1.27× its single-client rate), below 4 CPU cores (965).
  - Meeting 2.5× at 64K would need fewer bytes per query, e.g. FP16/int8 vectors, which V0/V0.1 scope excludes as quantization. **The user should decide:** accept the bandwidth ceiling as the finding, or re-scope (e.g. measure scaling at a cache-resident size, or allow FP16 as an experiment).
- **Sustained 4-client p95** (spec asks to report vs V0 59/68 ms at 256K×384): `make bench`'s sustained section will record it in Phase 4. At 4 clients in this run, p95 is cpu 28.8 ms and metal 29.8 ms at 256K, down from V0's 59/68 ms because searches no longer queue behind one lock.
- **Remaining known O(N) path:** `mem_stats` (`/readyz`, `/v1/stats`) runs `count(*)` over three tables. Give `/readyz` a cheap probe before the agent benchmark.
- **Phase 3 SDK done (3726647):** `sdk/python/memorydb`.
  - `MemoryClient`: remember, remember_many, recall (text or vector), forget, stats, health, ready.
  - `chunk()` converts character offsets to UTF-8 byte offsets.
  - Typed errors per HTTP status.
  - Retries on connection errors, 429 and 503, with one request ID per call and `created_at_ms` fixed up front so a retried remember is an identical replay.
  - `memorydb.testing.start_memoryd`/`memoryd()` start a real server on ephemeral loopback ports (reuse it for the demo and `bench/agents`).
  - `make sdk-test`: 11 tests pass with ResourceWarning as an error; it fails clearly without python3 ≥ 3.10.
- **Still open:** the Phase 2 throughput criterion needs the user's decision (accept the bandwidth ceiling / re-scope to a cache-resident size / allow an FP16 experiment).
- **Demo done (1fb1432):** `examples/agents/{agent.py,demo.py}`, run with `make demo-agents [AGENTS=8 DEMO_BACKEND=auto]`.
  - Each agent is a separate process: concurrent writers, then cross-agent readers with isolation checks, then fresh-process verification, then a `memoryd` SIGTERM restart and verification again. It prints PASS/FAIL.
  - Passes with 4, 16 and 32 agents on cpu and 8 on metal. A verify agent against an empty server fails, so the check is real.
  - Uses a deterministic hashed bag-of-words embedding, 512-d with 4 signed features per word. 64-d with 2 features caused agent-name hash collisions at 16 agents.
- **`bench/agents` done (b3f529e; first run `bench/results/20261201T041757Z-b3f529e-agents`, 36 cases, 0 errors, not a clean-machine baseline):**
  - `make bench-agents` builds or verifies the corpora (`bench/matrix -build-only`), then runs `bench/agents/bench.py`: N load agent processes (SDK over HTTP, 80/20) plus a probe writer and reader for cross-process write-to-recall.
  - Results, median of 3 runs (ops/s, recall p50 ms, write→recall p50 ms):

    | corpus | 1 agent | 4 agents | 16 agents |
    |---|---|---|---|
    | 4K | cpu 1267 ops/s, 0.77 ms, 1.23 ms | 2.5–2.9K ops/s | 1.8–2.1K ops/s (drops: Python agent processes compete with memoryd for the 8 cores) |
    | 64K | cpu 256 / metal 324 ops/s, w2r 7.7 / 5.6 ms | cpu 543, metal 553, auto 674 | cpu 634, metal 792 |
    | 256K | cpu 69 / metal 109 ops/s, w2r 26 / 17 ms | — | cpu 174 vs metal 246, recall p95 184 / 99 ms |

  - **New finding:** with real agent processes on the same machine, Metal wins aggregate throughput at 64K+ (by 25–40% at 16 agents). In the native-only concurrency test, CPU threads won. The agents consume CPU, so offloading the scan to the GPU frees cores, even though memory bandwidth is shared.
  - `mem_ready` (6e2f492) gives an O(1) `/readyz`.
- **Phase 3 complete.** Still open: the Phase 2 throughput criterion, which needs the user's decision.
- **Phase 4 prep done (00af858):**
  - `make bench-large` (writes `-large` runs).
  - `bench/report` selects runs by kind. The agents run had been picked as "the matrix run", giving a bogus NO-GO; that's fixed.
  - V0.1 measurements section in `docs/decision.md` (`bench/report/v01.go`): write-to-searchable vs V0 baseline d3dd439, concurrency, sustained, agents, large tier. The batched-GPU recommendation stays **Pending** until agents, large-tier and V0.1 concurrency evidence all exist.
  - README updated (SDK, demo, targets, layout, V0.1 behaviour).
- **Still open:** the Phase 2 throughput criterion. It needs the user's decision (accept the memory-bandwidth ceiling / re-scope / FP16 experiment).
- **Phase 4 done (d6f727f):** clean-machine Verify block PASS (`build/verify-v01.log`, 1 h 14 m). Chrome, Slack, Teams and the VM were closed; ~8 GiB available; 5.2 GB stale swap.
  - **Write to searchable at 256K×384:** 0.26–0.28 ms ack; 7.99 ms cpu / 5.57 ms metal including a verifying full scan, vs V0's 1.6–2.0 s. That's the formal `make bench` record for the Phase 1 criterion.
  - **Sustained, 4 clients, 256K:**

    | backend | V0 | V0.1 |
    |---|---|---|
    | cpu | 105 QPS, p95 48 ms | 140 QPS, p95 35 ms |
    | metal | 178 QPS, p95 57 ms | 187 QPS, p95 33 ms |

  - **Native concurrency:** CPU 4-client scaling at 64K is 1.83× (bandwidth-bound) and 2.49× at 4K. Metal stays flat at 0.9–1.1× at 64K+.
  - **Large tier:** Metal is 1.84× (1M×384), 1.70× (1M×768) and 1.70× (2M×384). 2M×768 was skipped (6.02 GiB exceeds the 6 GiB budget).
  - **Agents (16 at 256K):** Metal sustains 1.37× CPU throughput, with p95 recall 97 vs 179 ms.
  - **`docs/decision.md`:** gates unchanged, so ITERATE (provisional). The batched-GPU cycle is **Recommended** (2 of 3 signals: agents and concurrency; the large-tier 1.70× is below 1.8×).
- **Only open item: the Phase 2 throughput criterion** (≥ 2.5× 4-client CPU throughput at 64K×384; measured 1.83–2.09×). The cause is the memory-bandwidth ceiling, not the engine: cache-resident 4K reaches 2.5–3.1×, and 4 threads stream ~97 GB/s of the M2's ~100 GB/s.
  - This needs the user's decision: accept it as a hardware finding (criterion stays unmet, documented), re-scope it to a cache-resident corpus, or allow an FP16 experiment (out of current scope).
  - The goal can't be marked complete until then.
- **Phase 5 done:**
  - Batching engine: 019d13a. Tiled CPU kernels with bitwise-identical batched scores: 18315f2. Report updates: a6ff59c, e0bf457.
  - Formal run on a quiet machine (VM and Docker gone), Verify block PASS (`.run/verify-p5.log`, 1 h 17 m). Results: `bench/results/20261201T082448Z-a6ff59c` (matrix with batching A/B), `-large`, `-agents`, `-real`. `docs/decision.md` regenerated via `make report` (commit cd6795f).
  - CPU lane sweep (`.run/lanes.log`, 3 repeats at 64K×384): 2 lanes (default) and 4 tie; 1 and 3 are worse.
  - **Batching A/B at 8 clients:**

    | dataset | backend | throughput | p95 |
    |---|---|---|---|
    | 64K | CPU | +62% | 21.9 → 10.9 ms |
    | 64K | Metal | +122% | 19.2 → 7.1 ms |
    | 256K | CPU | +60% | — |
    | 256K | Metal | +77% | — |
    | 4K | Metal | +147% | — |

    At 4 clients the gain is +18% (CPU) and +48% (Metal).
  - **Sustained 4 clients at 256K:**

    | backend | V0 | Phase 4 | now |
    |---|---|---|---|
    | cpu | 105 QPS, p95 48 ms | 140 QPS, p95 35 ms | 197 QPS, p95 26 ms |
    | metal | 178 QPS, p95 57 ms | 187 QPS, p95 33 ms | 313 QPS, p95 14 ms |

  - **Large tier:** Metal is 1.63× (1M×384), 2.18× (1M×768, the first ≥ 2× seen, not yet reproduced) and 1.62× (2M×384).
  - **Agents, 16 at 256K:** CPU now 510 vs Metal 371 ops/s. CPU batching improved CPU more than Metal under agent load. At 64K, Metal 1778 vs CPU 1360.
  - **Gates (unchanged):** ITERATE (provisional). Practical still fails Metal ≥ 2× in the main matrix (reproduced).
- **The Phase 2 criterion is NOT MET after the optimisation cycle.** CPU at 64K×384, 4 clients vs 1: median 1.89× (794 vs 421 QPS; per run 2.24×, 1.90×, 1.89×). Single-client throughput dropped across runs (500 → 408–421 QPS), which looks like fanless thermal throttling.
  - Batching does scale: 8 clients reach 2.46×. With 2 lanes, a 4-client load rarely forms batches.
  - Per the user's instruction ("rather than fitting data to the result"), the criterion is not re-scoped.
  - V0.1 therefore cannot be marked complete. The gates allowed one optimisation cycle, and that cycle is spent.
- **Next step:** the user decides how to close V0.1. Options:
  1. Accept it with the Phase 2 criterion recorded as unmet (finding: brute-force exact search on M2 is memory-bandwidth bound; batching helps at ≥ 8 concurrent clients).
  2. Plan V0.2 with a different lever: FP16 or int8 vectors, or ANN. Both are out of the current scope.
