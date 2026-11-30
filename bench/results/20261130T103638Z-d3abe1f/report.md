# MemoryDB benchmark — 20261130T103638Z-d3abe1f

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
| available_mem_bytes | 4081942528 |
| swap_used_bytes | 8105031106 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | d3abe1f |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | llama-server 1167MB; Google Chrome 483MB; gopls 235MB; claude 181MB; Google Chrome Helper (Aperitif Renderer) 176MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Contention run. LFM3-Omni-2B (lora Q4_K_M variant) served by llama-server on 127.0.0.1:8091, continuously generating 128-token completions during the contention phase. Same session first measures these datasets idle. Not a clean baseline: VM, Chrome, Slack running; swap in use. |

Started 2026-11-30T10:36:38Z, finished 2026-11-30T10:38:49Z. Process peak RSS 998 MiB. Swap used before/after: 7730 / 7722 MiB. Errors: 0.

## Method

- k=10, 3 independent runs per case, 200 measured queries per run after 20 warm-up queries; backend order rotates each run (alternating).
- *wall* = Go monotonic clock around one `mem_search` call through cgo (includes result copy); *native* = engine-internal monotonic time. GPU time is supplementary; conclusions use wall clock.
- Batch 16 = 16 sequential single-query calls; its latency is per batch of 16 (no native batched kernel yet).
- `cpu` = single-threaded NEON backend; `metal` = GPU dot products + CPU top-k; `auto` = metal for scans >= its threshold, cpu below.
- 10-namespace layout: N vectors spread round-robin over 10 namespaces; each query filters to one namespace and scans N/10 (filter before scoring).
- *Cold open* = process-level `mem_open` (snapshot rebuild from SQLite + backend init incl. Metal shader compile) with the OS page cache warm; not a cold-boot disk read.
- Tokens are not vectors: 1M raw tokens is only ~3,907 chunks of 256 tokens under ideal packing; the real fixture has 96 events / 96 chunks. The 4K case covers personal-memory scale.

## Datasets

| dataset | vector sha256 | build s | ingest vectors/s | DB MiB | snapshot est MiB | reused |
|---|---|---|---|---|---|---|
| n65536-d384-ns1 | `7ef84d6b78336033` | 2.0 | 32331 | 137 | 98 | true |
| n262144-d384-ns1 | `7e31c408d1f326f4` | 18.3 | 14350 | 549 | 388 | true |
| n65536-d768-ns1 | `1f96695b914e3ee3` | 3.1 | 21219 | 265 | 194 | true |
| n262144-d768-ns1 | `72765d6d2fdcc164` | 27.6 | 9512 | 1062 | 772 | true |

## Native search (median across runs)

| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.174 | 2.377 | 2.573 | 2.366 | 454 | 131 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.502 | 1.606 | 1.784 | 1.602 | 658 | 131 | 97 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 7.963 | 8.545 | 9.154 | 8.535 | 124 | 520 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.174 | 5.516 | 6.108 | 5.503 | 191 | 520 | 387 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 4.190 | 4.460 | 4.618 | 4.450 | 237 | 713 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.618 | 2.806 | 3.079 | 2.801 | 379 | 713 | 193 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 16.578 | 18.297 | 19.623 | 18.282 | 60 | 811 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.571 | 10.121 | 10.460 | 10.108 | 104 | 812 | 771 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n65536-d384-ns1 | 1 | 2.377 | 1.606 | 1.48x | – | – |
| n262144-d384-ns1 | 1 | 8.545 | 5.516 | 1.55x | – | – |
| n65536-d768-ns1 | 1 | 4.460 | 2.806 | 1.59x | – | – |
| n262144-d768-ns1 | 1 | 18.297 | 10.121 | 1.81x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n65536-d384-ns1 | 1 | 1.369 | 0.007 | 1.361 | 0.064 | 1.155 |
| n262144-d384-ns1 | 1 | 4.872 | 0.010 | 4.858 | 0.216 | 4.648 |
| n65536-d768-ns1 | 1 | 2.462 | 0.006 | 2.453 | 0.089 | 2.206 |
| n262144-d768-ns1 | 1 | 9.263 | 0.011 | 9.242 | 0.218 | 9.027 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n65536-d384-ns1 | cpu | 389.9 | 2.602 | 137 | 131 |
| n65536-d384-ns1 | metal | 355.5 | 5.672 | 137 | 131 |
| n262144-d384-ns1 | cpu | 1634.9 | 9.643 | 549 | 520 |
| n262144-d384-ns1 | metal | 1590.3 | 17.031 | 549 | 520 |
| n65536-d768-ns1 | cpu | 673.8 | 4.983 | 265 | 713 |
| n65536-d768-ns1 | metal | 712.4 | 8.481 | 265 | 713 |
| n262144-d768-ns1 | cpu | 3491.7 | 18.309 | 1062 | 811 |
| n262144-d768-ns1 | metal | 3102.4 | 26.069 | 1062 | 812 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|

## Contention (local LLM generating)

LLM at http://127.0.0.1:8091, RSS 1923 MiB, 22 completions (0 errors) during the run, swap delta 0 MiB.

| dataset | backend | p50 | p95 | p99 | QPS |
|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu (llm active) | 8.159 | 8.820 | 9.233 | 124 |
| n65536-d768-ns1 | metal (llm active) | 4.087 | 5.777 | 6.300 | 238 |
| n262144-d384-ns1 | cpu (llm active) | 16.897 | 17.756 | 18.540 | 60 |
| n262144-d384-ns1 | metal (llm active) | 9.618 | 16.654 | 17.796 | 98 |

Raw per-query samples: `samples.csv.gz` (gzip-compressed after the run); no sustained run in this invocation; everything else: `results.json`.
