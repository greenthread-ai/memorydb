# MemoryDB benchmark — 20261201T051842Z-62c423c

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
| available_mem_bytes | 7712047104 |
| swap_used_bytes | 5589895741 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | 62c423c |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | gopls 332MB; llama-server 236MB; claude 185MB; claude 141MB; Terminal 126MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Clean-machine V0.1 run: Chrome, Slack, Teams and the VM closed; Docker Desktop backend and the editor still running; ~8 GiB available at start; swap shows 5.3 GB of stale pages. AC power. |

Started 2026-12-01T05:18:42Z, finished 2026-12-01T05:56:56Z. Process peak RSS 2379 MiB. Swap used before/after: 5331 / 5267 MiB. Errors: 0.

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
| n65536-d384-ns1 | `7ef84d6b78336033` | 2.0 | 32331 | 137 | 98 | true |
| n262144-d384-ns1 | `7e31c408d1f326f4` | 18.3 | 14350 | 549 | 388 | true |
| n1048576-d384-ns1 | `7a6ac635d9776b6b` | 332.2 | 3156 | 2198 | 1549 | true |
| n4096-d384-ns10 | `ac6f552983ce93c1` | 0.1 | 39051 | 9 | 7 | true |
| n16384-d384-ns10 | `71e9637ae22e3633` | 0.5 | 33257 | 34 | 25 | true |
| n65536-d384-ns10 | `7ef84d6b78336033` | 1.8 | 36558 | 137 | 98 | true |
| n262144-d384-ns10 | `7e31c408d1f326f4` | 14.7 | 17894 | 549 | 388 | true |
| n1048576-d384-ns10 | `7a6ac635d9776b6b` | 241.6 | 4340 | 2197 | 1549 | true |
| n4096-d768-ns1 | `deb892a543515f77` | 0.1 | 29100 | 17 | 13 | true |
| n16384-d768-ns1 | `627879705d409cab` | 0.6 | 26283 | 66 | 49 | true |
| n65536-d768-ns1 | `1f96695b914e3ee3` | 3.1 | 21219 | 265 | 194 | true |
| n262144-d768-ns1 | `72765d6d2fdcc164` | 27.6 | 9512 | 1062 | 772 | true |
| n4096-d768-ns10 | `deb892a543515f77` | 0.1 | 27988 | 17 | 13 | true |
| n16384-d768-ns10 | `627879705d409cab` | 0.6 | 25863 | 66 | 49 | true |
| n65536-d768-ns10 | `1f96695b914e3ee3` | 3.6 | 18406 | 265 | 194 | true |
| n262144-d768-ns10 | `72765d6d2fdcc164` | 30.3 | 8654 | 1062 | 772 | true |

## Native search (median across runs)

| dataset | scan/query | backend | batch | wall p50 | wall p95 | wall p99 | native p95 | QPS | footprint MiB | native MiB | effective | errors |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 4096 | cpu | 1 | 0.136 | 0.151 | 0.159 | 0.147 | 7201 | 48 | 12 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | cpu | 16 | 2.239 | 2.293 | 2.293 | 0.145 | 7207 | 48 | 12 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | metal | 1 | 0.270 | 0.309 | 0.379 | 0.307 | 3588 | 48 | 12 | metal | 0 |
| n4096-d384-ns1 | 4096 | metal | 16 | 3.923 | 4.414 | 4.414 | 0.266 | 4022 | 48 | 12 | metal | 0 |
| n4096-d384-ns1 | 4096 | auto | 1 | 0.138 | 0.149 | 0.157 | 0.145 | 7139 | 48 | 12 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 1 | 0.528 | 0.583 | 0.639 | 0.579 | 1865 | 82 | 30 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 16 | 8.652 | 9.455 | 9.455 | 0.585 | 1844 | 82 | 30 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | metal | 1 | 0.559 | 0.603 | 0.675 | 0.598 | 1761 | 83 | 30 | metal | 0 |
| n16384-d384-ns1 | 16384 | metal | 16 | 8.988 | 9.307 | 9.307 | 0.594 | 1777 | 83 | 30 | metal | 0 |
| n16384-d384-ns1 | 16384 | auto | 1 | 0.559 | 0.610 | 0.662 | 0.604 | 1767 | 82 | 30 | metal | 0 |
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.099 | 2.233 | 2.309 | 2.222 | 473 | 192 | 109 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | cpu | 16 | 33.912 | 34.826 | 34.826 | 2.250 | 470 | 192 | 109 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.535 | 1.608 | 1.714 | 1.602 | 650 | 193 | 109 | metal | 0 |
| n65536-d384-ns1 | 65536 | metal | 16 | 24.513 | 24.847 | 24.847 | 1.583 | 649 | 193 | 109 | metal | 0 |
| n65536-d384-ns1 | 65536 | auto | 1 | 1.535 | 1.603 | 1.663 | 1.600 | 650 | 193 | 109 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 7.818 | 8.441 | 8.678 | 8.430 | 127 | 477 | 435 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | cpu | 16 | 133.559 | 136.491 | 136.491 | 8.738 | 120 | 477 | 435 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.228 | 5.534 | 5.779 | 5.526 | 189 | 477 | 435 | metal | 0 |
| n262144-d384-ns1 | 262144 | metal | 16 | 84.006 | 86.216 | 86.216 | 5.483 | 190 | 479 | 435 | metal | 0 |
| n262144-d384-ns1 | 262144 | auto | 1 | 5.127 | 5.343 | 5.773 | 5.339 | 194 | 477 | 435 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 35.343 | 39.727 | 40.221 | 39.679 | 28 | 2225 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 16 | 651.745 | 675.625 | 675.625 | 42.291 | 25 | 2225 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 19.882 | 20.712 | 21.526 | 20.699 | 50 | 2226 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 16 | 326.559 | 382.747 | 382.747 | 22.022 | 48 | 2226 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 19.396 | 20.531 | 21.272 | 20.521 | 51 | 2226 | 1741 | metal | 0 |
| n4096-d384-ns10 | 410 | cpu | 1 | 0.030 | 0.035 | 0.041 | 0.033 | 31137 | 2237 | 12 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | cpu | 16 | 0.486 | 0.567 | 0.567 | 0.032 | 32354 | 2237 | 12 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | metal | 1 | 0.193 | 0.227 | 0.254 | 0.223 | 5099 | 2237 | 12 | metal | 0 |
| n4096-d384-ns10 | 410 | metal | 16 | 2.955 | 3.306 | 3.306 | 0.201 | 5390 | 2237 | 12 | metal | 0 |
| n4096-d384-ns10 | 410 | auto | 1 | 0.030 | 0.037 | 0.043 | 0.034 | 32145 | 2237 | 12 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 1 | 0.069 | 0.084 | 0.094 | 0.081 | 13927 | 2267 | 30 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 16 | 1.106 | 1.271 | 1.271 | 0.077 | 14081 | 2267 | 30 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | metal | 1 | 0.242 | 0.286 | 0.452 | 0.280 | 4006 | 2268 | 30 | metal | 0 |
| n16384-d384-ns10 | 1638 | metal | 16 | 3.753 | 4.181 | 4.181 | 0.250 | 4236 | 2268 | 30 | metal | 0 |
| n16384-d384-ns10 | 1638 | auto | 1 | 0.069 | 0.092 | 0.096 | 0.089 | 13570 | 2267 | 30 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 1 | 0.246 | 0.277 | 0.289 | 0.275 | 3985 | 2376 | 109 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 16 | 3.948 | 4.149 | 4.149 | 0.267 | 4024 | 2376 | 109 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | metal | 1 | 0.399 | 0.424 | 0.456 | 0.419 | 2494 | 2376 | 109 | metal | 0 |
| n65536-d384-ns10 | 6554 | metal | 16 | 6.324 | 6.887 | 6.887 | 0.414 | 2531 | 2376 | 109 | metal | 0 |
| n65536-d384-ns10 | 6554 | auto | 1 | 0.232 | 0.260 | 0.269 | 0.256 | 4239 | 2376 | 109 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 1 | 0.848 | 0.950 | 0.995 | 0.944 | 1158 | 593 | 434 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 16 | 13.554 | 13.877 | 13.877 | 0.886 | 1180 | 593 | 434 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | metal | 1 | 0.790 | 0.882 | 0.952 | 0.875 | 1226 | 594 | 434 | metal | 0 |
| n262144-d384-ns10 | 26214 | metal | 16 | 13.294 | 13.781 | 13.781 | 0.883 | 1209 | 594 | 434 | metal | 0 |
| n262144-d384-ns10 | 26214 | auto | 1 | 0.783 | 0.831 | 0.883 | 0.828 | 1268 | 594 | 434 | metal | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 1 | 3.155 | 3.391 | 3.497 | 3.377 | 314 | 1785 | 1738 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 16 | 50.877 | 54.611 | 54.611 | 3.533 | 309 | 1785 | 1738 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | metal | 1 | 2.284 | 2.440 | 2.844 | 2.433 | 434 | 1785 | 1738 | metal | 0 |
| n1048576-d384-ns10 | 104858 | metal | 16 | 37.190 | 39.190 | 39.190 | 2.490 | 429 | 1785 | 1738 | metal | 0 |
| n1048576-d384-ns10 | 104858 | auto | 1 | 2.261 | 2.400 | 2.480 | 2.392 | 442 | 1785 | 1738 | metal | 0 |
| n4096-d768-ns1 | 4096 | cpu | 1 | 0.242 | 0.269 | 0.295 | 0.262 | 4040 | 1813 | 24 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | cpu | 16 | 3.989 | 4.123 | 4.123 | 0.264 | 4019 | 1813 | 24 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | metal | 1 | 0.398 | 0.430 | 0.507 | 0.424 | 2484 | 1813 | 24 | metal | 0 |
| n4096-d768-ns1 | 4096 | metal | 16 | 6.466 | 7.538 | 7.538 | 0.433 | 2458 | 1813 | 24 | metal | 0 |
| n4096-d768-ns1 | 4096 | auto | 1 | 0.246 | 0.276 | 0.307 | 0.269 | 4022 | 1813 | 24 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 1 | 1.035 | 1.123 | 1.188 | 1.110 | 954 | 1873 | 60 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 16 | 16.814 | 17.481 | 17.481 | 1.125 | 949 | 1873 | 60 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | metal | 1 | 0.847 | 0.932 | 1.027 | 0.926 | 1161 | 1873 | 60 | metal | 0 |
| n16384-d768-ns1 | 16384 | metal | 16 | 13.618 | 14.255 | 14.255 | 0.915 | 1174 | 1873 | 60 | metal | 0 |
| n16384-d768-ns1 | 16384 | auto | 1 | 0.846 | 0.921 | 1.054 | 0.914 | 1160 | 1873 | 60 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 3.901 | 4.379 | 4.869 | 4.364 | 251 | 363 | 217 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | cpu | 16 | 63.158 | 71.004 | 71.004 | 4.338 | 252 | 363 | 217 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.666 | 3.083 | 3.553 | 3.076 | 367 | 357 | 217 | metal | 0 |
| n65536-d768-ns1 | 65536 | metal | 16 | 43.047 | 46.878 | 46.878 | 2.876 | 370 | 357 | 217 | metal | 0 |
| n65536-d768-ns1 | 65536 | auto | 1 | 2.619 | 2.817 | 3.081 | 2.812 | 378 | 363 | 217 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 17.953 | 18.943 | 19.908 | 18.933 | 56 | 1223 | 867 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | cpu | 16 | 333.854 | 343.980 | 343.980 | 22.109 | 49 | 1223 | 867 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.371 | 9.823 | 10.063 | 9.813 | 106 | 1223 | 867 | metal | 0 |
| n262144-d768-ns1 | 262144 | metal | 16 | 151.684 | 162.476 | 162.476 | 10.123 | 104 | 1223 | 867 | metal | 0 |
| n262144-d768-ns1 | 262144 | auto | 1 | 9.709 | 10.276 | 10.601 | 10.264 | 102 | 1223 | 867 | metal | 0 |
| n4096-d768-ns10 | 410 | cpu | 1 | 0.040 | 0.045 | 0.051 | 0.043 | 24337 | 1223 | 24 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | cpu | 16 | 0.658 | 0.815 | 0.815 | 0.050 | 23489 | 1223 | 24 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | metal | 1 | 0.220 | 0.247 | 0.298 | 0.245 | 4525 | 1223 | 24 | metal | 0 |
| n4096-d768-ns10 | 410 | metal | 16 | 3.229 | 3.507 | 3.507 | 0.225 | 4904 | 1224 | 24 | metal | 0 |
| n4096-d768-ns10 | 410 | auto | 1 | 0.040 | 0.046 | 0.051 | 0.044 | 24200 | 1223 | 24 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 1 | 0.117 | 0.134 | 0.150 | 0.131 | 8329 | 1223 | 60 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 16 | 1.912 | 2.054 | 2.054 | 0.132 | 8280 | 1223 | 60 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | metal | 1 | 0.281 | 0.305 | 0.369 | 0.302 | 3506 | 1223 | 60 | metal | 0 |
| n16384-d768-ns10 | 1638 | metal | 16 | 4.402 | 5.367 | 5.367 | 0.321 | 3521 | 1234 | 60 | metal | 0 |
| n16384-d768-ns10 | 1638 | auto | 1 | 0.118 | 0.136 | 0.153 | 0.134 | 8217 | 1223 | 60 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 1 | 0.427 | 0.462 | 0.484 | 0.455 | 2308 | 269 | 217 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 16 | 6.938 | 7.490 | 7.490 | 0.484 | 2288 | 269 | 217 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | metal | 1 | 0.508 | 0.570 | 0.656 | 0.563 | 1929 | 270 | 217 | metal | 0 |
| n65536-d768-ns10 | 6554 | metal | 16 | 8.098 | 8.827 | 8.827 | 0.545 | 1964 | 270 | 217 | metal | 0 |
| n65536-d768-ns10 | 6554 | auto | 1 | 0.452 | 0.513 | 0.542 | 0.505 | 2181 | 269 | 217 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 1 | 1.591 | 1.719 | 1.766 | 1.710 | 622 | 1136 | 866 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 16 | 25.963 | 27.683 | 27.683 | 1.762 | 611 | 1136 | 866 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | metal | 1 | 1.237 | 1.319 | 1.365 | 1.314 | 800 | 1137 | 866 | metal | 0 |
| n262144-d768-ns10 | 26214 | metal | 16 | 19.976 | 20.981 | 20.981 | 1.325 | 800 | 1137 | 866 | metal | 0 |
| n262144-d768-ns10 | 26214 | auto | 1 | 1.266 | 1.333 | 1.397 | 1.327 | 789 | 1137 | 866 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.151 | 0.309 | 0.49x | 0.149 | -1% |
| n4096-d384-ns1 | 16 | 2.293 | 4.414 | 0.52x | – | – |
| n16384-d384-ns1 | 1 | 0.583 | 0.603 | 0.97x | 0.610 | +5% |
| n16384-d384-ns1 | 16 | 9.455 | 9.307 | 1.02x | – | – |
| n65536-d384-ns1 | 1 | 2.233 | 1.608 | 1.39x | 1.603 | -28% |
| n65536-d384-ns1 | 16 | 34.826 | 24.847 | 1.40x | – | – |
| n262144-d384-ns1 | 1 | 8.441 | 5.534 | 1.53x | 5.343 | -37% |
| n262144-d384-ns1 | 16 | 136.491 | 86.216 | 1.58x | – | – |
| n1048576-d384-ns1 | 1 | 39.727 | 20.712 | 1.92x | 20.531 | -48% |
| n1048576-d384-ns1 | 16 | 675.625 | 382.747 | 1.77x | – | – |
| n4096-d384-ns10 | 1 | 0.035 | 0.227 | 0.16x | 0.037 | +4% |
| n4096-d384-ns10 | 16 | 0.567 | 3.306 | 0.17x | – | – |
| n16384-d384-ns10 | 1 | 0.084 | 0.286 | 0.29x | 0.092 | +10% |
| n16384-d384-ns10 | 16 | 1.271 | 4.181 | 0.30x | – | – |
| n65536-d384-ns10 | 1 | 0.277 | 0.424 | 0.65x | 0.260 | -6% |
| n65536-d384-ns10 | 16 | 4.149 | 6.887 | 0.60x | – | – |
| n262144-d384-ns10 | 1 | 0.950 | 0.882 | 1.08x | 0.831 | -13% |
| n262144-d384-ns10 | 16 | 13.877 | 13.781 | 1.01x | – | – |
| n1048576-d384-ns10 | 1 | 3.391 | 2.440 | 1.39x | 2.400 | -29% |
| n1048576-d384-ns10 | 16 | 54.611 | 39.190 | 1.39x | – | – |
| n4096-d768-ns1 | 1 | 0.269 | 0.430 | 0.62x | 0.276 | +3% |
| n4096-d768-ns1 | 16 | 4.123 | 7.538 | 0.55x | – | – |
| n16384-d768-ns1 | 1 | 1.123 | 0.932 | 1.21x | 0.921 | -18% |
| n16384-d768-ns1 | 16 | 17.481 | 14.255 | 1.23x | – | – |
| n65536-d768-ns1 | 1 | 4.379 | 3.083 | 1.42x | 2.817 | -36% |
| n65536-d768-ns1 | 16 | 71.004 | 46.878 | 1.51x | – | – |
| n262144-d768-ns1 | 1 | 18.943 | 9.823 | 1.93x | 10.276 | -46% |
| n262144-d768-ns1 | 16 | 343.980 | 162.476 | 2.12x | – | – |
| n4096-d768-ns10 | 1 | 0.045 | 0.247 | 0.18x | 0.046 | +1% |
| n4096-d768-ns10 | 16 | 0.815 | 3.507 | 0.23x | – | – |
| n16384-d768-ns10 | 1 | 0.134 | 0.305 | 0.44x | 0.136 | +2% |
| n16384-d768-ns10 | 16 | 2.054 | 5.367 | 0.38x | – | – |
| n65536-d768-ns10 | 1 | 0.462 | 0.570 | 0.81x | 0.513 | +11% |
| n65536-d768-ns10 | 16 | 7.490 | 8.827 | 0.85x | – | – |
| n262144-d768-ns10 | 1 | 1.719 | 1.319 | 1.30x | 1.333 | -22% |
| n262144-d768-ns10 | 16 | 27.683 | 20.981 | 1.32x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.245 | 0.013 | 0.227 | 0.007 | 0.053 |
| n16384-d384-ns1 | 1 | 0.512 | 0.014 | 0.494 | 0.019 | 0.295 |
| n65536-d384-ns1 | 1 | 1.404 | 0.014 | 1.376 | 0.092 | 1.123 |
| n262144-d384-ns1 | 1 | 4.902 | 0.022 | 4.875 | 0.257 | 4.642 |
| n1048576-d384-ns1 | 1 | 18.667 | 0.040 | 18.613 | 1.046 | 18.315 |
| n4096-d384-ns10 | 1 | 0.170 | 0.012 | 0.152 | 0.002 | 0.011 |
| n16384-d384-ns10 | 1 | 0.213 | 0.013 | 0.196 | 0.005 | 0.037 |
| n65536-d384-ns10 | 1 | 0.351 | 0.013 | 0.334 | 0.011 | 0.118 |
| n262144-d384-ns10 | 1 | 0.702 | 0.014 | 0.682 | 0.031 | 0.461 |
| n1048576-d384-ns10 | 1 | 2.107 | 0.018 | 2.082 | 0.111 | 1.869 |
| n4096-d768-ns1 | 1 | 0.366 | 0.013 | 0.348 | 0.008 | 0.145 |
| n16384-d768-ns1 | 1 | 0.797 | 0.015 | 0.775 | 0.020 | 0.575 |
| n65536-d768-ns1 | 1 | 2.543 | 0.019 | 2.517 | 0.073 | 2.299 |
| n262144-d768-ns1 | 1 | 9.061 | 0.016 | 9.021 | 0.263 | 8.738 |
| n4096-d768-ns10 | 1 | 0.194 | 0.012 | 0.179 | 0.002 | 0.019 |
| n16384-d768-ns10 | 1 | 0.251 | 0.010 | 0.235 | 0.004 | 0.064 |
| n65536-d768-ns10 | 1 | 0.456 | 0.014 | 0.437 | 0.009 | 0.237 |
| n262144-d768-ns10 | 1 | 1.152 | 0.016 | 1.129 | 0.034 | 0.916 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 21.7 | 0.452 | 9 | 48 |
| n4096-d384-ns1 | metal | 22.7 | 1.877 | 9 | 48 |
| n4096-d384-ns1 | auto | 22.0 | 0.570 | 9 | 48 |
| n16384-d384-ns1 | cpu | 81.9 | 0.892 | 34 | 82 |
| n16384-d384-ns1 | metal | 82.6 | 2.337 | 34 | 82 |
| n16384-d384-ns1 | auto | 81.9 | 2.282 | 34 | 82 |
| n65536-d384-ns1 | cpu | 370.4 | 2.451 | 137 | 192 |
| n65536-d384-ns1 | metal | 344.8 | 4.133 | 137 | 193 |
| n65536-d384-ns1 | auto | 357.6 | 4.053 | 137 | 193 |
| n262144-d384-ns1 | cpu | 1568.5 | 13.498 | 549 | 477 |
| n262144-d384-ns1 | metal | 1696.7 | 11.298 | 549 | 477 |
| n262144-d384-ns1 | auto | 1589.3 | 11.107 | 549 | 477 |
| n1048576-d384-ns1 | cpu | 11315.4 | 69.139 | 2198 | 2225 |
| n1048576-d384-ns1 | metal | 8299.8 | 54.100 | 2198 | 2226 |
| n1048576-d384-ns1 | auto | 9584.0 | 54.723 | 2198 | 2226 |
| n4096-d384-ns10 | cpu | 36.4 | 0.339 | 9 | 2237 |
| n4096-d384-ns10 | metal | 22.6 | 2.074 | 9 | 2237 |
| n4096-d384-ns10 | auto | 22.2 | 0.356 | 9 | 2237 |
| n16384-d384-ns10 | cpu | 76.0 | 0.391 | 34 | 2267 |
| n16384-d384-ns10 | metal | 76.5 | 1.972 | 34 | 2268 |
| n16384-d384-ns10 | auto | 78.1 | 0.391 | 34 | 2267 |
| n65536-d384-ns10 | cpu | 375.9 | 0.611 | 137 | 2376 |
| n65536-d384-ns10 | metal | 354.5 | 3.102 | 137 | 2376 |
| n65536-d384-ns10 | auto | 349.4 | 0.556 | 137 | 2376 |
| n262144-d384-ns10 | cpu | 1639.0 | 1.260 | 549 | 593 |
| n262144-d384-ns10 | metal | 1646.6 | 7.545 | 549 | 594 |
| n262144-d384-ns10 | auto | 1588.8 | 7.630 | 549 | 594 |
| n1048576-d384-ns10 | cpu | 6692.0 | 3.655 | 2197 | 1785 |
| n1048576-d384-ns10 | metal | 6295.8 | 29.289 | 2197 | 1785 |
| n1048576-d384-ns10 | auto | 6290.8 | 25.544 | 2197 | 1785 |
| n4096-d768-ns1 | cpu | 37.1 | 0.570 | 17 | 1813 |
| n4096-d768-ns1 | metal | 35.7 | 2.907 | 17 | 1813 |
| n4096-d768-ns1 | auto | 36.5 | 1.278 | 17 | 1813 |
| n16384-d768-ns1 | cpu | 176.7 | 1.452 | 66 | 1873 |
| n16384-d768-ns1 | metal | 172.1 | 2.972 | 66 | 1873 |
| n16384-d768-ns1 | auto | 175.3 | 2.986 | 66 | 1873 |
| n65536-d768-ns1 | cpu | 663.5 | 4.709 | 265 | 363 |
| n65536-d768-ns1 | metal | 694.4 | 6.973 | 265 | 357 |
| n65536-d768-ns1 | auto | 691.6 | 6.552 | 265 | 360 |
| n262144-d768-ns1 | cpu | 3838.5 | 17.503 | 1062 | 1223 |
| n262144-d768-ns1 | metal | 3407.7 | 21.693 | 1062 | 1223 |
| n262144-d768-ns1 | auto | 3398.9 | 23.517 | 1062 | 1223 |
| n4096-d768-ns10 | cpu | 35.1 | 0.319 | 17 | 1223 |
| n4096-d768-ns10 | metal | 34.9 | 1.529 | 17 | 1223 |
| n4096-d768-ns10 | auto | 35.0 | 0.323 | 17 | 1223 |
| n16384-d768-ns10 | cpu | 162.0 | 0.429 | 66 | 1223 |
| n16384-d768-ns10 | metal | 160.8 | 2.266 | 66 | 1223 |
| n16384-d768-ns10 | auto | 159.2 | 0.440 | 66 | 1223 |
| n65536-d768-ns10 | cpu | 649.1 | 0.806 | 265 | 269 |
| n65536-d768-ns10 | metal | 713.8 | 4.599 | 265 | 270 |
| n65536-d768-ns10 | auto | 672.4 | 0.797 | 265 | 269 |
| n262144-d768-ns10 | cpu | 2991.3 | 1.975 | 1062 | 1136 |
| n262144-d768-ns10 | metal | 3016.5 | 13.609 | 1062 | 1137 |
| n262144-d768-ns10 | auto | 3088.2 | 12.984 | 1062 | 1137 |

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
| n65536-d768-ns1 | cpu | 1 | 0.3 | 4.5 | 3/3 |
| n65536-d768-ns1 | cpu | 100 | 2.2 | 6.3 | 3/3 |
| n65536-d768-ns1 | cpu | 1000 | 24.8 | 29.1 | 3/3 |
| n65536-d768-ns1 | metal | 1 | 0.2 | 2.9 | 3/3 |
| n65536-d768-ns1 | metal | 100 | 1.9 | 4.7 | 3/3 |
| n65536-d768-ns1 | metal | 1000 | 21.3 | 24.4 | 3/3 |
| n262144-d384-ns1 | cpu | 1 | 0.3 | 8.0 | 3/3 |
| n262144-d384-ns1 | cpu | 100 | 1.3 | 9.1 | 3/3 |
| n262144-d384-ns1 | cpu | 1000 | 10.0 | 17.9 | 3/3 |
| n262144-d384-ns1 | metal | 1 | 0.3 | 5.6 | 3/3 |
| n262144-d384-ns1 | metal | 100 | 1.2 | 6.3 | 3/3 |
| n262144-d384-ns1 | metal | 1000 | 9.8 | 15.4 | 3/3 |

V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size.

## Concurrent search (closed loop, one handle, median across runs)

| dataset | backend | clients | QPS | vs 1 client | p50 ms | p95 ms | p99 ms | errors |
|---|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 1 | 6234 | 1.00x | 0.161 | 0.204 | 0.262 | 0 |
| n4096-d384-ns1 | cpu | 2 | 11319 | 1.82x | 0.172 | 0.201 | 0.212 | 0 |
| n4096-d384-ns1 | cpu | 4 | 15520 | 2.49x | 0.259 | 0.312 | 0.335 | 0 |
| n4096-d384-ns1 | cpu | 8 | 21988 | 3.53x | 0.269 | 0.581 | 1.662 | 0 |
| n4096-d384-ns1 | metal | 1 | 3350 | 1.00x | 0.296 | 0.336 | 0.391 | 0 |
| n4096-d384-ns1 | metal | 2 | 5804 | 1.73x | 0.342 | 0.374 | 0.432 | 0 |
| n4096-d384-ns1 | metal | 4 | 12555 | 3.75x | 0.308 | 0.438 | 0.526 | 0 |
| n4096-d384-ns1 | metal | 8 | 13548 | 4.04x | 0.553 | 0.873 | 1.320 | 0 |
| n65536-d384-ns1 | cpu | 1 | 359 | 1.00x | 2.676 | 3.790 | 3.898 | 0 |
| n65536-d384-ns1 | cpu | 2 | 566 | 1.58x | 3.389 | 3.936 | 4.893 | 0 |
| n65536-d384-ns1 | cpu | 4 | 656 | 1.83x | 6.071 | 7.335 | 7.998 | 0 |
| n65536-d384-ns1 | cpu | 8 | 605 | 1.68x | 11.478 | 26.126 | 37.086 | 0 |
| n65536-d384-ns1 | metal | 1 | 640 | 1.00x | 1.542 | 1.690 | 1.774 | 0 |
| n65536-d384-ns1 | metal | 2 | 769 | 1.20x | 2.369 | 3.159 | 8.692 | 0 |
| n65536-d384-ns1 | metal | 4 | 603 | 0.94x | 5.068 | 14.120 | 15.681 | 0 |
| n65536-d384-ns1 | metal | 8 | 711 | 1.11x | 11.997 | 15.632 | 16.895 | 0 |
| n262144-d384-ns1 | cpu | 1 | 95 | 1.00x | 10.523 | 11.526 | 11.876 | 0 |
| n262144-d384-ns1 | cpu | 2 | 129 | 1.36x | 15.060 | 17.727 | 18.508 | 0 |
| n262144-d384-ns1 | cpu | 4 | 157 | 1.66x | 25.774 | 28.627 | 29.972 | 0 |
| n262144-d384-ns1 | cpu | 8 | 147 | 1.55x | 53.613 | 76.660 | 97.182 | 0 |
| n262144-d384-ns1 | metal | 1 | 183 | 1.00x | 5.321 | 6.268 | 6.722 | 0 |
| n262144-d384-ns1 | metal | 2 | 194 | 1.06x | 9.242 | 16.872 | 19.460 | 0 |
| n262144-d384-ns1 | metal | 4 | 162 | 0.89x | 21.871 | 45.975 | 59.413 | 0 |
| n262144-d384-ns1 | metal | 8 | 186 | 1.02x | 40.923 | 61.927 | 64.400 | 0 |

## Service level (loopback TCP, sequential client, median across runs)

| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |
|---|---|---|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | http | cached_vector | 6.930 | 7.928 | 8.090 | 0 |  |
| n65536-d768-ns1 | cpu | grpc | cached_vector | 6.605 | 7.620 | 7.755 | 0 |  |
| n65536-d768-ns1 | cpu | http | text | 15.547 | 18.792 | 21.141 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n65536-d768-ns1 | metal | http | cached_vector | 2.946 | 3.117 | 3.214 | 0 |  |
| n65536-d768-ns1 | metal | grpc | cached_vector | 2.756 | 2.984 | 3.190 | 0 |  |
| n65536-d768-ns1 | metal | http | text | 13.903 | 19.373 | 21.835 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n262144-d384-ns1 | cpu | http | cached_vector | 10.241 | 10.937 | 11.178 | 0 |  |
| n262144-d384-ns1 | cpu | grpc | cached_vector | 10.132 | 10.865 | 11.160 | 0 |  |
| n262144-d384-ns1 | metal | http | cached_vector | 5.501 | 6.131 | 6.629 | 0 |  |
| n262144-d384-ns1 | metal | grpc | cached_vector | 5.221 | 5.466 | 5.601 | 0 |  |

## Sustained closed loop

| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |
|---|---|---|---|---|---|---|---|---|---|---|
| n262144-d384-ns1 | cpu | 4 | 10m0s | 140 | 27.972 | 35.107 | 40.428 | 0 | 883–901 | -8 |
| n262144-d384-ns1 | metal | 4 | 10m0s | 187 | 19.819 | 33.347 | 39.584 | 0 | 646–654 | -40 |

cpu per interval: 153 qps/p95 31.78ms; 136 qps/p95 35.83ms; 137 qps/p95 36.02ms; 138 qps/p95 35.33ms; 138 qps/p95 35.61ms; 139 qps/p95 34.42ms; 139 qps/p95 36.02ms; 140 qps/p95 34.62ms; 138 qps/p95 35.53ms; 141 qps/p95 34.67ms; 0 qps/p95 257.90ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

metal per interval: 182 qps/p95 34.48ms; 190 qps/p95 32.90ms; 191 qps/p95 32.36ms; 188 qps/p95 32.78ms; 185 qps/p95 33.79ms; 185 qps/p95 33.60ms; 188 qps/p95 32.82ms; 184 qps/p95 33.78ms; 185 qps/p95 33.48ms; 187 qps/p95 33.03ms; 0 qps/p95 145.59ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
