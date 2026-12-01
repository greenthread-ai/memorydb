# MemoryDB benchmark — 20261201T082448Z-a6ff59c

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
| available_mem_bytes | 9028698112 |
| swap_used_bytes | 1622996418 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | a6ff59c |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | gopls 334MB; claude 299MB; llama-server 236MB; Terminal 168MB; claude 164MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Phase 5 formal run (batched scoring, CPU lanes 2). Quiet machine: Chrome/Slack/Teams/VM/Docker closed; editor and terminal only. AC power; fanless M2 Air, thermal throttling observed in long runs (backend/batching order rotates per run). |

Started 2026-12-01T08:24:48Z, finished 2026-12-01T09:07:55Z. Process peak RSS 2389 MiB. Swap used before/after: 1548 / 1540 MiB. Errors: 0.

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
| n4096-d384-ns1 | 4096 | cpu | 1 | 0.116 | 0.128 | 0.139 | 0.126 | 8432 | 48 | 12 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | cpu | 16 | 1.900 | 2.052 | 2.052 | 0.133 | 8293 | 48 | 12 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | metal | 1 | 0.292 | 0.319 | 0.376 | 0.317 | 3389 | 49 | 12 | metal | 0 |
| n4096-d384-ns1 | 4096 | metal | 16 | 4.754 | 5.093 | 5.093 | 0.309 | 3360 | 49 | 12 | metal | 0 |
| n4096-d384-ns1 | 4096 | auto | 1 | 0.114 | 0.129 | 0.138 | 0.127 | 8576 | 48 | 12 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 1 | 0.469 | 0.537 | 0.614 | 0.527 | 2089 | 81 | 30 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 16 | 7.673 | 8.080 | 8.080 | 0.519 | 2099 | 81 | 30 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | metal | 1 | 0.567 | 0.628 | 0.675 | 0.625 | 1741 | 82 | 30 | metal | 0 |
| n16384-d384-ns1 | 16384 | metal | 16 | 9.139 | 9.700 | 9.700 | 0.623 | 1744 | 82 | 30 | metal | 0 |
| n16384-d384-ns1 | 16384 | auto | 1 | 0.566 | 0.625 | 0.682 | 0.619 | 1736 | 81 | 30 | metal | 0 |
| n65536-d384-ns1 | 65536 | cpu | 1 | 1.977 | 2.109 | 2.243 | 2.097 | 502 | 192 | 109 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | cpu | 16 | 31.799 | 32.814 | 32.814 | 2.108 | 500 | 192 | 109 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.545 | 1.599 | 1.788 | 1.596 | 647 | 192 | 109 | metal | 0 |
| n65536-d384-ns1 | 65536 | metal | 16 | 24.604 | 25.213 | 25.213 | 1.583 | 649 | 192 | 109 | metal | 0 |
| n65536-d384-ns1 | 65536 | auto | 1 | 1.541 | 1.599 | 1.760 | 1.595 | 647 | 192 | 109 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 7.793 | 8.221 | 8.379 | 8.208 | 127 | 519 | 435 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | cpu | 16 | 125.606 | 127.413 | 127.413 | 8.250 | 127 | 519 | 435 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.096 | 5.240 | 5.507 | 5.235 | 196 | 520 | 435 | metal | 0 |
| n262144-d384-ns1 | 262144 | metal | 16 | 81.610 | 82.976 | 82.976 | 5.216 | 196 | 522 | 435 | metal | 0 |
| n262144-d384-ns1 | 262144 | auto | 1 | 5.108 | 5.254 | 5.532 | 5.249 | 195 | 628 | 435 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 31.204 | 32.074 | 32.441 | 32.062 | 32 | 1794 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 16 | 501.239 | 502.678 | 502.678 | 32.081 | 32 | 1794 | 1741 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 19.186 | 19.626 | 20.544 | 19.621 | 52 | 1795 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 16 | 307.640 | 310.050 | 310.050 | 19.630 | 52 | 1795 | 1741 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 19.182 | 19.682 | 20.486 | 19.674 | 52 | 1795 | 1741 | metal | 0 |
| n4096-d384-ns10 | 410 | cpu | 1 | 0.027 | 0.033 | 0.037 | 0.030 | 34906 | 1795 | 12 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | cpu | 16 | 0.433 | 0.471 | 0.471 | 0.027 | 36432 | 1795 | 12 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | metal | 1 | 0.205 | 0.226 | 0.293 | 0.223 | 4843 | 1796 | 12 | metal | 0 |
| n4096-d384-ns10 | 410 | metal | 16 | 3.120 | 3.378 | 3.378 | 0.211 | 5114 | 1796 | 12 | metal | 0 |
| n4096-d384-ns10 | 410 | auto | 1 | 0.027 | 0.035 | 0.043 | 0.033 | 34407 | 1795 | 12 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 1 | 0.067 | 0.083 | 0.092 | 0.081 | 14294 | 1825 | 30 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 16 | 1.082 | 1.256 | 1.256 | 0.077 | 14468 | 1825 | 30 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | metal | 1 | 0.242 | 0.287 | 0.355 | 0.284 | 3935 | 1825 | 30 | metal | 0 |
| n16384-d384-ns10 | 1638 | metal | 16 | 3.761 | 4.229 | 4.229 | 0.251 | 4188 | 1825 | 30 | metal | 0 |
| n16384-d384-ns10 | 1638 | auto | 1 | 0.067 | 0.080 | 0.087 | 0.078 | 14457 | 1825 | 30 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 1 | 0.235 | 0.278 | 0.298 | 0.275 | 4155 | 1934 | 109 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 16 | 3.770 | 4.045 | 4.045 | 0.262 | 4209 | 1934 | 109 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | metal | 1 | 0.401 | 0.431 | 0.464 | 0.425 | 2452 | 1934 | 109 | metal | 0 |
| n65536-d384-ns10 | 6554 | metal | 16 | 6.488 | 7.077 | 7.077 | 0.426 | 2450 | 1934 | 109 | metal | 0 |
| n65536-d384-ns10 | 6554 | auto | 1 | 0.231 | 0.261 | 0.283 | 0.258 | 4260 | 1934 | 109 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 1 | 0.854 | 0.927 | 1.024 | 0.919 | 1151 | 636 | 434 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 16 | 13.836 | 14.534 | 14.534 | 0.915 | 1155 | 636 | 434 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | metal | 1 | 0.839 | 0.885 | 0.938 | 0.881 | 1201 | 637 | 434 | metal | 0 |
| n262144-d384-ns10 | 26214 | metal | 16 | 13.415 | 13.613 | 13.613 | 0.882 | 1199 | 637 | 434 | metal | 0 |
| n262144-d384-ns10 | 26214 | auto | 1 | 0.853 | 0.898 | 0.984 | 0.893 | 1183 | 637 | 434 | metal | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 1 | 3.231 | 3.465 | 3.631 | 3.457 | 307 | 1787 | 1738 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 16 | 51.581 | 52.436 | 52.436 | 3.378 | 310 | 1787 | 1738 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | metal | 1 | 2.262 | 2.346 | 2.510 | 2.343 | 442 | 1787 | 1738 | metal | 0 |
| n1048576-d384-ns10 | 104858 | metal | 16 | 36.175 | 37.229 | 37.229 | 2.337 | 442 | 1787 | 1738 | metal | 0 |
| n1048576-d384-ns10 | 104858 | auto | 1 | 2.262 | 2.343 | 2.508 | 2.335 | 441 | 1787 | 1738 | metal | 0 |
| n4096-d768-ns1 | 4096 | cpu | 1 | 0.238 | 0.267 | 0.302 | 0.264 | 4122 | 1814 | 24 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | cpu | 16 | 3.840 | 3.987 | 3.987 | 0.259 | 4094 | 1814 | 24 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | metal | 1 | 0.406 | 0.428 | 0.489 | 0.424 | 2432 | 1814 | 24 | metal | 0 |
| n4096-d768-ns1 | 4096 | metal | 16 | 6.581 | 6.867 | 6.867 | 0.433 | 2437 | 1814 | 24 | metal | 0 |
| n4096-d768-ns1 | 4096 | auto | 1 | 0.242 | 0.260 | 0.289 | 0.258 | 4090 | 1814 | 24 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 1 | 1.167 | 1.258 | 1.396 | 1.248 | 847 | 1874 | 60 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 16 | 18.761 | 19.496 | 19.496 | 1.245 | 849 | 1874 | 60 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | metal | 1 | 0.914 | 0.961 | 1.143 | 0.956 | 1101 | 1875 | 60 | metal | 0 |
| n16384-d768-ns1 | 16384 | metal | 16 | 14.426 | 15.144 | 15.144 | 0.954 | 1107 | 1875 | 60 | metal | 0 |
| n16384-d768-ns1 | 16384 | auto | 1 | 0.916 | 0.957 | 1.012 | 0.952 | 1101 | 1875 | 60 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 5.347 | 5.670 | 5.874 | 5.651 | 186 | 282 | 217 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | cpu | 16 | 85.975 | 87.094 | 87.094 | 5.621 | 186 | 282 | 217 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.613 | 2.708 | 2.963 | 2.704 | 381 | 277 | 217 | metal | 0 |
| n65536-d768-ns1 | 65536 | metal | 16 | 41.808 | 42.207 | 42.207 | 2.690 | 383 | 277 | 217 | metal | 0 |
| n65536-d768-ns1 | 65536 | auto | 1 | 2.616 | 2.704 | 2.934 | 2.699 | 381 | 283 | 217 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 21.441 | 21.935 | 22.285 | 21.923 | 46 | 1143 | 867 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | cpu | 16 | 344.260 | 346.169 | 346.169 | 21.980 | 46 | 1143 | 867 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.385 | 9.615 | 10.595 | 9.609 | 106 | 1143 | 867 | metal | 0 |
| n262144-d768-ns1 | 262144 | metal | 16 | 150.276 | 152.157 | 152.157 | 9.549 | 106 | 1143 | 867 | metal | 0 |
| n262144-d768-ns1 | 262144 | auto | 1 | 9.382 | 9.586 | 9.965 | 9.578 | 106 | 1143 | 867 | metal | 0 |
| n4096-d768-ns10 | 410 | cpu | 1 | 0.040 | 0.054 | 0.063 | 0.052 | 23543 | 1167 | 24 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | cpu | 16 | 0.640 | 0.812 | 0.812 | 0.048 | 24434 | 1167 | 24 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | metal | 1 | 0.227 | 0.253 | 0.295 | 0.250 | 4374 | 1167 | 24 | metal | 0 |
| n4096-d768-ns10 | 410 | metal | 16 | 3.498 | 3.901 | 3.901 | 0.233 | 4521 | 1167 | 24 | metal | 0 |
| n4096-d768-ns10 | 410 | auto | 1 | 0.040 | 0.051 | 0.064 | 0.050 | 23974 | 1167 | 24 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 1 | 0.142 | 0.187 | 0.200 | 0.181 | 6773 | 1227 | 60 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 16 | 2.249 | 2.824 | 2.824 | 0.171 | 6938 | 1227 | 60 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | metal | 1 | 0.302 | 0.327 | 0.379 | 0.323 | 3270 | 1228 | 60 | metal | 0 |
| n16384-d768-ns10 | 1638 | metal | 16 | 4.794 | 5.209 | 5.209 | 0.320 | 3273 | 1238 | 60 | metal | 0 |
| n16384-d768-ns10 | 1638 | auto | 1 | 0.139 | 0.174 | 0.202 | 0.172 | 6951 | 1227 | 60 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 1 | 0.606 | 0.711 | 0.746 | 0.702 | 1599 | 1238 | 217 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 16 | 9.999 | 10.395 | 10.395 | 0.704 | 1596 | 1238 | 217 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | metal | 1 | 0.512 | 0.575 | 0.617 | 0.567 | 1921 | 1238 | 217 | metal | 0 |
| n65536-d768-ns10 | 6554 | metal | 16 | 8.244 | 8.978 | 8.978 | 0.564 | 1922 | 1238 | 217 | metal | 0 |
| n65536-d768-ns10 | 6554 | auto | 1 | 0.602 | 0.714 | 0.762 | 0.708 | 1598 | 1238 | 217 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 1 | 2.284 | 2.702 | 2.821 | 2.692 | 417 | 1236 | 866 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 16 | 38.307 | 38.921 | 38.921 | 2.676 | 417 | 1236 | 866 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | metal | 1 | 1.283 | 1.337 | 1.448 | 1.332 | 781 | 1236 | 866 | metal | 0 |
| n262144-d768-ns10 | 26214 | metal | 16 | 20.344 | 21.235 | 21.235 | 1.333 | 782 | 1236 | 866 | metal | 0 |
| n262144-d768-ns10 | 26214 | auto | 1 | 1.284 | 1.332 | 1.387 | 1.328 | 783 | 1236 | 866 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.128 | 0.319 | 0.40x | 0.129 | +1% |
| n4096-d384-ns1 | 16 | 2.052 | 5.093 | 0.40x | – | – |
| n16384-d384-ns1 | 1 | 0.537 | 0.628 | 0.86x | 0.625 | +16% |
| n16384-d384-ns1 | 16 | 8.080 | 9.700 | 0.83x | – | – |
| n65536-d384-ns1 | 1 | 2.109 | 1.599 | 1.32x | 1.599 | -24% |
| n65536-d384-ns1 | 16 | 32.814 | 25.213 | 1.30x | – | – |
| n262144-d384-ns1 | 1 | 8.221 | 5.240 | 1.57x | 5.254 | -36% |
| n262144-d384-ns1 | 16 | 127.413 | 82.976 | 1.54x | – | – |
| n1048576-d384-ns1 | 1 | 32.074 | 19.626 | 1.63x | 19.682 | -39% |
| n1048576-d384-ns1 | 16 | 502.678 | 310.050 | 1.62x | – | – |
| n4096-d384-ns10 | 1 | 0.033 | 0.226 | 0.15x | 0.035 | +8% |
| n4096-d384-ns10 | 16 | 0.471 | 3.378 | 0.14x | – | – |
| n16384-d384-ns10 | 1 | 0.083 | 0.287 | 0.29x | 0.080 | -4% |
| n16384-d384-ns10 | 16 | 1.256 | 4.229 | 0.30x | – | – |
| n65536-d384-ns10 | 1 | 0.278 | 0.431 | 0.65x | 0.261 | -6% |
| n65536-d384-ns10 | 16 | 4.045 | 7.077 | 0.57x | – | – |
| n262144-d384-ns10 | 1 | 0.927 | 0.885 | 1.05x | 0.898 | -3% |
| n262144-d384-ns10 | 16 | 14.534 | 13.613 | 1.07x | – | – |
| n1048576-d384-ns10 | 1 | 3.465 | 2.346 | 1.48x | 2.343 | -32% |
| n1048576-d384-ns10 | 16 | 52.436 | 37.229 | 1.41x | – | – |
| n4096-d768-ns1 | 1 | 0.267 | 0.428 | 0.62x | 0.260 | -2% |
| n4096-d768-ns1 | 16 | 3.987 | 6.867 | 0.58x | – | – |
| n16384-d768-ns1 | 1 | 1.258 | 0.961 | 1.31x | 0.957 | -24% |
| n16384-d768-ns1 | 16 | 19.496 | 15.144 | 1.29x | – | – |
| n65536-d768-ns1 | 1 | 5.670 | 2.708 | 2.09x | 2.704 | -52% |
| n65536-d768-ns1 | 16 | 87.094 | 42.207 | 2.06x | – | – |
| n262144-d768-ns1 | 1 | 21.935 | 9.615 | 2.28x | 9.586 | -56% |
| n262144-d768-ns1 | 16 | 346.169 | 152.157 | 2.28x | – | – |
| n4096-d768-ns10 | 1 | 0.054 | 0.253 | 0.21x | 0.051 | -5% |
| n4096-d768-ns10 | 16 | 0.812 | 3.901 | 0.21x | – | – |
| n16384-d768-ns10 | 1 | 0.187 | 0.327 | 0.57x | 0.174 | -7% |
| n16384-d768-ns10 | 16 | 2.824 | 5.209 | 0.54x | – | – |
| n65536-d768-ns10 | 1 | 0.711 | 0.575 | 1.24x | 0.714 | +0% |
| n65536-d768-ns10 | 16 | 10.395 | 8.978 | 1.16x | – | – |
| n262144-d768-ns10 | 1 | 2.702 | 1.337 | 2.02x | 1.332 | -51% |
| n262144-d768-ns10 | 16 | 38.921 | 21.235 | 1.83x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.270 | 0.014 | 0.243 | 0.000 | 0.054 |
| n16384-d384-ns1 | 1 | 0.543 | 0.013 | 0.503 | 0.000 | 0.285 |
| n65536-d384-ns1 | 1 | 1.508 | 0.013 | 1.377 | 0.000 | 1.125 |
| n262144-d384-ns1 | 1 | 5.051 | 0.014 | 4.749 | 0.000 | 4.474 |
| n1048576-d384-ns1 | 1 | 19.123 | 0.021 | 18.106 | 0.000 | 17.793 |
| n4096-d384-ns10 | 1 | 0.185 | 0.009 | 0.165 | 0.000 | 0.009 |
| n16384-d384-ns10 | 1 | 0.220 | 0.012 | 0.201 | 0.000 | 0.034 |
| n65536-d384-ns10 | 1 | 0.366 | 0.013 | 0.338 | 0.000 | 0.120 |
| n262144-d384-ns10 | 1 | 0.796 | 0.013 | 0.693 | 0.000 | 0.460 |
| n1048576-d384-ns10 | 1 | 2.212 | 0.014 | 2.052 | 0.000 | 1.794 |
| n4096-d768-ns1 | 1 | 0.382 | 0.014 | 0.355 | 0.000 | 0.145 |
| n16384-d768-ns1 | 1 | 0.892 | 0.013 | 0.797 | 0.000 | 0.555 |
| n65536-d768-ns1 | 1 | 2.576 | 0.014 | 2.452 | 0.000 | 2.196 |
| n262144-d768-ns1 | 1 | 9.334 | 0.015 | 9.029 | 0.000 | 8.751 |
| n4096-d768-ns10 | 1 | 0.205 | 0.012 | 0.186 | 0.000 | 0.021 |
| n16384-d768-ns10 | 1 | 0.277 | 0.014 | 0.255 | 0.000 | 0.062 |
| n65536-d768-ns10 | 1 | 0.476 | 0.013 | 0.447 | 0.000 | 0.227 |
| n262144-d768-ns10 | 1 | 1.237 | 0.013 | 1.136 | 0.000 | 0.886 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 19.2 | 0.469 | 9 | 48 |
| n4096-d384-ns1 | metal | 19.7 | 1.692 | 9 | 49 |
| n4096-d384-ns1 | auto | 20.0 | 0.439 | 9 | 48 |
| n16384-d384-ns1 | cpu | 72.5 | 0.861 | 34 | 81 |
| n16384-d384-ns1 | metal | 72.7 | 2.157 | 34 | 81 |
| n16384-d384-ns1 | auto | 73.3 | 2.132 | 34 | 81 |
| n65536-d384-ns1 | cpu | 343.3 | 2.353 | 137 | 192 |
| n65536-d384-ns1 | metal | 338.9 | 4.063 | 137 | 192 |
| n65536-d384-ns1 | auto | 340.5 | 3.974 | 137 | 192 |
| n262144-d384-ns1 | cpu | 1483.0 | 8.716 | 549 | 519 |
| n262144-d384-ns1 | metal | 1454.8 | 11.024 | 549 | 520 |
| n262144-d384-ns1 | auto | 1444.8 | 11.193 | 549 | 628 |
| n1048576-d384-ns1 | cpu | 5885.5 | 31.704 | 2198 | 1794 |
| n1048576-d384-ns1 | metal | 6136.8 | 46.835 | 2198 | 1795 |
| n1048576-d384-ns1 | auto | 6102.2 | 46.291 | 2198 | 1795 |
| n4096-d384-ns10 | cpu | 19.6 | 0.258 | 9 | 1795 |
| n4096-d384-ns10 | metal | 19.9 | 1.301 | 9 | 1796 |
| n4096-d384-ns10 | auto | 19.8 | 0.266 | 9 | 1795 |
| n16384-d384-ns10 | cpu | 74.6 | 0.389 | 34 | 1825 |
| n16384-d384-ns10 | metal | 74.3 | 1.812 | 34 | 1825 |
| n16384-d384-ns10 | auto | 75.1 | 0.390 | 34 | 1825 |
| n65536-d384-ns10 | cpu | 348.3 | 0.575 | 137 | 1934 |
| n65536-d384-ns10 | metal | 345.4 | 2.964 | 137 | 1934 |
| n65536-d384-ns10 | auto | 342.4 | 0.556 | 137 | 1934 |
| n262144-d384-ns10 | cpu | 1487.8 | 1.258 | 549 | 636 |
| n262144-d384-ns10 | metal | 1500.1 | 6.761 | 549 | 637 |
| n262144-d384-ns10 | auto | 1480.1 | 6.930 | 549 | 637 |
| n1048576-d384-ns10 | cpu | 6296.6 | 3.720 | 2197 | 1787 |
| n1048576-d384-ns10 | metal | 6300.6 | 22.507 | 2197 | 1787 |
| n1048576-d384-ns10 | auto | 6142.6 | 22.704 | 2197 | 1787 |
| n4096-d768-ns1 | cpu | 34.3 | 0.658 | 17 | 1814 |
| n4096-d768-ns1 | metal | 34.8 | 1.923 | 17 | 1814 |
| n4096-d768-ns1 | auto | 34.7 | 0.660 | 17 | 1814 |
| n16384-d768-ns1 | cpu | 162.7 | 1.727 | 66 | 1874 |
| n16384-d768-ns1 | metal | 157.8 | 2.868 | 66 | 1875 |
| n16384-d768-ns1 | auto | 159.5 | 2.823 | 66 | 1875 |
| n65536-d768-ns1 | cpu | 641.4 | 5.803 | 265 | 282 |
| n65536-d768-ns1 | metal | 627.7 | 6.272 | 265 | 277 |
| n65536-d768-ns1 | auto | 630.0 | 6.160 | 265 | 276 |
| n262144-d768-ns1 | cpu | 2866.4 | 21.957 | 1062 | 1143 |
| n262144-d768-ns1 | metal | 2862.0 | 19.740 | 1062 | 1143 |
| n262144-d768-ns1 | auto | 2862.2 | 19.653 | 1062 | 1143 |
| n4096-d768-ns10 | cpu | 33.8 | 0.308 | 17 | 1167 |
| n4096-d768-ns10 | metal | 34.3 | 1.478 | 17 | 1167 |
| n4096-d768-ns10 | auto | 35.2 | 0.354 | 17 | 1167 |
| n16384-d768-ns10 | cpu | 160.2 | 0.471 | 66 | 1227 |
| n16384-d768-ns10 | metal | 158.8 | 2.230 | 66 | 1228 |
| n16384-d768-ns10 | auto | 158.7 | 0.456 | 66 | 1227 |
| n65536-d768-ns10 | cpu | 636.3 | 0.928 | 265 | 1238 |
| n65536-d768-ns10 | metal | 628.4 | 4.070 | 265 | 1238 |
| n65536-d768-ns10 | auto | 628.2 | 0.930 | 265 | 1238 |
| n262144-d768-ns10 | cpu | 2934.7 | 2.633 | 1062 | 1236 |
| n262144-d768-ns10 | metal | 3047.0 | 11.163 | 1062 | 1236 |
| n262144-d768-ns10 | auto | 2912.1 | 11.335 | 1062 | 1236 |

## Parity vs scalar reference (identical data, filters, k)

| dataset | pair | queries | identical top-k | tie-only reorders | mismatches | max abs score diff | cross-ns hits |
|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.09e-07 | 0 |
| n4096-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n16384-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n16384-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n65536-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n262144-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.09e-07 | 0 |
| n262144-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.53e-07 | 0 |
| n1048576-d384-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n4096-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.19e-07 | 0 |
| n4096-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n16384-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n16384-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n65536-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.94e-07 | 0 |
| n65536-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n1048576-d384-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n1048576-d384-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n4096-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.34e-07 | 0 |
| n4096-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.27e-07 | 0 |
| n16384-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n16384-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n65536-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n65536-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.94e-07 | 0 |
| n262144-d768-ns1 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 2.24e-07 | 0 |
| n262144-d768-ns1 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.79e-07 | 0 |
| n4096-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.04e-07 | 0 |
| n4096-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 9.69e-08 | 0 |
| n16384-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.49e-07 | 0 |
| n16384-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n65536-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d768-ns10 | cpu-ref vs cpu | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |
| n262144-d768-ns10 | cpu-ref vs metal | 20 | 20 | 0 | 0 | 1.64e-07 | 0 |

## Append to searchable

| dataset | backend | events/append | median append ms | median append-to-searchable ms | read-your-write ok |
|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | 1 | 0.3 | 5.7 | 3/3 |
| n65536-d768-ns1 | cpu | 100 | 2.0 | 7.5 | 3/3 |
| n65536-d768-ns1 | cpu | 1000 | 22.1 | 27.9 | 3/3 |
| n65536-d768-ns1 | metal | 1 | 0.2 | 2.8 | 3/3 |
| n65536-d768-ns1 | metal | 100 | 1.8 | 4.6 | 3/3 |
| n65536-d768-ns1 | metal | 1000 | 21.1 | 24.1 | 3/3 |
| n262144-d384-ns1 | cpu | 1 | 0.3 | 8.6 | 3/3 |
| n262144-d384-ns1 | cpu | 100 | 1.4 | 9.4 | 3/3 |
| n262144-d384-ns1 | cpu | 1000 | 10.1 | 18.4 | 3/3 |
| n262144-d384-ns1 | metal | 1 | 0.2 | 5.6 | 3/3 |
| n262144-d384-ns1 | metal | 100 | 1.2 | 6.4 | 3/3 |
| n262144-d384-ns1 | metal | 1000 | 9.8 | 15.2 | 3/3 |

V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size.

## Concurrent search (closed loop, one handle, median across runs)

| dataset | backend | batching | clients | QPS | vs 1 client | p50 ms | p95 ms | p99 ms | errors |
|---|---|---|---|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | on | 1 | 8488 | 1.00x | 0.114 | 0.131 | 0.144 | 0 |
| n4096-d384-ns1 | cpu | on | 2 | 16670 | 1.96x | 0.117 | 0.130 | 0.141 | 0 |
| n4096-d384-ns1 | cpu | on | 4 | 20782 | 2.45x | 0.223 | 0.250 | 0.268 | 0 |
| n4096-d384-ns1 | cpu | on | 8 | 26935 | 3.17x | 0.302 | 0.432 | 0.470 | 0 |
| n4096-d384-ns1 | cpu | off | 1 | 8477 | 1.00x | 0.114 | 0.132 | 0.144 | 0 |
| n4096-d384-ns1 | cpu | off | 2 | 16275 | 1.92x | 0.121 | 0.133 | 0.149 | 0 |
| n4096-d384-ns1 | cpu | off | 4 | 17946 | 2.12x | 0.221 | 0.254 | 0.315 | 0 |
| n4096-d384-ns1 | cpu | off | 8 | 17810 | 2.10x | 0.356 | 0.997 | 1.454 | 0 |
| n4096-d384-ns1 | metal | on | 1 | 3257 | 1.00x | 0.305 | 0.328 | 0.373 | 0 |
| n4096-d384-ns1 | metal | on | 2 | 3491 | 1.07x | 0.571 | 0.607 | 0.654 | 0 |
| n4096-d384-ns1 | metal | on | 4 | 6870 | 2.11x | 0.582 | 0.623 | 0.675 | 0 |
| n4096-d384-ns1 | metal | on | 8 | 9060 | 2.78x | 0.876 | 1.122 | 1.221 | 0 |
| n4096-d384-ns1 | metal | off | 1 | 3260 | 1.00x | 0.307 | 0.328 | 0.375 | 0 |
| n4096-d384-ns1 | metal | off | 2 | 3484 | 1.07x | 0.574 | 0.607 | 0.659 | 0 |
| n4096-d384-ns1 | metal | off | 4 | 3477 | 1.07x | 1.149 | 1.472 | 1.784 | 0 |
| n4096-d384-ns1 | metal | off | 8 | 3669 | 1.13x | 1.647 | 5.296 | 7.931 | 0 |
| n65536-d384-ns1 | cpu | on | 1 | 421 | 1.00x | 2.415 | 2.568 | 2.666 | 0 |
| n65536-d384-ns1 | cpu | on | 2 | 614 | 1.46x | 3.259 | 3.376 | 3.565 | 0 |
| n65536-d384-ns1 | cpu | on | 4 | 794 | 1.89x | 5.937 | 6.543 | 6.891 | 0 |
| n65536-d384-ns1 | cpu | on | 8 | 1033 | 2.46x | 8.693 | 10.881 | 11.125 | 0 |
| n65536-d384-ns1 | cpu | off | 1 | 495 | 1.00x | 2.000 | 2.196 | 2.353 | 0 |
| n65536-d384-ns1 | cpu | off | 2 | 790 | 1.60x | 2.506 | 2.991 | 3.171 | 0 |
| n65536-d384-ns1 | cpu | off | 4 | 674 | 1.36x | 5.921 | 6.755 | 9.386 | 0 |
| n65536-d384-ns1 | cpu | off | 8 | 638 | 1.29x | 12.127 | 21.856 | 28.267 | 0 |
| n65536-d384-ns1 | metal | on | 1 | 644 | 1.00x | 1.553 | 1.619 | 1.696 | 0 |
| n65536-d384-ns1 | metal | on | 2 | 688 | 1.07x | 2.908 | 3.003 | 3.385 | 0 |
| n65536-d384-ns1 | metal | on | 4 | 1001 | 1.56x | 3.751 | 5.666 | 5.841 | 0 |
| n65536-d384-ns1 | metal | on | 8 | 1468 | 2.28x | 5.624 | 7.087 | 8.026 | 0 |
| n65536-d384-ns1 | metal | off | 1 | 633 | 1.00x | 1.582 | 1.637 | 1.692 | 0 |
| n65536-d384-ns1 | metal | off | 2 | 681 | 1.08x | 2.932 | 3.027 | 3.328 | 0 |
| n65536-d384-ns1 | metal | off | 4 | 678 | 1.07x | 5.853 | 6.355 | 7.330 | 0 |
| n65536-d384-ns1 | metal | off | 8 | 661 | 1.04x | 11.807 | 19.191 | 25.612 | 0 |
| n262144-d384-ns1 | cpu | on | 1 | 109 | 1.00x | 9.151 | 9.755 | 9.952 | 0 |
| n262144-d384-ns1 | cpu | on | 2 | 160 | 1.47x | 12.555 | 12.986 | 13.269 | 0 |
| n262144-d384-ns1 | cpu | on | 4 | 196 | 1.81x | 24.553 | 25.947 | 26.309 | 0 |
| n262144-d384-ns1 | cpu | on | 8 | 261 | 2.40x | 34.115 | 42.751 | 43.248 | 0 |
| n262144-d384-ns1 | cpu | off | 1 | 119 | 1.00x | 8.367 | 8.776 | 9.223 | 0 |
| n262144-d384-ns1 | cpu | off | 2 | 165 | 1.39x | 12.245 | 12.726 | 13.171 | 0 |
| n262144-d384-ns1 | cpu | off | 4 | 165 | 1.38x | 24.280 | 25.232 | 25.732 | 0 |
| n262144-d384-ns1 | cpu | off | 8 | 163 | 1.37x | 47.831 | 86.771 | 121.909 | 0 |
| n262144-d384-ns1 | metal | on | 1 | 192 | 1.00x | 5.190 | 5.307 | 5.689 | 0 |
| n262144-d384-ns1 | metal | on | 2 | 201 | 1.05x | 9.876 | 10.539 | 11.069 | 0 |
| n262144-d384-ns1 | metal | on | 4 | 293 | 1.52x | 14.485 | 16.125 | 16.943 | 0 |
| n262144-d384-ns1 | metal | on | 8 | 350 | 1.82x | 22.566 | 27.174 | 31.071 | 0 |
| n262144-d384-ns1 | metal | off | 1 | 192 | 1.00x | 5.182 | 5.308 | 5.809 | 0 |
| n262144-d384-ns1 | metal | off | 2 | 202 | 1.05x | 9.772 | 10.515 | 10.946 | 0 |
| n262144-d384-ns1 | metal | off | 4 | 199 | 1.04x | 19.988 | 21.441 | 25.523 | 0 |
| n262144-d384-ns1 | metal | off | 8 | 198 | 1.03x | 39.813 | 55.609 | 71.527 | 0 |

## Service level (loopback TCP, sequential client, median across runs)

| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |
|---|---|---|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | http | cached_vector | 5.920 | 6.147 | 6.341 | 0 |  |
| n65536-d768-ns1 | cpu | grpc | cached_vector | 5.710 | 5.917 | 6.103 | 0 |  |
| n65536-d768-ns1 | cpu | http | text | 14.521 | 17.124 | 17.444 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n65536-d768-ns1 | metal | http | cached_vector | 2.909 | 3.017 | 3.411 | 0 |  |
| n65536-d768-ns1 | metal | grpc | cached_vector | 2.746 | 2.873 | 2.938 | 0 |  |
| n65536-d768-ns1 | metal | http | text | 12.637 | 16.240 | 16.956 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n262144-d384-ns1 | cpu | http | cached_vector | 8.760 | 9.339 | 9.670 | 0 |  |
| n262144-d384-ns1 | cpu | grpc | cached_vector | 8.517 | 9.131 | 9.262 | 0 |  |
| n262144-d384-ns1 | metal | http | cached_vector | 5.353 | 5.589 | 6.073 | 0 |  |
| n262144-d384-ns1 | metal | grpc | cached_vector | 5.230 | 5.479 | 6.383 | 0 |  |

## Sustained closed loop

| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |
|---|---|---|---|---|---|---|---|---|---|---|
| n262144-d384-ns1 | cpu | 4 | 10m0s | 197 | 22.166 | 26.056 | 26.615 | 0 | 550–579 | 0 |
| n262144-d384-ns1 | metal | 4 | 10m0s | 313 | 12.681 | 13.825 | 14.732 | 0 | 559–575 | 0 |

cpu per interval: 202 qps/p95 25.56ms; 196 qps/p95 26.13ms; 193 qps/p95 26.64ms; 198 qps/p95 26.02ms; 196 qps/p95 26.17ms; 199 qps/p95 25.98ms; 196 qps/p95 26.08ms; 196 qps/p95 26.00ms; 196 qps/p95 26.00ms; 200 qps/p95 25.88ms; 0 qps/p95 150.14ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

metal per interval: 307 qps/p95 14.56ms; 315 qps/p95 13.72ms; 314 qps/p95 13.65ms; 314 qps/p95 13.60ms; 314 qps/p95 13.70ms; 314 qps/p95 13.76ms; 315 qps/p95 13.51ms; 316 qps/p95 13.46ms; 313 qps/p95 13.77ms; 313 qps/p95 13.82ms; 0 qps/p95 138.07ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
