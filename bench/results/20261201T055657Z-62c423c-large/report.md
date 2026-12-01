# MemoryDB benchmark — 20261201T055657Z-62c423c-large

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
| available_mem_bytes | 7203225600 |
| swap_used_bytes | 5522786877 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | 62c423c |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | claude 426MB; gopls 332MB; claude 313MB; Terminal 172MB; claude 161MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Clean-machine V0.1 run: Chrome, Slack, Teams and the VM closed; Docker Desktop backend and the editor still running; ~8 GiB available at start; swap shows 5.3 GB of stale pages. AC power. |

Started 2026-12-01T05:56:57Z, finished 2026-12-01T06:17:56Z. Process peak RSS 6652 MiB. Swap used before/after: 5267 / 6038 MiB. Errors: 0.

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
| n2097152-d384-ns1 | `2bd8858d837ca983` | 84.7 | 24748 | 4399 | 3097 | false |
| n1048576-d768-ns1 | `7f9c6c3c371555b8` | 76.3 | 13745 | 4251 | 3085 | false |

## Native search (median across runs)

| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 35.404 | 41.828 | 42.451 | 41.815 | 27 | 1783 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 20.198 | 22.831 | 23.440 | 22.760 | 49 | 1783 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 20.343 | 23.238 | 23.988 | 23.194 | 48 | 1783 | 1741 | metal | 0 |
| n2097152-d384-ns1 | 2097152 | cpu | 1 | 67.424 | 74.410 | 75.424 | 74.380 | 15 | 3562 | 3482 | cpu-neon | 0 |
| n2097152-d384-ns1 | 2097152 | metal | 1 | 39.583 | 43.763 | 45.297 | 43.709 | 25 | 3562 | 3482 | metal | 0 |
| n2097152-d384-ns1 | 2097152 | auto | 1 | 42.553 | 45.809 | 47.198 | 45.753 | 24 | 3562 | 3482 | metal | 0 |
| n1048576-d768-ns1 | 1048576 | cpu | 1 | 64.344 | 65.961 | 67.187 | 65.941 | 16 | 3557 | 3469 | cpu-neon | 0 |
| n1048576-d768-ns1 | 1048576 | metal | 1 | 37.574 | 38.910 | 40.424 | 38.895 | 27 | 3557 | 3469 | metal | 0 |
| n1048576-d768-ns1 | 1048576 | auto | 1 | 37.646 | 39.032 | 40.789 | 39.008 | 26 | 3557 | 3469 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1 | 41.828 | 22.831 | 1.83x | 23.238 | -44% |
| n2097152-d384-ns1 | 1 | 74.410 | 43.763 | 1.70x | 45.809 | -38% |
| n1048576-d768-ns1 | 1 | 65.961 | 38.910 | 1.70x | 39.032 | -41% |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | 1 | 18.816 | 0.050 | 18.701 | 1.014 | 18.378 |
| n2097152-d384-ns1 | 1 | 37.274 | 0.055 | 37.206 | 1.982 | 36.768 |
| n1048576-d768-ns1 | 1 | 36.464 | 0.049 | 36.384 | 0.987 | 36.046 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n1048576-d384-ns1 | cpu | 7198.3 | 91.401 | 2198 | 1783 |
| n1048576-d384-ns1 | metal | 7819.6 | 58.551 | 2198 | 1783 |
| n1048576-d384-ns1 | auto | 7071.4 | 52.536 | 2198 | 1783 |
| n2097152-d384-ns1 | cpu | 29850.1 | 337.179 | 4399 | 3562 |
| n2097152-d384-ns1 | metal | 29012.6 | 334.772 | 4399 | 3562 |
| n2097152-d384-ns1 | auto | 30222.7 | 482.944 | 4399 | 3562 |
| n1048576-d768-ns1 | cpu | 21413.1 | 296.693 | 4251 | 3557 |
| n1048576-d768-ns1 | metal | 23065.1 | 194.553 | 4251 | 3557 |
| n1048576-d768-ns1 | auto | 26311.8 | 217.196 | 4251 | 3557 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|
| n1048576-d384-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 1.34e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.49e-07 | 0 |
| n2097152-d384-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 1.94e-07 | 0 |
| n2097152-d384-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.94e-07 | 0 |
| n1048576-d768-ns1 | cpu-ref vs cpu | 10 | 10 | 0 | 0 | 2.09e-07 | 0 |
| n1048576-d768-ns1 | cpu-ref vs metal | 10 | 10 | 0 | 0 | 1.94e-07 | 0 |

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
