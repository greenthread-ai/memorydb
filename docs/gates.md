# Decision gates (fixed)

These are the V0 decision gates from the product/engineering requirements, copied verbatim. They are hypotheses, not guaranteed performance. `make report` evaluates them mechanically into `docs/decision.md`. **Never change them to make a run pass.** Record actual numbers even when targets fail.

## Gates (verbatim)

- **Correctness:** all automated tests pass; zero namespace leakage; persisted raw bytes and results survive restart, delete and interrupted transaction; no sanitizer errors in supported runs; actual Metal dispatch verified by native backend counters and hardware check.
- **Practical target:** 4K-vector p95 warm native search <=10 ms, no regression >20% vs optimized CPU when auto chooses CPU; 64K+ dataset Metal >=2x faster in p95 native search at one realistic workload; demonstrate crossover or lack thereof. For tiny datasets CPU is expected to win sometimes.
- **Product signal:** >=20% p95 improvement in full cached-vector recall at representative scale or >=2x sustained throughput at matched p95; report full text recall separately and whether embedding swamps gains. Real fixture Recall@10 target >=0.8 (diagnostic target, not paper equivalence). Budget <=2 GiB native allocations for default runs, no sustained swapping attributable to engine, no unbounded growth.
- **Verdicts:**
  - **GO:** correctness passes, practical and product signal gates pass with reproducible data, and real retrieval works.
  - **ITERATE:** isolated GPU win but end-to-end win absent, or quality below target; profile and perform at most one targeted optimization cycle before reassessment.
  - **PIVOT:** CPU wins at personal-memory scales and no useful GPU benefit at realistic larger workloads; keep embedded memory proposition and reconsider GPU wedge.
  - **NO-GO:** unresolved correctness, durability or isolation defects.
  - Missing M2 measurements => **UNVALIDATED**, not GO.

## Evaluation rules

The gates leave some terms open. These rules define them, are implemented in `bench/report`, and apply to every run. When a rule is contested, the report also shows the result under the other reading. That way the choice is visible rather than silently decisive.

1. **"p95 native search"** uses the engine-internal monotonic time (`native p95`). The cgo-inclusive wall time is shown alongside. Each value is the median across ≥3 runs of the per-run p95.
2. **"64K+ dataset"** means a case whose per-query scan is ≥ 65,536 vectors: single-namespace layouts at 64K–1M, and the 10-namespace layout at 1M (≈105K per namespace).
3. **"Realistic workload" needs a valid p95.** A case counts toward the 2× target only if its p95 comes from ≥100 latency samples per run. In V0, batch-16 cases are 16 sequential calls with about 13 batch samples per run, so their "p95" is effectively a maximum. They are reported as a sensitivity check but not counted.
4. **"Auto chooses CPU"** covers cases where every `auto` query ran on `cpu-*`. Regression means auto p95 > 1.20 × cpu p95 on the same case.
5. **"Full cached-vector recall"** is the service-level HTTP and gRPC search with a precomputed query vector over loopback, on the service datasets (64K×768, 256K×384). Improvement is 1 − metal p95 / cpu p95. At least one transport on one dataset must reach ≥20%.
6. **"Matched p95"** for sustained throughput means metal p95 ≤ 1.10 × cpu p95.
7. **"No sustained swapping attributable to the engine":** each sustained run's swap delta must be ≤ 64 MiB. **"No unbounded growth":** native bytes must be constant across sustained intervals, and the process footprint must vary by ≤ 10% of its minimum.
8. **Correctness inputs:**
   - `make verify`, `make sanitize` and `make tsan` passed in the same `make report` invocation.
   - 0 parity mismatches and 0 cross-namespace hits in the benchmark and in real mode.
   - Metal cases show GPU dispatches equal to the queries measured and zero CPU dispatches.
9. **Verdict order:**
   - correctness fails → NO-GO;
   - no measurements from an Apple M2 → UNVALIDATED;
   - all gates pass → GO;
   - CPU wins at 4K, and Metal is < 1.2× at every 64K+ batch-1 case → PIVOT;
   - otherwise → ITERATE.
10. **Validity qualifiers** are reported with the verdict but never change it. They cover dirty-baseline notes, swap already in use, a missing contention run, and results built from an older commit. If any applies, the verdict is labelled *provisional*.
11. **Reproducible data.** The GO definition requires gates that "pass with reproducible data". The Metal ≥2× criterion (rule 2/3) therefore counts only if the same case also reaches ≥2× in at least one other full `make bench` run of the same engine code (no changes under `src/`, `include/` or `third_party/` between the runs). A ≥2× result seen in a single run is reported as unreproduced, and the criterion fails.
    - *Provenance:* this rule was added on 2026-12-01, after run `20261130T223516Z-d3dd439` showed 1M×384 ns10 at 2.55×. In that run CPU p50 was unchanged (≈3.45 ms) while CPU p95 spiked to 7–15 ms in 2 of 3 runs. The same case measured 1.55× and 1.57× in the two earlier full runs.
    - The rule only applies a clause already present in the verbatim gates. It makes the criterion stricter and relaxes nothing.
