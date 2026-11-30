# MemoryDB benchmark — 20261130T114815Z-d90304d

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
| available_mem_bytes | 4482940928 |
| swap_used_bytes | 4870960578 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | d90304d |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | llama 2012MB; llama-server 343MB; gopls 332MB; claude 304MB; claude 197MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Contention run via lfm itself (LFM_UPSTREAM_PORT=8093 lfm start; base LFM3-Omni-2B Q4_K_M + mmproj, proxy on 127.0.0.1:8091) continuously generating 128-token completions. Same session first measures these datasets idle. Chrome/Slack/VM closed. |

Started 2026-11-30T11:48:15Z, finished 2026-11-30T11:50:21Z. Process peak RSS 1388 MiB. Swap used before/after: 4645 / 4637 MiB. Errors: 0.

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
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.053 | 2.186 | 2.357 | 2.176 | 483 | 131 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.522 | 1.584 | 1.625 | 1.579 | 658 | 131 | 97 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 8.470 | 9.025 | 9.556 | 8.989 | 117 | 520 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.029 | 5.327 | 5.610 | 5.319 | 197 | 520 | 387 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 4.051 | 4.431 | 4.571 | 4.417 | 244 | 713 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.631 | 2.808 | 3.047 | 2.802 | 376 | 714 | 193 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 16.550 | 17.676 | 18.365 | 17.664 | 60 | 1484 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.553 | 10.328 | 11.046 | 10.317 | 104 | 1484 | 771 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n65536-d384-ns1 | 1 | 2.186 | 1.584 | 1.38x | – | – |
| n262144-d384-ns1 | 1 | 9.025 | 5.327 | 1.69x | – | – |
| n65536-d768-ns1 | 1 | 4.431 | 2.808 | 1.58x | – | – |
| n262144-d768-ns1 | 1 | 17.676 | 10.328 | 1.71x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n65536-d384-ns1 | 1 | 1.372 | 0.006 | 1.364 | 0.077 | 1.127 |
| n262144-d384-ns1 | 1 | 4.712 | 0.007 | 4.702 | 0.233 | 4.451 |
| n65536-d768-ns1 | 1 | 2.494 | 0.007 | 2.485 | 0.065 | 2.278 |
| n262144-d768-ns1 | 1 | 9.235 | 0.011 | 9.216 | 0.221 | 8.997 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n65536-d384-ns1 | cpu | 326.3 | 2.238 | 137 | 131 |
| n65536-d384-ns1 | metal | 332.8 | 4.148 | 137 | 131 |
| n262144-d384-ns1 | cpu | 1472.7 | 8.691 | 549 | 520 |
| n262144-d384-ns1 | metal | 1397.4 | 12.259 | 549 | 520 |
| n65536-d768-ns1 | cpu | 642.9 | 4.379 | 265 | 713 |
| n65536-d768-ns1 | metal | 610.9 | 11.147 | 265 | 714 |
| n262144-d768-ns1 | cpu | 2948.5 | 42.548 | 1062 | 1484 |
| n262144-d768-ns1 | metal | 2903.8 | 27.942 | 1062 | 1484 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|

## Contention (local LLM generating)

LLM at http://127.0.0.1:8091, RSS 224 MiB, 17 completions (0 errors) during the run, swap delta 0 MiB.

| dataset | backend | p50 | p95 | p99 | QPS |
|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu (llm active) | 8.091 | 8.658 | 8.842 | 137 |
| n65536-d768-ns1 | metal (llm active) | 3.861 | 5.635 | 6.409 | 244 |
| n262144-d384-ns1 | cpu (llm active) | 16.220 | 17.193 | 18.589 | 65 |
| n262144-d384-ns1 | metal (llm active) | 12.030 | 16.164 | 17.231 | 88 |

Raw per-query samples: `samples.csv.gz` (gzip-compressed after the run); no sustained run in this invocation; everything else: `results.json`.
