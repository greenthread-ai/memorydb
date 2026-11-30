# MemoryDB benchmark — 20261130T093828Z-f32a1bb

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
| available_mem_bytes | 3922706432 |
| swap_used_bytes | 7347246202 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | f32a1bb |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | com.apple.Virtualization.VirtualMachine 1840MB; Google Chrome Helper (Aperitif Renderer) 456MB; Google Chrome 409MB; Signal Helper (Renderer) 338MB; Google Chrome Helper (Aperitif Renderer) 207MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | AC power, battery 100% charged. NOT a clean baseline: competing apps running (Virtualization VM ~2GB, Chrome, Slack) and 7 GB swap already in use before start; idle embedding llama-server on :8092. Ambient temperature not measured. |

Started 2026-11-30T09:38:28Z, finished 2026-11-30T10:25:36Z. Process peak RSS 3149 MiB. Swap used before/after: 7007 / 7746 MiB. Errors: 0.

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
| n1048576-d768-ns1 | snapshot estimate 3.01 GiB (1048576 x 768 FP32 = 3.22 GB raw) exceeds the native budget 2.00 GiB; not run (re-run with a higher -budget-mib only if available memory allows) |
| n1048576-d768-ns10 | snapshot estimate 3.01 GiB (1048576 x 768 FP32 = 3.22 GB raw) exceeds the native budget 2.00 GiB; not run (re-run with a higher -budget-mib only if available memory allows) |

## Datasets

| dataset | vector sha256 | build s | ingest vectors/s | DB MiB | snapshot est MiB | reused |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | `ac6f552983ce93c1` | 0.1 | 39078 | 9 | 7 | true |
| n16384-d384-ns1 | `71e9637ae22e3633` | 0.5 | 31190 | 34 | 25 | true |
| n65536-d384-ns1 | `7ef84d6b78336033` | 2.0 | 32331 | 137 | 98 | false |
| n262144-d384-ns1 | `7e31c408d1f326f4` | 18.3 | 14350 | 549 | 388 | false |
| n1048576-d384-ns1 | `7a6ac635d9776b6b` | 332.2 | 3156 | 2198 | 1549 | false |
| n4096-d384-ns10 | `ac6f552983ce93c1` | 0.1 | 39051 | 9 | 7 | true |
| n16384-d384-ns10 | `71e9637ae22e3633` | 0.5 | 33257 | 34 | 25 | true |
| n65536-d384-ns10 | `7ef84d6b78336033` | 1.8 | 36558 | 137 | 98 | false |
| n262144-d384-ns10 | `7e31c408d1f326f4` | 14.7 | 17894 | 549 | 388 | false |
| n1048576-d384-ns10 | `7a6ac635d9776b6b` | 241.6 | 4340 | 2197 | 1549 | false |
| n4096-d768-ns1 | `deb892a543515f77` | 0.1 | 29100 | 17 | 13 | false |
| n16384-d768-ns1 | `627879705d409cab` | 0.6 | 26283 | 66 | 49 | false |
| n65536-d768-ns1 | `1f96695b914e3ee3` | 3.1 | 21219 | 265 | 194 | false |
| n262144-d768-ns1 | `72765d6d2fdcc164` | 27.6 | 9512 | 1062 | 772 | false |
| n4096-d768-ns10 | `deb892a543515f77` | 0.1 | 27988 | 17 | 13 | false |
| n16384-d768-ns10 | `627879705d409cab` | 0.6 | 25863 | 66 | 49 | false |
| n65536-d768-ns10 | `1f96695b914e3ee3` | 3.6 | 18406 | 265 | 194 | false |
| n262144-d768-ns10 | `72765d6d2fdcc164` | 30.3 | 8654 | 1062 | 772 | false |

## Native search (median across runs)

| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 4096 | cpu | 1 | 0.162 | 0.179 | 0.200 | 0.174 | 6039 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | cpu | 16 | 2.661 | 2.765 | 2.765 | 0.175 | 6050 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | metal | 1 | 0.296 | 0.346 | 0.412 | 0.342 | 3301 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | metal | 16 | 4.672 | 5.206 | 5.206 | 0.340 | 3407 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | auto | 1 | 0.163 | 0.184 | 0.195 | 0.180 | 5977 | 41 | 6 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 1 | 0.564 | 0.617 | 0.651 | 0.611 | 1755 | 67 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 16 | 9.330 | 9.631 | 9.631 | 0.612 | 1726 | 67 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | metal | 1 | 0.572 | 0.627 | 0.700 | 0.621 | 1724 | 68 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | metal | 16 | 9.204 | 9.943 | 9.943 | 0.624 | 1729 | 68 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | auto | 1 | 0.567 | 0.630 | 0.745 | 0.623 | 1726 | 67 | 24 | metal | 0 |
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.074 | 2.369 | 3.479 | 2.363 | 466 | 141 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | cpu | 16 | 34.151 | 55.424 | 55.424 | 2.488 | 436 | 141 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.528 | 1.630 | 1.764 | 1.623 | 651 | 142 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | metal | 16 | 24.489 | 26.526 | 26.526 | 1.668 | 649 | 142 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | auto | 1 | 1.528 | 1.695 | 1.863 | 1.687 | 645 | 142 | 97 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 8.733 | 9.788 | 10.816 | 9.734 | 114 | 465 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | cpu | 16 | 149.281 | 184.518 | 184.518 | 11.636 | 102 | 465 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.324 | 5.988 | 6.424 | 5.977 | 184 | 465 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | metal | 16 | 83.568 | 91.916 | 91.916 | 6.190 | 186 | 468 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | auto | 1 | 5.181 | 5.901 | 7.237 | 5.897 | 189 | 465 | 387 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 34.131 | 42.333 | 48.666 | 42.314 | 29 | 1601 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 16 | 553.607 | 620.768 | 620.768 | 37.784 | 29 | 1601 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 19.888 | 23.234 | 26.984 | 23.215 | 47 | 1601 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 16 | 320.803 | 355.818 | 355.818 | 21.912 | 49 | 1601 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 21.141 | 24.486 | 25.575 | 24.424 | 43 | 1601 | 1548 | metal | 0 |
| n4096-d384-ns10 | 410 | cpu | 1 | 0.053 | 0.066 | 0.076 | 0.064 | 17801 | 1602 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | cpu | 16 | 0.867 | 1.102 | 1.102 | 0.065 | 17511 | 1602 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | metal | 1 | 0.227 | 0.256 | 0.319 | 0.251 | 4276 | 1602 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | metal | 16 | 3.694 | 4.511 | 4.511 | 0.255 | 4305 | 1602 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | auto | 1 | 0.054 | 0.062 | 0.070 | 0.059 | 17955 | 1602 | 6 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 1 | 0.093 | 0.118 | 0.132 | 0.116 | 10198 | 1627 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 16 | 1.559 | 1.850 | 1.850 | 0.112 | 10172 | 1627 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | metal | 1 | 0.272 | 0.306 | 0.471 | 0.303 | 3555 | 1627 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | metal | 16 | 4.436 | 4.906 | 4.906 | 0.304 | 3637 | 1627 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | auto | 1 | 0.095 | 0.121 | 0.135 | 0.115 | 10087 | 1627 | 24 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 1 | 0.277 | 0.301 | 0.374 | 0.299 | 3563 | 1879 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 16 | 4.461 | 4.799 | 4.799 | 0.300 | 3549 | 1879 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | metal | 1 | 0.409 | 0.475 | 0.535 | 0.469 | 2376 | 1880 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | metal | 16 | 6.428 | 7.036 | 7.036 | 0.437 | 2461 | 1880 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | auto | 1 | 0.282 | 0.309 | 0.361 | 0.305 | 3510 | 1879 | 97 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 1 | 0.932 | 1.011 | 1.060 | 1.001 | 1060 | 2451 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 16 | 15.173 | 15.756 | 15.756 | 1.010 | 1055 | 2451 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | metal | 1 | 0.784 | 0.851 | 0.946 | 0.848 | 1252 | 2451 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | metal | 16 | 13.116 | 13.754 | 13.754 | 0.888 | 1212 | 2451 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | auto | 1 | 0.837 | 0.893 | 0.914 | 0.889 | 1198 | 2451 | 387 | metal | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 1 | 3.474 | 3.774 | 3.922 | 3.758 | 282 | 1654 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 16 | 55.455 | 57.127 | 57.127 | 3.783 | 287 | 1654 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | metal | 1 | 2.266 | 2.435 | 2.776 | 2.429 | 414 | 1654 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | metal | 16 | 36.304 | 37.329 | 37.329 | 2.363 | 441 | 1654 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | auto | 1 | 2.271 | 2.453 | 3.328 | 2.448 | 408 | 1654 | 1548 | metal | 0 |
| n4096-d768-ns1 | 4096 | cpu | 1 | 0.277 | 0.306 | 0.327 | 0.297 | 3551 | 1680 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | cpu | 16 | 4.473 | 4.808 | 4.808 | 0.295 | 3582 | 1680 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | metal | 1 | 0.415 | 0.441 | 0.498 | 0.437 | 2376 | 1681 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | metal | 16 | 6.751 | 7.131 | 7.131 | 0.448 | 2364 | 1681 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | auto | 1 | 0.278 | 0.313 | 0.333 | 0.309 | 3513 | 1680 | 12 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 1 | 1.090 | 1.164 | 1.249 | 1.150 | 909 | 136 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 16 | 17.838 | 18.375 | 18.375 | 1.196 | 900 | 136 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | metal | 1 | 0.869 | 0.965 | 1.014 | 0.960 | 1125 | 136 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | metal | 16 | 13.982 | 14.441 | 14.441 | 0.936 | 1145 | 136 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | auto | 1 | 0.857 | 0.927 | 1.002 | 0.920 | 1151 | 136 | 48 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 3.979 | 4.412 | 4.706 | 4.398 | 247 | 588 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | cpu | 16 | 67.707 | 70.844 | 70.844 | 4.630 | 234 | 588 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.626 | 2.819 | 3.199 | 2.814 | 376 | 586 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | metal | 16 | 42.232 | 45.206 | 45.206 | 2.847 | 378 | 586 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | auto | 1 | 2.631 | 2.848 | 3.046 | 2.844 | 376 | 588 | 193 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 16.160 | 17.480 | 18.024 | 17.458 | 62 | 2311 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | cpu | 16 | 266.616 | 268.817 | 268.817 | 17.313 | 61 | 2311 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.706 | 10.385 | 10.887 | 10.356 | 102 | 2312 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | metal | 16 | 151.251 | 155.036 | 155.036 | 9.960 | 106 | 2312 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | auto | 1 | 9.367 | 9.900 | 10.544 | 9.896 | 106 | 2312 | 771 | metal | 0 |
| n4096-d768-ns10 | 410 | cpu | 1 | 0.067 | 0.075 | 0.086 | 0.073 | 14486 | 2323 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | cpu | 16 | 1.102 | 1.356 | 1.356 | 0.078 | 14291 | 2323 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | metal | 1 | 0.247 | 0.272 | 0.322 | 0.268 | 3986 | 2324 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | metal | 16 | 3.928 | 4.794 | 4.794 | 0.273 | 4034 | 2324 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | auto | 1 | 0.068 | 0.076 | 0.082 | 0.074 | 14358 | 2324 | 12 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 1 | 0.142 | 0.163 | 0.175 | 0.159 | 6853 | 2372 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 16 | 2.300 | 2.694 | 2.694 | 0.168 | 6744 | 2372 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | metal | 1 | 0.305 | 0.334 | 0.391 | 0.332 | 3185 | 2372 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | metal | 16 | 4.944 | 5.720 | 5.720 | 0.327 | 3179 | 2383 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | auto | 1 | 0.142 | 0.162 | 0.203 | 0.159 | 6844 | 2372 | 48 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 1 | 0.486 | 0.534 | 0.562 | 0.523 | 2027 | 300 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 16 | 7.845 | 8.287 | 8.287 | 0.516 | 2029 | 300 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | metal | 1 | 0.520 | 0.579 | 0.659 | 0.570 | 1875 | 301 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | metal | 16 | 8.394 | 8.952 | 8.952 | 0.549 | 1906 | 301 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | auto | 1 | 0.465 | 0.518 | 0.561 | 0.510 | 2110 | 300 | 193 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 1 | 1.664 | 1.798 | 1.965 | 1.786 | 594 | 833 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 16 | 26.834 | 28.374 | 28.374 | 1.771 | 595 | 833 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | metal | 1 | 1.251 | 1.333 | 1.523 | 1.326 | 789 | 833 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | metal | 16 | 20.315 | 21.358 | 21.358 | 1.343 | 789 | 833 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | auto | 1 | 1.277 | 1.338 | 1.578 | 1.332 | 785 | 833 | 771 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.179 | 0.346 | 0.52x | 0.184 | +3% |
| n4096-d384-ns1 | 16 | 2.765 | 5.206 | 0.53x | – | – |
| n16384-d384-ns1 | 1 | 0.617 | 0.627 | 0.98x | 0.630 | +2% |
| n16384-d384-ns1 | 16 | 9.631 | 9.943 | 0.97x | – | – |
| n65536-d384-ns1 | 1 | 2.369 | 1.630 | 1.45x | 1.695 | -28% |
| n65536-d384-ns1 | 16 | 55.424 | 26.526 | 2.09x | – | – |
| n262144-d384-ns1 | 1 | 9.788 | 5.988 | 1.63x | 5.901 | -40% |
| n262144-d384-ns1 | 16 | 184.518 | 91.916 | 2.01x | – | – |
| n1048576-d384-ns1 | 1 | 42.333 | 23.234 | 1.82x | 24.486 | -42% |
| n1048576-d384-ns1 | 16 | 620.768 | 355.818 | 1.74x | – | – |
| n4096-d384-ns10 | 1 | 0.066 | 0.256 | 0.26x | 0.062 | -7% |
| n4096-d384-ns10 | 16 | 1.102 | 4.511 | 0.24x | – | – |
| n16384-d384-ns10 | 1 | 0.118 | 0.306 | 0.39x | 0.121 | +2% |
| n16384-d384-ns10 | 16 | 1.850 | 4.906 | 0.38x | – | – |
| n65536-d384-ns10 | 1 | 0.301 | 0.475 | 0.63x | 0.309 | +3% |
| n65536-d384-ns10 | 16 | 4.799 | 7.036 | 0.68x | – | – |
| n262144-d384-ns10 | 1 | 1.011 | 0.851 | 1.19x | 0.893 | -12% |
| n262144-d384-ns10 | 16 | 15.756 | 13.754 | 1.15x | – | – |
| n1048576-d384-ns10 | 1 | 3.774 | 2.435 | 1.55x | 2.453 | -35% |
| n1048576-d384-ns10 | 16 | 57.127 | 37.329 | 1.53x | – | – |
| n4096-d768-ns1 | 1 | 0.306 | 0.441 | 0.69x | 0.313 | +2% |
| n4096-d768-ns1 | 16 | 4.808 | 7.131 | 0.67x | – | – |
| n16384-d768-ns1 | 1 | 1.164 | 0.965 | 1.21x | 0.927 | -20% |
| n16384-d768-ns1 | 16 | 18.375 | 14.441 | 1.27x | – | – |
| n65536-d768-ns1 | 1 | 4.412 | 2.819 | 1.57x | 2.848 | -35% |
| n65536-d768-ns1 | 16 | 70.844 | 45.206 | 1.57x | – | – |
| n262144-d768-ns1 | 1 | 17.480 | 10.385 | 1.68x | 9.900 | -43% |
| n262144-d768-ns1 | 16 | 268.817 | 155.036 | 1.73x | – | – |
| n4096-d768-ns10 | 1 | 0.075 | 0.272 | 0.28x | 0.076 | +1% |
| n4096-d768-ns10 | 16 | 1.356 | 4.794 | 0.28x | – | – |
| n16384-d768-ns10 | 1 | 0.163 | 0.334 | 0.49x | 0.162 | -0% |
| n16384-d768-ns10 | 16 | 2.694 | 5.720 | 0.47x | – | – |
| n65536-d768-ns10 | 1 | 0.534 | 0.579 | 0.92x | 0.518 | -3% |
| n65536-d768-ns10 | 16 | 8.287 | 8.952 | 0.93x | – | – |
| n262144-d768-ns10 | 1 | 1.798 | 1.333 | 1.35x | 1.338 | -26% |
| n262144-d768-ns10 | 16 | 28.374 | 21.358 | 1.33x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.242 | 0.005 | 0.236 | 0.007 | 0.057 |
| n16384-d384-ns1 | 1 | 0.500 | 0.006 | 0.493 | 0.018 | 0.297 |
| n65536-d384-ns1 | 1 | 1.387 | 0.007 | 1.378 | 0.062 | 1.176 |
| n262144-d384-ns1 | 1 | 5.019 | 0.011 | 5.004 | 0.217 | 4.767 |
| n1048576-d384-ns1 | 1 | 18.610 | 0.018 | 18.587 | 0.831 | 18.342 |
| n4096-d384-ns10 | 1 | 0.179 | 0.004 | 0.173 | 0.002 | 0.011 |
| n16384-d384-ns10 | 1 | 0.217 | 0.006 | 0.210 | 0.004 | 0.034 |
| n65536-d384-ns10 | 1 | 0.331 | 0.006 | 0.324 | 0.009 | 0.129 |
| n262144-d384-ns10 | 1 | 0.680 | 0.006 | 0.673 | 0.027 | 0.471 |
| n1048576-d384-ns10 | 1 | 2.081 | 0.006 | 2.072 | 0.115 | 1.834 |
| n4096-d768-ns1 | 1 | 0.360 | 0.005 | 0.355 | 0.007 | 0.143 |
| n16384-d768-ns1 | 1 | 0.792 | 0.006 | 0.784 | 0.018 | 0.572 |
| n65536-d768-ns1 | 1 | 2.491 | 0.008 | 2.481 | 0.064 | 2.269 |
| n262144-d768-ns1 | 1 | 9.313 | 0.013 | 9.269 | 0.220 | 9.044 |
| n4096-d768-ns10 | 1 | 0.195 | 0.005 | 0.190 | 0.002 | 0.022 |
| n16384-d768-ns10 | 1 | 0.251 | 0.005 | 0.246 | 0.004 | 0.068 |
| n65536-d768-ns10 | 1 | 0.441 | 0.005 | 0.434 | 0.009 | 0.237 |
| n262144-d768-ns10 | 1 | 1.142 | 0.007 | 1.132 | 0.030 | 0.924 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 20.0 | 0.230 | 9 | 41 |
| n4096-d384-ns1 | metal | 23.6 | 2.124 | 9 | 42 |
| n4096-d384-ns1 | auto | 21.2 | 0.242 | 9 | 41 |
| n16384-d384-ns1 | cpu | 74.6 | 0.704 | 34 | 67 |
| n16384-d384-ns1 | metal | 78.8 | 2.555 | 34 | 67 |
| n16384-d384-ns1 | auto | 79.5 | 2.453 | 34 | 67 |
| n65536-d384-ns1 | cpu | 337.1 | 3.604 | 137 | 141 |
| n65536-d384-ns1 | metal | 411.6 | 5.723 | 137 | 142 |
| n65536-d384-ns1 | auto | 372.2 | 4.372 | 137 | 142 |
| n262144-d384-ns1 | cpu | 2189.9 | 24.952 | 549 | 465 |
| n262144-d384-ns1 | metal | 1926.9 | 14.319 | 549 | 465 |
| n262144-d384-ns1 | auto | 1912.3 | 16.539 | 549 | 465 |
| n1048576-d384-ns1 | cpu | 11785.9 | 220.301 | 2198 | 1601 |
| n1048576-d384-ns1 | metal | 13429.3 | 213.233 | 2198 | 1601 |
| n1048576-d384-ns1 | auto | 11450.6 | 113.751 | 2198 | 1601 |
| n4096-d384-ns10 | cpu | 20.0 | 0.113 | 9 | 1602 |
| n4096-d384-ns10 | metal | 20.7 | 1.497 | 9 | 1602 |
| n4096-d384-ns10 | auto | 21.1 | 0.144 | 9 | 1602 |
| n16384-d384-ns10 | cpu | 70.4 | 0.161 | 34 | 1627 |
| n16384-d384-ns10 | metal | 72.6 | 1.822 | 34 | 1627 |
| n16384-d384-ns10 | auto | 75.2 | 0.169 | 34 | 1627 |
| n65536-d384-ns10 | cpu | 357.5 | 0.366 | 137 | 1879 |
| n65536-d384-ns10 | metal | 350.9 | 3.359 | 137 | 1880 |
| n65536-d384-ns10 | auto | 363.3 | 0.354 | 137 | 1879 |
| n262144-d384-ns10 | cpu | 1571.3 | 1.046 | 549 | 2451 |
| n262144-d384-ns10 | metal | 1537.5 | 9.425 | 549 | 2451 |
| n262144-d384-ns10 | auto | 1616.1 | 10.739 | 549 | 2451 |
| n1048576-d384-ns10 | cpu | 8860.4 | 27.522 | 2197 | 1654 |
| n1048576-d384-ns10 | metal | 10441.7 | 75.836 | 2197 | 1654 |
| n1048576-d384-ns10 | auto | 9883.0 | 96.870 | 2197 | 1654 |
| n4096-d768-ns1 | cpu | 32.4 | 0.389 | 17 | 1680 |
| n4096-d768-ns1 | metal | 33.0 | 2.330 | 17 | 1681 |
| n4096-d768-ns1 | auto | 34.4 | 1.064 | 17 | 1680 |
| n16384-d768-ns1 | cpu | 166.3 | 1.239 | 66 | 136 |
| n16384-d768-ns1 | metal | 163.9 | 2.569 | 66 | 136 |
| n16384-d768-ns1 | auto | 166.4 | 2.708 | 66 | 136 |
| n65536-d768-ns1 | cpu | 633.9 | 10.358 | 265 | 588 |
| n65536-d768-ns1 | metal | 665.7 | 5.990 | 265 | 586 |
| n65536-d768-ns1 | auto | 641.5 | 5.993 | 265 | 580 |
| n262144-d768-ns1 | cpu | 2968.5 | 17.960 | 1062 | 2311 |
| n262144-d768-ns1 | metal | 3191.5 | 29.389 | 1062 | 2312 |
| n262144-d768-ns1 | auto | 2965.2 | 23.912 | 1062 | 2312 |
| n4096-d768-ns10 | cpu | 37.2 | 0.131 | 17 | 2323 |
| n4096-d768-ns10 | metal | 37.2 | 1.338 | 17 | 2324 |
| n4096-d768-ns10 | auto | 36.7 | 0.134 | 17 | 2324 |
| n16384-d768-ns10 | cpu | 155.5 | 0.252 | 66 | 2372 |
| n16384-d768-ns10 | metal | 157.2 | 2.144 | 66 | 2372 |
| n16384-d768-ns10 | auto | 154.4 | 0.222 | 66 | 2372 |
| n65536-d768-ns10 | cpu | 640.7 | 0.593 | 265 | 300 |
| n65536-d768-ns10 | metal | 676.7 | 4.718 | 265 | 301 |
| n65536-d768-ns10 | auto | 659.3 | 0.564 | 265 | 300 |
| n262144-d768-ns10 | cpu | 2839.9 | 1.823 | 1062 | 833 |
| n262144-d768-ns10 | metal | 2955.6 | 15.347 | 1062 | 833 |
| n262144-d768-ns10 | auto | 2975.8 | 13.007 | 1062 | 833 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.09e-07 | 0 |
| n4096-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n16384-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n16384-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n65536-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n262144-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.09e-07 | 0 |
| n262144-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.38e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n4096-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n4096-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n16384-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n16384-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n65536-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n65536-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n1048576-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n1048576-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n4096-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.27e-07 | 0 |
| n4096-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.27e-07 | 0 |
| n16384-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n16384-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n65536-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.09e-07 | 0 |
| n65536-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.94e-07 | 0 |
| n262144-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.94e-07 | 0 |
| n262144-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n4096-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 9.69e-08 | 0 |
| n4096-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 9.69e-08 | 0 |
| n16384-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n16384-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |

## Append to searchable

| dataset | backend | events/append | median append ms | median append-to-searchable ms | read-your-write ok |
|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | 1 | 711.9 | 716.0 | 3/3 |
| n65536-d768-ns1 | cpu | 100 | 776.7 | 780.7 | 3/3 |
| n65536-d768-ns1 | cpu | 1000 | 907.5 | 912.3 | 3/3 |
| n65536-d768-ns1 | metal | 1 | 721.5 | 727.2 | 3/3 |
| n65536-d768-ns1 | metal | 100 | 673.3 | 679.3 | 3/3 |
| n65536-d768-ns1 | metal | 1000 | 702.8 | 710.0 | 3/3 |
| n262144-d384-ns1 | cpu | 1 | 1628.3 | 1636.8 | 3/3 |
| n262144-d384-ns1 | cpu | 100 | 1564.5 | 1573.0 | 3/3 |
| n262144-d384-ns1 | cpu | 1000 | 1668.6 | 1676.9 | 3/3 |
| n262144-d384-ns1 | metal | 1 | 1598.5 | 1609.4 | 3/3 |
| n262144-d384-ns1 | metal | 100 | 1612.4 | 1624.0 | 3/3 |
| n262144-d384-ns1 | metal | 1000 | 1803.6 | 1820.6 | 3/3 |

V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size.

## Service level (loopback TCP, sequential client, median across runs)

| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |
|---|---|---|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | http | cached_vector | 4.375 | 4.988 | 5.209 | 0 |  |
| n65536-d768-ns1 | cpu | grpc | cached_vector | 4.208 | 4.728 | 5.232 | 0 |  |
| n65536-d768-ns1 | cpu | http | text | 13.022 | 15.519 | 15.646 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n65536-d768-ns1 | metal | http | cached_vector | 2.944 | 3.141 | 3.375 | 0 |  |
| n65536-d768-ns1 | metal | grpc | cached_vector | 2.764 | 2.919 | 3.070 | 0 |  |
| n65536-d768-ns1 | metal | http | text | 11.135 | 13.943 | 14.849 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n262144-d384-ns1 | cpu | http | cached_vector | 8.247 | 8.967 | 9.732 | 0 |  |
| n262144-d384-ns1 | cpu | grpc | cached_vector | 8.707 | 9.412 | 10.043 | 0 |  |
| n262144-d384-ns1 | metal | http | cached_vector | 5.411 | 5.790 | 6.341 | 0 |  |
| n262144-d384-ns1 | metal | grpc | cached_vector | 5.285 | 5.617 | 5.982 | 0 |  |

## Sustained closed loop

| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |
|---|---|---|---|---|---|---|---|---|---|---|
| n262144-d384-ns1 | cpu | 4 | 10m0s | 110 | 36.435 | 59.266 | 76.599 | 0 | 678–696 | -48 |
| n262144-d384-ns1 | metal | 4 | 10m0s | 190 | 5.369 | 67.677 | 174.151 | 0 | 677–691 | -24 |

cpu per interval: 119 qps/p95 56.84ms; 118 qps/p95 57.75ms; 110 qps/p95 58.92ms; 108 qps/p95 59.60ms; 108 qps/p95 59.64ms; 109 qps/p95 59.56ms; 109 qps/p95 59.38ms; 109 qps/p95 59.54ms; 108 qps/p95 59.52ms; 108 qps/p95 59.71ms; 0 qps/p95 34.27ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

metal per interval: 191 qps/p95 66.47ms; 190 qps/p95 67.65ms; 190 qps/p95 67.65ms; 190 qps/p95 68.07ms; 187 qps/p95 67.82ms; 190 qps/p95 68.22ms; 189 qps/p95 66.87ms; 190 qps/p95 67.29ms; 190 qps/p95 68.04ms; 190 qps/p95 67.19ms; 0 qps/p95 83.00ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
