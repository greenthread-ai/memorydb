# MemoryDB benchmark — 20261201T090756Z-a6ff59c-large

Deterministic synthetic vectors (seed 20261130, splitmix64-uniform-v1). Measured on this machine only; nothing is inferred or extrapolated.

## Environment

| | |
|---|---|
| model | Mac14,15 |
| cpu | Apple M2 |
| cpu_cores_perf | 4 |
| cpu_cores_eff | 4 |
| gpu_cores | 10 |
| mem_bytes | 17179869184 |
| available_mem_bytes | 8962752512 |
| swap_used_bytes | 1614607810 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | a6ff59c |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | gopls 334MB; claude 302MB; llama-server 238MB; spindump 221MB; Terminal 168MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Phase 5 formal run (batched scoring, CPU lanes 2). Quiet machine: Chrome/Slack/Teams/VM/Docker closed; editor and terminal only. AC power; fanless M2 Air, thermal throttling observed in long runs (backend/batching order rotates per run). |

Started 2026-12-01T09:07:56Z, finished 2026-12-01T09:23:13Z. Process peak RSS 4059 MiB. Swap used before/after: 1540 / 1540 MiB. Errors: 0.

## Method

- k=10, 3 independent runs per case, 200 measured queries per run after 20 warm-up queries; backend order rotates each run (alternating).
- *wall* = Go monotonic clock around one `mem_search` call through cgo (includes result copy); *native* = engine-internal monotonic time. GPU time is supplementary; conclusions use wall clock.
- Batch 16 = 16 sequential single-query calls; its latency is per batch of 16 (no native batched kernel yet).
- `cpu` = single-threaded NEON backend; `metal` = GPU dot products + CPU top-k; `auto` = metal for scans >= its threshold, cpu below.
- 10-namespace layout: N vectors spread round-robin over 10 namespaces; each query filters to one namespace and scans N/10 (filter before scoring).
- *Cold open* = process-level `mem_open` (snapshot rebuild from SQLite + backend init incl. Metal shader compile) with the OS page cache warm; not a cold-boot disk read.
- Tokens are not vectors: 1M raw tokens is only ~3,907 chunks of 256 tokens under ideal packing; the real fixture has 96 events / 96 chunks. The 4K case covers personal-memory scale.

## Skipped

| case | reason |
|---|---|
| n2097152-d768-ns1 | snapshot estimate 6.02 GiB (2097152 x 768 FP32 = 6.44 GB raw) exceeds the native budget 6.00 GiB; not run (re-run with a higher -budget-mib only if available memory allows) |

## Datasets

| dataset | vector sha256 | build s | ingest vectors/s | DB MiB | snapshot est MiB | reused |
|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | `7a6ac635d9776b6b` | 332.2 | 3156 | 2198 | 1549 | true |
| n2097152-d384-ns1 | `2bd8858d837ca983` | 84.7 | 24748 | 4399 | 3097 | true |
| n1048576-d768-ns1 | `7f9c6c3c371555b8` | 76.3 | 13745 | 4251 | 3085 | true |

## Native search (median across runs)

| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 31.117 | 32.111 | 32.720 | 32.099 | 32 | 1783 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 19.214 | 19.710 | 20.565 | 19.706 | 52 | 1783 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 19.217 | 19.724 | 20.613 | 19.719 | 52 | 1783 | 1741 | metal | 0 |
| n2097152-d384-ns1 | 2097152 | cpu | 1 | 62.572 | 63.567 | 64.405 | 63.554 | 16 | 3532 | 3482 | cpu-neon | 0 |
| n2097152-d384-ns1 | 2097152 | metal | 1 | 38.105 | 39.246 | 39.803 | 39.236 | 26 | 3532 | 3482 | metal | 0 |
| n2097152-d384-ns1 | 2097152 | auto | 1 | 38.128 | 39.365 | 40.099 | 39.357 | 26 | 3532 | 3482 | metal | 0 |
| n1048576-d768-ns1 | 1048576 | cpu | 1 | 85.955 | 87.133 | 88.046 | 87.116 | 12 | 3542 | 3469 | cpu-neon | 0 |
| n1048576-d768-ns1 | 1048576 | metal | 1 | 36.210 | 39.978 | 40.907 | 39.941 | 27 | 3542 | 3469 | metal | 0 |
| n1048576-d768-ns1 | 1048576 | auto | 1 | 36.725 | 41.142 | 42.336 | 41.099 | 27 | 3542 | 3469 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1 | 32.111 | 19.710 | 1.63x | 19.724 | -39% |
| n2097152-d384-ns1 | 1 | 63.567 | 39.246 | 1.62x | 39.365 | -38% |
| n1048576-d768-ns1 | 1 | 87.133 | 39.978 | 2.18x | 41.142 | -53% |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1 | 19.153 | 0.020 | 18.145 | 0.000 | 17.821 |
| n2097152-d384-ns1 | 1 | 38.023 | 0.032 | 36.061 | 0.000 | 35.570 |
| n1048576-d768-ns1 | 1 | 36.153 | 0.024 | 35.129 | 0.000 | 34.822 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n1048576-d384-ns1 | cpu | 5930.6 | 44.544 | 2198 | 1783 |
| n1048576-d384-ns1 | metal | 5906.8 | 40.091 | 2198 | 1783 |
| n1048576-d384-ns1 | auto | 5884.8 | 40.233 | 2198 | 1783 |
| n2097152-d384-ns1 | cpu | 16709.4 | 108.152 | 4399 | 3532 |
| n2097152-d384-ns1 | metal | 25333.7 | 97.491 | 4399 | 3532 |
| n2097152-d384-ns1 | auto | 16734.3 | 97.680 | 4399 | 3532 |
| n1048576-d768-ns1 | cpu | 22025.9 | 150.239 | 4251 | 3542 |
| n1048576-d768-ns1 | metal | 17502.8 | 96.318 | 4251 | 3542 |
| n1048576-d768-ns1 | auto | 23505.9 | 101.628 | 4251 | 3542 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 1.64e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.49e-07 | 0 |
| n2097152-d384-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 2.09e-07 | 0 |
| n2097152-d384-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.94e-07 | 0 |
| n1048576-d768-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 2.24e-07 | 0 |
| n1048576-d768-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.94e-07 | 0 |

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
