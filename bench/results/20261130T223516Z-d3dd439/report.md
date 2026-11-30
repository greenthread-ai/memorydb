# MemoryDB benchmark — 20261130T223516Z-d3dd439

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
| available_mem_bytes | 3928850432 |
| swap_used_bytes | 4389926338 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | d3dd439 |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | com.apple.Virtualization.VirtualMachine 1788MB; Google Chrome 454MB; Google Chrome Helper (Aperitif Renderer) 365MB; Google Chrome Helper (Aperitif Renderer) 278MB; Google Chrome Helper (Aperitif Renderer) 243MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | Final Verify at HEAD. AC power. Chrome/Slack/VM closed; Docker Desktop and editor running. |

Started 2026-11-30T22:35:16Z, finished 2026-11-30T23:14:15Z. Process peak RSS 2179 MiB. Swap used before/after: 4187 / 5045 MiB. Errors: 0.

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
| n4096-d384-ns1 | 4096 | cpu | 1 | 0.166 | 0.200 | 0.238 | 0.197 | 5856 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | cpu | 16 | 2.693 | 2.915 | 2.915 | 0.183 | 5934 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | metal | 1 | 0.309 | 0.401 | 0.614 | 0.393 | 3022 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | metal | 16 | 5.084 | 5.807 | 5.807 | 0.394 | 3146 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | auto | 1 | 0.168 | 0.201 | 0.244 | 0.185 | 5792 | 41 | 6 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 1 | 0.584 | 0.788 | 0.986 | 0.781 | 1626 | 65 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 16 | 9.599 | 11.748 | 11.748 | 0.781 | 1619 | 65 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | metal | 1 | 0.575 | 0.658 | 0.837 | 0.654 | 1704 | 66 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | metal | 16 | 9.135 | 9.917 | 9.917 | 0.635 | 1737 | 66 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | auto | 1 | 0.601 | 1.401 | 1.748 | 1.340 | 1355 | 71 | 24 | metal | 0 |
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.263 | 2.633 | 2.874 | 2.623 | 434 | 138 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | cpu | 16 | 36.484 | 41.530 | 41.530 | 2.810 | 428 | 138 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.564 | 2.135 | 2.243 | 2.115 | 606 | 138 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | metal | 16 | 25.218 | 26.895 | 26.895 | 1.802 | 633 | 138 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | auto | 1 | 1.562 | 2.018 | 2.200 | 2.010 | 616 | 138 | 97 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 8.855 | 10.495 | 11.927 | 10.480 | 110 | 429 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | cpu | 16 | 140.367 | 160.066 | 160.066 | 10.513 | 111 | 429 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.211 | 5.789 | 6.202 | 5.785 | 190 | 429 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | metal | 16 | 84.577 | 89.731 | 89.731 | 5.861 | 188 | 431 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | auto | 1 | 5.157 | 5.822 | 5.986 | 5.816 | 190 | 429 | 387 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 33.700 | 37.001 | 56.108 | 36.981 | 29 | 1594 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 16 | 568.356 | 673.616 | 673.616 | 42.090 | 28 | 1594 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 20.002 | 22.050 | 24.178 | 22.032 | 45 | 1594 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 16 | 328.212 | 644.165 | 644.165 | 22.910 | 47 | 1594 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 20.518 | 25.624 | 29.269 | 25.571 | 44 | 1594 | 1548 | metal | 0 |
| n4096-d384-ns10 | 410 | cpu | 1 | 0.055 | 0.061 | 0.070 | 0.058 | 17708 | 1594 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | cpu | 16 | 0.880 | 0.954 | 0.954 | 0.065 | 18119 | 1594 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | metal | 1 | 0.238 | 0.267 | 0.334 | 0.263 | 4182 | 1595 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | metal | 16 | 3.697 | 4.050 | 4.050 | 0.257 | 4300 | 1595 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | auto | 1 | 0.052 | 0.063 | 0.072 | 0.060 | 18399 | 1594 | 6 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 1 | 0.095 | 0.125 | 0.140 | 0.121 | 10056 | 1621 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 16 | 1.512 | 1.749 | 1.749 | 0.114 | 10252 | 1621 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | metal | 1 | 0.276 | 0.302 | 0.328 | 0.298 | 3606 | 1621 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | metal | 16 | 4.389 | 5.010 | 5.010 | 0.291 | 3657 | 1621 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | auto | 1 | 0.097 | 0.112 | 0.120 | 0.109 | 10121 | 1621 | 24 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 1 | 0.278 | 0.303 | 0.334 | 0.297 | 3574 | 176 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 16 | 4.483 | 4.689 | 4.689 | 0.299 | 3552 | 176 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | metal | 1 | 0.401 | 0.430 | 0.480 | 0.427 | 2469 | 177 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | metal | 16 | 6.461 | 6.779 | 6.779 | 0.429 | 2481 | 177 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | auto | 1 | 0.276 | 0.306 | 0.339 | 0.302 | 3565 | 176 | 97 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 1 | 0.897 | 1.000 | 1.039 | 0.993 | 1096 | 564 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 16 | 14.289 | 15.214 | 15.214 | 0.947 | 1118 | 564 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | metal | 1 | 0.819 | 0.891 | 0.926 | 0.888 | 1214 | 565 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | metal | 16 | 13.302 | 13.716 | 13.716 | 0.895 | 1193 | 565 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | auto | 1 | 0.782 | 0.846 | 0.902 | 0.840 | 1265 | 565 | 387 | metal | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 1 | 3.499 | 7.088 | 14.997 | 7.073 | 246 | 1598 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 16 | 55.105 | 202.813 | 202.813 | 7.268 | 245 | 1598 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | metal | 1 | 2.308 | 2.801 | 3.114 | 2.769 | 255 | 1598 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | metal | 16 | 52.029 | 82.588 | 82.588 | 4.737 | 304 | 1598 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | auto | 1 | 2.525 | 3.034 | 3.653 | 3.028 | 220 | 1598 | 1548 | metal | 0 |
| n4096-d768-ns1 | 4096 | cpu | 1 | 0.338 | 0.529 | 0.749 | 0.513 | 2698 | 1615 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | cpu | 16 | 5.385 | 6.907 | 6.907 | 0.475 | 2840 | 1615 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | metal | 1 | 0.397 | 0.446 | 0.734 | 0.441 | 2409 | 1616 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | metal | 16 | 6.813 | 8.135 | 8.135 | 0.505 | 2333 | 1616 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | auto | 1 | 0.295 | 0.362 | 0.438 | 0.358 | 3310 | 1615 | 12 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 1 | 1.039 | 1.156 | 1.218 | 1.147 | 945 | 1664 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 16 | 16.650 | 17.292 | 17.292 | 1.101 | 961 | 1664 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | metal | 1 | 0.852 | 0.929 | 1.041 | 0.925 | 1152 | 1664 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | metal | 16 | 14.436 | 14.833 | 14.833 | 0.962 | 1106 | 1664 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | auto | 1 | 0.899 | 0.968 | 1.013 | 0.962 | 1112 | 1664 | 48 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 4.304 | 4.988 | 5.521 | 4.968 | 224 | 1865 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | cpu | 16 | 69.594 | 77.538 | 77.538 | 5.068 | 225 | 1865 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.624 | 2.984 | 3.322 | 2.979 | 369 | 1859 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | metal | 16 | 42.040 | 45.154 | 45.154 | 2.974 | 374 | 1859 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | auto | 1 | 2.635 | 3.069 | 3.461 | 3.061 | 370 | 1864 | 193 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 16.481 | 18.126 | 23.100 | 18.107 | 59 | 900 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | cpu | 16 | 259.682 | 274.855 | 274.855 | 17.462 | 61 | 900 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 10.023 | 11.905 | 13.212 | 11.890 | 96 | 900 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | metal | 16 | 176.691 | 189.988 | 189.988 | 12.781 | 91 | 900 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | auto | 1 | 10.266 | 11.105 | 11.719 | 11.045 | 96 | 900 | 771 | metal | 0 |
| n4096-d768-ns10 | 410 | cpu | 1 | 0.067 | 0.083 | 0.093 | 0.080 | 14270 | 900 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | cpu | 16 | 1.097 | 1.293 | 1.293 | 0.079 | 14353 | 900 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | metal | 1 | 0.244 | 0.273 | 0.328 | 0.268 | 4061 | 900 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | metal | 16 | 3.903 | 4.361 | 4.361 | 0.270 | 4014 | 900 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | auto | 1 | 0.070 | 0.080 | 0.100 | 0.077 | 13845 | 900 | 12 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 1 | 0.153 | 0.176 | 0.196 | 0.172 | 6389 | 900 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 16 | 2.532 | 2.884 | 2.884 | 0.174 | 6249 | 900 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | metal | 1 | 0.295 | 0.350 | 0.392 | 0.346 | 3302 | 901 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | metal | 16 | 4.703 | 5.478 | 5.478 | 0.314 | 3304 | 907 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | auto | 1 | 0.154 | 0.175 | 0.184 | 0.172 | 6384 | 900 | 48 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 1 | 0.482 | 0.524 | 0.543 | 0.517 | 2049 | 1098 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 16 | 7.888 | 8.670 | 8.670 | 0.530 | 2021 | 1098 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | metal | 1 | 0.519 | 0.562 | 0.639 | 0.558 | 1899 | 1098 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | metal | 16 | 8.320 | 9.118 | 9.118 | 0.592 | 1917 | 1098 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | auto | 1 | 0.484 | 0.511 | 0.547 | 0.506 | 2054 | 1098 | 193 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 1 | 1.677 | 1.918 | 2.008 | 1.898 | 568 | 1099 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 16 | 27.935 | 28.768 | 28.768 | 1.839 | 571 | 1099 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | metal | 1 | 1.284 | 1.344 | 1.532 | 1.341 | 778 | 1099 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | metal | 16 | 20.436 | 20.963 | 20.963 | 1.334 | 784 | 1099 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | auto | 1 | 1.241 | 1.322 | 1.455 | 1.315 | 798 | 1099 | 771 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.200 | 0.401 | 0.50x | 0.201 | +0% |
| n4096-d384-ns1 | 16 | 2.915 | 5.807 | 0.50x | – | – |
| n16384-d384-ns1 | 1 | 0.788 | 0.658 | 1.20x | 1.401 | +78% |
| n16384-d384-ns1 | 16 | 11.748 | 9.917 | 1.18x | – | – |
| n65536-d384-ns1 | 1 | 2.633 | 2.135 | 1.23x | 2.018 | -23% |
| n65536-d384-ns1 | 16 | 41.530 | 26.895 | 1.54x | – | – |
| n262144-d384-ns1 | 1 | 10.495 | 5.789 | 1.81x | 5.822 | -45% |
| n262144-d384-ns1 | 16 | 160.066 | 89.731 | 1.78x | – | – |
| n1048576-d384-ns1 | 1 | 37.001 | 22.050 | 1.68x | 25.624 | -31% |
| n1048576-d384-ns1 | 16 | 673.616 | 644.165 | 1.05x | – | – |
| n4096-d384-ns10 | 1 | 0.061 | 0.267 | 0.23x | 0.063 | +4% |
| n4096-d384-ns10 | 16 | 0.954 | 4.050 | 0.24x | – | – |
| n16384-d384-ns10 | 1 | 0.125 | 0.302 | 0.41x | 0.112 | -10% |
| n16384-d384-ns10 | 16 | 1.749 | 5.010 | 0.35x | – | – |
| n65536-d384-ns10 | 1 | 0.303 | 0.430 | 0.70x | 0.306 | +1% |
| n65536-d384-ns10 | 16 | 4.689 | 6.779 | 0.69x | – | – |
| n262144-d384-ns10 | 1 | 1.000 | 0.891 | 1.12x | 0.846 | -15% |
| n262144-d384-ns10 | 16 | 15.214 | 13.716 | 1.11x | – | – |
| n1048576-d384-ns10 | 1 | 7.088 | 2.801 | 2.53x | 3.034 | -57% |
| n1048576-d384-ns10 | 16 | 202.813 | 82.588 | 2.46x | – | – |
| n4096-d768-ns1 | 1 | 0.529 | 0.446 | 1.18x | 0.362 | -31% |
| n4096-d768-ns1 | 16 | 6.907 | 8.135 | 0.85x | – | – |
| n16384-d768-ns1 | 1 | 1.156 | 0.929 | 1.24x | 0.968 | -16% |
| n16384-d768-ns1 | 16 | 17.292 | 14.833 | 1.17x | – | – |
| n65536-d768-ns1 | 1 | 4.988 | 2.984 | 1.67x | 3.069 | -38% |
| n65536-d768-ns1 | 16 | 77.538 | 45.154 | 1.72x | – | – |
| n262144-d768-ns1 | 1 | 18.126 | 11.905 | 1.52x | 11.105 | -39% |
| n262144-d768-ns1 | 16 | 274.855 | 189.988 | 1.45x | – | – |
| n4096-d768-ns10 | 1 | 0.083 | 0.273 | 0.30x | 0.080 | -3% |
| n4096-d768-ns10 | 16 | 1.293 | 4.361 | 0.30x | – | – |
| n16384-d768-ns10 | 1 | 0.176 | 0.350 | 0.50x | 0.175 | -1% |
| n16384-d768-ns10 | 16 | 2.884 | 5.478 | 0.53x | – | – |
| n65536-d768-ns10 | 1 | 0.524 | 0.562 | 0.93x | 0.511 | -3% |
| n65536-d768-ns10 | 16 | 8.670 | 9.118 | 0.95x | – | – |
| n262144-d768-ns10 | 1 | 1.918 | 1.344 | 1.43x | 1.322 | -31% |
| n262144-d768-ns10 | 16 | 28.768 | 20.963 | 1.37x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.254 | 0.005 | 0.248 | 0.007 | 0.066 |
| n16384-d384-ns1 | 1 | 0.507 | 0.006 | 0.500 | 0.017 | 0.298 |
| n65536-d384-ns1 | 1 | 1.416 | 0.008 | 1.408 | 0.063 | 1.212 |
| n262144-d384-ns1 | 1 | 4.902 | 0.010 | 4.886 | 0.217 | 4.673 |
| n1048576-d384-ns1 | 1 | 18.749 | 0.018 | 18.731 | 0.830 | 18.429 |
| n4096-d384-ns10 | 1 | 0.185 | 0.004 | 0.180 | 0.003 | 0.009 |
| n16384-d384-ns10 | 1 | 0.219 | 0.005 | 0.213 | 0.004 | 0.037 |
| n65536-d384-ns10 | 1 | 0.325 | 0.005 | 0.319 | 0.009 | 0.126 |
| n262144-d384-ns10 | 1 | 0.690 | 0.006 | 0.683 | 0.037 | 0.466 |
| n1048576-d384-ns10 | 1 | 2.066 | 0.006 | 2.058 | 0.112 | 1.836 |
| n4096-d768-ns1 | 1 | 0.343 | 0.005 | 0.337 | 0.006 | 0.154 |
| n16384-d768-ns1 | 1 | 0.777 | 0.006 | 0.771 | 0.017 | 0.574 |
| n65536-d768-ns1 | 1 | 2.464 | 0.006 | 2.456 | 0.086 | 2.218 |
| n262144-d768-ns1 | 1 | 9.596 | 0.016 | 9.571 | 0.224 | 9.279 |
| n4096-d768-ns10 | 1 | 0.192 | 0.005 | 0.186 | 0.002 | 0.024 |
| n16384-d768-ns10 | 1 | 0.241 | 0.006 | 0.234 | 0.004 | 0.070 |
| n65536-d768-ns10 | 1 | 0.447 | 0.005 | 0.442 | 0.010 | 0.228 |
| n262144-d768-ns10 | 1 | 1.149 | 0.006 | 1.140 | 0.054 | 0.888 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 21.0 | 0.253 | 9 | 41 |
| n4096-d384-ns1 | metal | 22.2 | 1.907 | 9 | 42 |
| n4096-d384-ns1 | auto | 21.9 | 0.374 | 9 | 41 |
| n16384-d384-ns1 | cpu | 107.9 | 0.711 | 34 | 71 |
| n16384-d384-ns1 | metal | 86.3 | 2.499 | 34 | 65 |
| n16384-d384-ns1 | auto | 93.2 | 2.732 | 34 | 71 |
| n65536-d384-ns1 | cpu | 411.6 | 2.769 | 137 | 138 |
| n65536-d384-ns1 | metal | 372.5 | 4.958 | 137 | 138 |
| n65536-d384-ns1 | auto | 389.9 | 5.671 | 137 | 138 |
| n262144-d384-ns1 | cpu | 1408.8 | 22.340 | 549 | 429 |
| n262144-d384-ns1 | metal | 1811.6 | 18.250 | 549 | 429 |
| n262144-d384-ns1 | auto | 1474.9 | 14.354 | 549 | 429 |
| n1048576-d384-ns1 | cpu | 11829.1 | 293.582 | 2198 | 1594 |
| n1048576-d384-ns1 | metal | 10931.8 | 209.143 | 2198 | 1594 |
| n1048576-d384-ns1 | auto | 10340.5 | 161.724 | 2198 | 1594 |
| n4096-d384-ns10 | cpu | 19.3 | 0.097 | 9 | 1594 |
| n4096-d384-ns10 | metal | 18.8 | 1.392 | 9 | 1595 |
| n4096-d384-ns10 | auto | 19.9 | 0.116 | 9 | 1594 |
| n16384-d384-ns10 | cpu | 72.7 | 0.183 | 34 | 1621 |
| n16384-d384-ns10 | metal | 72.2 | 1.700 | 34 | 1621 |
| n16384-d384-ns10 | auto | 69.3 | 0.161 | 34 | 1621 |
| n65536-d384-ns10 | cpu | 389.4 | 0.361 | 137 | 176 |
| n65536-d384-ns10 | metal | 352.4 | 2.811 | 137 | 177 |
| n65536-d384-ns10 | auto | 356.7 | 0.344 | 137 | 176 |
| n262144-d384-ns10 | cpu | 1530.1 | 1.042 | 549 | 564 |
| n262144-d384-ns10 | metal | 1504.3 | 6.669 | 549 | 565 |
| n262144-d384-ns10 | auto | 1495.7 | 6.580 | 549 | 565 |
| n1048576-d384-ns10 | cpu | 14016.6 | 32.003 | 2197 | 1598 |
| n1048576-d384-ns10 | metal | 14588.0 | 172.930 | 2197 | 1598 |
| n1048576-d384-ns10 | auto | 14210.0 | 150.548 | 2197 | 1598 |
| n4096-d768-ns1 | cpu | 57.7 | 0.427 | 17 | 1615 |
| n4096-d768-ns1 | metal | 38.1 | 2.536 | 17 | 1616 |
| n4096-d768-ns1 | auto | 36.5 | 1.214 | 17 | 1615 |
| n16384-d768-ns1 | cpu | 150.7 | 2.080 | 66 | 1664 |
| n16384-d768-ns1 | metal | 162.1 | 2.964 | 66 | 1664 |
| n16384-d768-ns1 | auto | 157.7 | 2.755 | 66 | 1664 |
| n65536-d768-ns1 | cpu | 679.3 | 8.209 | 265 | 1865 |
| n65536-d768-ns1 | metal | 643.2 | 7.369 | 265 | 1859 |
| n65536-d768-ns1 | auto | 667.1 | 7.237 | 265 | 1857 |
| n262144-d768-ns1 | cpu | 3094.5 | 42.426 | 1062 | 900 |
| n262144-d768-ns1 | metal | 3220.6 | 27.178 | 1062 | 900 |
| n262144-d768-ns1 | auto | 3414.2 | 30.149 | 1062 | 900 |
| n4096-d768-ns10 | cpu | 34.4 | 0.140 | 17 | 900 |
| n4096-d768-ns10 | metal | 35.7 | 1.317 | 17 | 900 |
| n4096-d768-ns10 | auto | 35.1 | 0.136 | 17 | 900 |
| n16384-d768-ns10 | cpu | 161.8 | 0.236 | 66 | 900 |
| n16384-d768-ns10 | metal | 164.3 | 2.458 | 66 | 901 |
| n16384-d768-ns10 | auto | 165.1 | 0.244 | 66 | 900 |
| n65536-d768-ns10 | cpu | 656.8 | 0.576 | 265 | 1098 |
| n65536-d768-ns10 | metal | 608.3 | 4.989 | 265 | 1098 |
| n65536-d768-ns10 | auto | 654.2 | 0.558 | 265 | 1098 |
| n262144-d768-ns10 | cpu | 4941.2 | 1.938 | 1062 | 1099 |
| n262144-d768-ns10 | metal | 3190.5 | 26.440 | 1062 | 1099 |
| n262144-d768-ns10 | auto | 3062.2 | 23.931 | 1062 | 1099 |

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
| n65536-d768-ns1 | cpu | 1 | 794.6 | 799.3 | 3/3 |
| n65536-d768-ns1 | cpu | 100 | 710.7 | 716.2 | 3/3 |
| n65536-d768-ns1 | cpu | 1000 | 839.9 | 845.1 | 3/3 |
| n65536-d768-ns1 | metal | 1 | 749.5 | 755.3 | 3/3 |
| n65536-d768-ns1 | metal | 100 | 748.9 | 755.0 | 3/3 |
| n65536-d768-ns1 | metal | 1000 | 711.6 | 719.4 | 3/3 |
| n262144-d384-ns1 | cpu | 1 | 1942.8 | 1952.1 | 3/3 |
| n262144-d384-ns1 | cpu | 100 | 1821.4 | 1831.5 | 3/3 |
| n262144-d384-ns1 | cpu | 1000 | 2019.4 | 2032.5 | 3/3 |
| n262144-d384-ns1 | metal | 1 | 1742.5 | 1755.3 | 3/3 |
| n262144-d384-ns1 | metal | 100 | 1575.9 | 1588.0 | 3/3 |
| n262144-d384-ns1 | metal | 1000 | 1659.1 | 1672.3 | 3/3 |

V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size.

## Service level (loopback TCP, sequential client, median across runs)

| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |
|---|---|---|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | http | cached_vector | 4.383 | 4.950 | 6.160 | 0 |  |
| n65536-d768-ns1 | cpu | grpc | cached_vector | 4.459 | 4.718 | 4.882 | 0 |  |
| n65536-d768-ns1 | cpu | http | text | 13.176 | 15.687 | 16.385 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n65536-d768-ns1 | metal | http | cached_vector | 3.012 | 3.485 | 3.671 | 0 |  |
| n65536-d768-ns1 | metal | grpc | cached_vector | 2.802 | 3.268 | 3.439 | 0 |  |
| n65536-d768-ns1 | metal | http | text | 11.260 | 13.847 | 15.577 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n262144-d384-ns1 | cpu | http | cached_vector | 8.368 | 9.124 | 10.225 | 0 |  |
| n262144-d384-ns1 | cpu | grpc | cached_vector | 8.666 | 9.122 | 9.372 | 0 |  |
| n262144-d384-ns1 | metal | http | cached_vector | 5.449 | 6.830 | 8.032 | 0 |  |
| n262144-d384-ns1 | metal | grpc | cached_vector | 5.305 | 5.707 | 6.213 | 0 |  |

## Sustained closed loop

| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |
|---|---|---|---|---|---|---|---|---|---|---|
| n262144-d384-ns1 | cpu | 4 | 10m0s | 105 | 36.434 | 47.859 | 68.689 | 0 | 495–512 | -112 |
| n262144-d384-ns1 | metal | 4 | 10m0s | 178 | 21.581 | 56.610 | 129.884 | 0 | 498–508 | -16 |

cpu per interval: 115 qps/p95 38.43ms; 115 qps/p95 39.92ms; 113 qps/p95 39.41ms; 112 qps/p95 42.67ms; 98 qps/p95 63.19ms; 95 qps/p95 51.38ms; 99 qps/p95 44.73ms; 101 qps/p95 43.71ms; 106 qps/p95 43.43ms; 100 qps/p95 50.00ms; 0 qps/p95 45.69ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

metal per interval: 181 qps/p95 56.77ms; 183 qps/p95 65.18ms; 180 qps/p95 66.03ms; 178 qps/p95 54.30ms; 176 qps/p95 55.94ms; 176 qps/p95 55.13ms; 177 qps/p95 62.35ms; 174 qps/p95 54.70ms; 179 qps/p95 65.56ms; 175 qps/p95 54.70ms; 0 qps/p95 38.00ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
