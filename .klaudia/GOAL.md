# MemoryDB — V0.1 Goal Spec: fast writes, concurrent reads, agent SDK

Status: in progress | Target: Apple Silicon M2 Air, 16 GB | Predecessor: V0 (complete, verdict ITERATE; see `docs/goal-v0.md`, `docs/decision.md`)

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

The GPU batched-dispatch optimisation (coalescing concurrent queries into one Metal dispatch) is **not** part of V0.1. It is the single optimisation cycle the gates allow, to be decided after these measurements.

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
- [ ] Searches pin a refcounted, immutable snapshot generation and score without holding the engine write lock.
  - Each in-flight search has its own score buffer (pooled; Metal buffers included).
  - A pool of SQLite read connections (WAL) is used for hit lookups.
  - Writes and publishes stay serialised.
  - The lock order is documented in `include/memory.h`.
- [ ] Concurrent appends never affect rows a search is reading: readers capture the delta row count at pin time. Compaction swaps generations only after older pins are released.
- [ ] A stress test with readers, writers, deletes and compaction running together has no errors, no stale results (read-your-write) and no cross-namespace hits. `make tsan` and `make sanitize` pass.
- [ ] Measured: CPU search throughput at 4 concurrent clients is **≥ 2.5×** single-client throughput at 64K×384. The sustained 4-client p95 is reported against V0 (59 ms CPU / 68 ms Metal at 256K×384).

### Phase 3 — Python agent SDK, multi-agent demo, agent benchmark
- [ ] `sdk/python/memorydb/` is a stdlib-only HTTP client:
  - `MemoryClient(url)` with `remember(...)`, `recall(text=… | vector=…, k, conversation=…)`, `forget(event_id)`, `stats()`, `health()`;
  - typed exceptions mapped from the HTTP error codes;
  - request IDs, timeouts, and retries that rely on idempotent replay (identical retry → same IDs);
  - type hints and docstrings.
- [ ] `sdk/python/tests` (stdlib `unittest`) run against a real `memoryd` started by the test harness. `make sdk-test` passes and fails clearly if `python3` is missing.
- [ ] `examples/agents/` demo, runnable with one documented command:
  - N agent processes share one `memoryd`, each with a private namespace and a shared team namespace;
  - agent A remembers, a separate agent B recalls it;
  - after restarting the agents, memory persists;
  - private namespaces never leak;
  - the demo prints a verifiable PASS/FAIL summary.
- [ ] `bench/agents` (`make bench-agents`) covers:
  - 1, 4, 8 and 16 concurrent agent processes;
  - an 80/20 recall/remember mix with cached vectors;
  - 4K, 64K and 256K×384 corpora, on cpu, metal and auto.

  It reports cross-process write-to-recall latency (p50/p95/p99), recall latency, throughput and errors. Results go in `bench/results/<run-id>/`.

### Phase 4 — Re-benchmark and decision
- [ ] `make bench` (same matrix as V0, plus write-to-searchable and concurrency sections) runs on the M2 at HEAD. Chrome, Slack and the VM are closed and the run notes say so.
- [ ] An opt-in large tier, `make bench-large`, runs 1M×768 and 2M×384 at batch 1, with `-budget-mib` up to 6144.
  - The available-memory guards stay. Cases that don't fit are skipped with a reason, never pushed into swap.
- [ ] `make bench-real` and `make bench-agents` are rerun.
- [ ] `make report` regenerates `docs/decision.md` with the **unchanged** gates.
  - A new "V0.1 measurements" section covers write-to-searchable, concurrent search, the agent benchmark, the large tier, and a comparison with V0.
  - It gives an explicit recommendation on whether the batched-GPU optimisation cycle is worth doing.
- [ ] The README documents the Python SDK, the demo, `bench-agents` and `bench-large`.

## Verify

```sh
make doctor && make build && make test && make sanitize && make tsan && make test-metal && make verify && make sdk-test
# Decision phase (clean machine; real mode needs the embed server up):
scripts/embed-server.sh start && curl -sf 127.0.0.1:8092/health && \
make bench && make bench-large && make bench-agents && make bench-real && make report && test -s docs/decision.md
```

## Progress

- [x] Phase 1 — Incremental snapshot: base + delta + tombstones + in-memory compaction, parity vs full rebuild, write-to-searchable < 10 ms
- [ ] Phase 2 — Concurrent searches: pinned generations, per-search buffers, read-connection pool, stress test, ≥ 2.5× 4-client CPU throughput
- [ ] Phase 3 — Python stdlib SDK + tests, multi-agent demo, `make bench-agents`
- [ ] Phase 4 — Clean-machine re-benchmark (matrix, large tier, agents, real), `make report` with unchanged gates, README

### Notes

- **Phase 1 done (bda3e1b engine, cc48883 Go fix):**
  - Snapshot: sorted base + preallocated delta runs per (namespace, conversation) + tombstone bitmap (`src/core/snapshot.c`).
  - Backend `score()` takes row ranges. Metal uses one command buffer per query, with one dispatch per range.
  - Compaction runs in memory and falls back to a SQLite rebuild when over budget. ABI v2 adds stats fields (delta_rows, tombstones, compactions, delta_publishes), also in proto and the Go binding.
  - `tests/c/test_delta.c` passes under `make test` and `make sanitize`, and is in TESTS: randomized vs fresh rebuild on cpu-ref, cpu and metal (90,590 checks), tight-budget fallback, crash mid-compaction.
  - `make test`, `make sanitize`, `make tsan` and `make test-metal` all pass.
  - Budget tests scaled up because an empty snapshot now reserves 4096 delta rows plus 1024 run slots (~150–350 KiB at small dims).
- **Measured, 1-event append at 256K×384** (dirty-tree check run, `build/p1-append`; the formal record is the Phase 4 `make bench`):
  - **Ack** (published, so searchable by contract): ~0.3 ms median, versus V0 ~1.8 s.
  - **Ack + one verifying full-namespace search** (V0's metric): metal 5.9 ms, cpu 10.0 ms. The CPU figure is the 9.5 ms 256K scan itself, not publication.
  - A Go binding bug was found and fixed: `Append` and `service.Append` called `Stats()` (O(N) `count(*)` scans, ~100 ms at 256K). The profile is now cached at Open.
- **Remaining known O(N) path:** `mem_stats` (and so `/readyz`, `/v1/stats`) still runs `count(*)` over three tables. That's fine for admin use, but `/readyz` should get a cheap probe before the agent benchmark polls it.
- **Next step: Phase 2 (concurrent searches).**
  1. Move score buffers out of `mem_snapshot` into a per-search pool.
  2. Make `mem_snapshot` refcounted, with searches pinning `db->snap` plus the delta row count under a short lock, then scoring and running top-k without `db->mu`.
  3. Writers keep `db->mu`. Delta appends past the pinned row count are invisible to readers.
  4. Tombstones can't be set in place while readers scan. Either copy the tombstone bitmap on delete (copy-on-write, new generation), or take a per-generation `tomb_count` and an append-only list of deleted rows.
  5. Compaction installs a new generation; the old one is freed when its refcount drops to 0.
  6. Hydration needs a pool of SQLite read connections.
  7. Metal needs per-search score buffers wrapped as MTLBuffers. Use a pool of N buffers sized to capacity, or allocate shared scores per pinned generation × N slots.
