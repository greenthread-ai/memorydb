# MemoryDB benchmark — 20261130T111610Z-0e663e0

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
| available_mem_bytes | 6560792576 |
| swap_used_bytes | 4912903618 |
| macos | 27.2.1 (26B131) |
| compiler | Apple clang version 21.0.0 (clang-2100.4.1.1) |
| native_build_flags | cc -std=c17 -O2 -g -DNDEBUG |
| go | go1.27.1 |
| git_sha | 0e663e0 |
| power | Now drawing from 'AC Power' |
| low_power_mode | lowpowermode         0 |
| thermal | Note: No thermal warning level has been recorded / Note: No performance warning level has been recorded / Note: No CPU power status has been recorded |
| competing_processes | llama-server 364MB; gopls 332MB; claude 204MB; claude 181MB; claude 134MB |
| embedding_profile | synthetic (seeded splitmix64 uniform, generator splitmix64-uniform-v1); not evidence of semantic quality |
| notes | AC power. User closed Chrome and Slack and the VM is no longer running (cleaner than run f32a1bb). Still running: Docker Desktop backend, editor/gopls, idle embedding servers (llama-server :8092, ollama :11434). Ambient temperature not measured. |

Started 2026-11-30T11:16:10Z, finished 2026-11-30T11:47:28Z. Process peak RSS 2859 MiB. Swap used before/after: 4685 / 4645 MiB. Errors: 0.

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
| n4096-d384-ns1 | 4096 | cpu | 1 | 0.156 | 0.174 | 0.194 | 0.172 | 6245 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | cpu | 16 | 2.535 | 2.663 | 2.663 | 0.172 | 6266 | 41 | 6 | cpu-neon | 0 |
| n4096-d384-ns1 | 4096 | metal | 1 | 0.314 | 0.336 | 0.394 | 0.333 | 3175 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | metal | 16 | 5.003 | 5.454 | 5.454 | 0.331 | 3195 | 42 | 6 | metal | 0 |
| n4096-d384-ns1 | 4096 | auto | 1 | 0.156 | 0.178 | 0.194 | 0.175 | 6208 | 41 | 6 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 1 | 0.533 | 0.584 | 0.636 | 0.568 | 1850 | 67 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | cpu | 16 | 8.625 | 8.965 | 8.965 | 0.580 | 1846 | 67 | 24 | cpu-neon | 0 |
| n16384-d384-ns1 | 16384 | metal | 1 | 0.574 | 0.643 | 0.674 | 0.639 | 1719 | 68 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | metal | 16 | 9.305 | 10.012 | 10.012 | 0.658 | 1720 | 68 | 24 | metal | 0 |
| n16384-d384-ns1 | 16384 | auto | 1 | 0.570 | 0.630 | 0.742 | 0.628 | 1728 | 68 | 24 | metal | 0 |
| n65536-d384-ns1 | 65536 | cpu | 1 | 2.067 | 2.247 | 2.386 | 2.239 | 479 | 165 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | cpu | 16 | 33.156 | 33.688 | 33.688 | 2.189 | 484 | 165 | 97 | cpu-neon | 0 |
| n65536-d384-ns1 | 65536 | metal | 1 | 1.528 | 1.598 | 1.688 | 1.591 | 654 | 165 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | metal | 16 | 24.524 | 24.929 | 24.929 | 1.616 | 652 | 165 | 97 | metal | 0 |
| n65536-d384-ns1 | 65536 | auto | 1 | 1.532 | 1.595 | 1.632 | 1.588 | 652 | 165 | 97 | metal | 0 |
| n262144-d384-ns1 | 262144 | cpu | 1 | 8.456 | 8.937 | 9.175 | 8.924 | 118 | 427 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | cpu | 16 | 130.833 | 136.535 | 136.535 | 8.792 | 122 | 427 | 387 | cpu-neon | 0 |
| n262144-d384-ns1 | 262144 | metal | 1 | 5.057 | 5.318 | 5.517 | 5.314 | 196 | 427 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | metal | 16 | 80.781 | 82.333 | 82.333 | 5.282 | 198 | 430 | 387 | metal | 0 |
| n262144-d384-ns1 | 262144 | auto | 1 | 5.153 | 5.426 | 5.627 | 5.420 | 193 | 427 | 387 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 1 | 32.925 | 34.837 | 35.638 | 34.824 | 31 | 1981 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | cpu | 16 | 537.209 | 541.394 | 541.394 | 34.551 | 30 | 1981 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 1 | 19.149 | 20.023 | 20.742 | 20.007 | 52 | 1981 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | metal | 16 | 315.809 | 321.016 | 321.016 | 20.633 | 51 | 1981 | 1548 | metal | 0 |
| n1048576-d384-ns1 | 1048576 | auto | 1 | 19.645 | 20.632 | 21.259 | 20.614 | 50 | 1981 | 1548 | metal | 0 |
| n4096-d384-ns10 | 410 | cpu | 1 | 0.053 | 0.061 | 0.072 | 0.058 | 18058 | 1982 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | cpu | 16 | 0.886 | 1.000 | 1.000 | 0.059 | 17803 | 1982 | 6 | cpu-neon | 0 |
| n4096-d384-ns10 | 410 | metal | 1 | 0.229 | 0.248 | 0.307 | 0.244 | 4359 | 1982 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | metal | 16 | 3.661 | 4.098 | 4.098 | 0.247 | 4339 | 1982 | 6 | metal | 0 |
| n4096-d384-ns10 | 410 | auto | 1 | 0.054 | 0.063 | 0.073 | 0.059 | 17873 | 1982 | 6 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 1 | 0.099 | 0.112 | 0.121 | 0.109 | 9939 | 2008 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | cpu | 16 | 1.599 | 1.933 | 1.933 | 0.115 | 9882 | 2008 | 24 | cpu-neon | 0 |
| n16384-d384-ns10 | 1638 | metal | 1 | 0.263 | 0.295 | 0.360 | 0.292 | 3718 | 2008 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | metal | 16 | 4.291 | 4.886 | 4.886 | 0.289 | 3695 | 2008 | 24 | metal | 0 |
| n16384-d384-ns10 | 1638 | auto | 1 | 0.100 | 0.115 | 0.127 | 0.112 | 9743 | 2008 | 24 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 1 | 0.262 | 0.292 | 0.326 | 0.289 | 3728 | 2103 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | cpu | 16 | 4.216 | 4.541 | 4.541 | 0.285 | 3729 | 2103 | 97 | cpu-neon | 0 |
| n65536-d384-ns10 | 6554 | metal | 1 | 0.397 | 0.432 | 0.469 | 0.430 | 2466 | 2103 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | metal | 16 | 6.556 | 7.046 | 7.046 | 0.432 | 2434 | 2103 | 97 | metal | 0 |
| n65536-d384-ns10 | 6554 | auto | 1 | 0.258 | 0.289 | 0.317 | 0.284 | 3804 | 2103 | 97 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 1 | 0.896 | 0.973 | 1.230 | 0.965 | 1107 | 457 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | cpu | 16 | 14.444 | 15.137 | 15.137 | 0.954 | 1106 | 457 | 387 | cpu-neon | 0 |
| n262144-d384-ns10 | 26214 | metal | 1 | 0.781 | 0.835 | 0.887 | 0.830 | 1268 | 457 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | metal | 16 | 12.738 | 13.700 | 13.700 | 0.887 | 1235 | 457 | 387 | metal | 0 |
| n262144-d384-ns10 | 26214 | auto | 1 | 0.846 | 0.899 | 0.995 | 0.894 | 1192 | 457 | 387 | metal | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 1 | 3.448 | 3.675 | 3.832 | 3.668 | 289 | 2009 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | cpu | 16 | 55.172 | 56.849 | 56.849 | 3.661 | 289 | 2009 | 1548 | cpu-neon | 0 |
| n1048576-d384-ns10 | 104858 | metal | 1 | 2.249 | 2.347 | 2.622 | 2.340 | 443 | 2010 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | metal | 16 | 36.022 | 37.572 | 37.572 | 2.324 | 443 | 2010 | 1548 | metal | 0 |
| n1048576-d384-ns10 | 104858 | auto | 1 | 2.254 | 2.386 | 2.533 | 2.381 | 438 | 2010 | 1548 | metal | 0 |
| n4096-d768-ns1 | 4096 | cpu | 1 | 0.286 | 0.307 | 0.355 | 0.305 | 3445 | 2023 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | cpu | 16 | 4.635 | 4.833 | 4.833 | 0.311 | 3413 | 2023 | 12 | cpu-neon | 0 |
| n4096-d768-ns1 | 4096 | metal | 1 | 0.403 | 0.435 | 0.503 | 0.431 | 2433 | 2023 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | metal | 16 | 6.525 | 7.031 | 7.031 | 0.437 | 2441 | 2023 | 12 | metal | 0 |
| n4096-d768-ns1 | 4096 | auto | 1 | 0.288 | 0.315 | 0.340 | 0.310 | 3436 | 2023 | 12 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 1 | 1.084 | 1.161 | 1.195 | 1.154 | 914 | 2071 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | cpu | 16 | 17.427 | 18.002 | 18.002 | 1.155 | 911 | 2071 | 48 | cpu-neon | 0 |
| n16384-d768-ns1 | 16384 | metal | 1 | 0.857 | 0.931 | 1.017 | 0.928 | 1153 | 2071 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | metal | 16 | 13.698 | 15.217 | 15.217 | 0.904 | 1151 | 2071 | 48 | metal | 0 |
| n16384-d768-ns1 | 16384 | auto | 1 | 0.863 | 0.976 | 1.023 | 0.968 | 1122 | 2071 | 48 | metal | 0 |
| n65536-d768-ns1 | 65536 | cpu | 1 | 3.934 | 4.298 | 4.495 | 4.279 | 251 | 308 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | cpu | 16 | 64.835 | 69.620 | 69.620 | 4.497 | 244 | 308 | 193 | cpu-neon | 0 |
| n65536-d768-ns1 | 65536 | metal | 1 | 2.632 | 2.830 | 2.928 | 2.807 | 375 | 302 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | metal | 16 | 42.294 | 43.654 | 43.654 | 2.809 | 376 | 302 | 193 | metal | 0 |
| n65536-d768-ns1 | 65536 | auto | 1 | 2.630 | 2.795 | 2.909 | 2.789 | 376 | 308 | 193 | metal | 0 |
| n262144-d768-ns1 | 262144 | cpu | 1 | 16.068 | 17.180 | 17.502 | 17.154 | 62 | 818 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | cpu | 16 | 258.875 | 265.241 | 265.241 | 16.810 | 63 | 818 | 771 | cpu-neon | 0 |
| n262144-d768-ns1 | 262144 | metal | 1 | 9.366 | 9.732 | 10.582 | 9.720 | 106 | 818 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | metal | 16 | 149.922 | 153.078 | 153.078 | 9.687 | 106 | 818 | 771 | metal | 0 |
| n262144-d768-ns1 | 262144 | auto | 1 | 9.652 | 10.036 | 10.796 | 10.026 | 103 | 818 | 771 | metal | 0 |
| n4096-d768-ns10 | 410 | cpu | 1 | 0.068 | 0.078 | 0.088 | 0.075 | 14315 | 830 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | cpu | 16 | 1.113 | 1.274 | 1.274 | 0.075 | 14199 | 830 | 12 | cpu-neon | 0 |
| n4096-d768-ns10 | 410 | metal | 1 | 0.239 | 0.256 | 0.309 | 0.253 | 4152 | 830 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | metal | 16 | 3.791 | 4.209 | 4.209 | 0.251 | 4208 | 830 | 12 | metal | 0 |
| n4096-d768-ns10 | 410 | auto | 1 | 0.067 | 0.076 | 0.079 | 0.073 | 14544 | 830 | 12 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 1 | 0.145 | 0.165 | 0.187 | 0.161 | 6730 | 878 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | cpu | 16 | 2.341 | 2.711 | 2.711 | 0.167 | 6757 | 878 | 48 | cpu-neon | 0 |
| n16384-d768-ns10 | 1638 | metal | 1 | 0.300 | 0.324 | 0.366 | 0.316 | 3296 | 879 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | metal | 16 | 4.949 | 6.046 | 6.046 | 0.327 | 3177 | 889 | 48 | metal | 0 |
| n16384-d768-ns10 | 1638 | auto | 1 | 0.142 | 0.167 | 0.200 | 0.163 | 6842 | 878 | 48 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 1 | 0.465 | 0.530 | 0.574 | 0.519 | 2101 | 1076 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | cpu | 16 | 7.591 | 7.809 | 7.809 | 0.503 | 2120 | 1076 | 193 | cpu-neon | 0 |
| n65536-d768-ns10 | 6554 | metal | 1 | 0.521 | 0.604 | 0.727 | 0.602 | 1873 | 1077 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | metal | 16 | 8.416 | 9.223 | 9.223 | 0.567 | 1900 | 1077 | 193 | metal | 0 |
| n65536-d768-ns10 | 6554 | auto | 1 | 0.489 | 0.533 | 0.560 | 0.528 | 2027 | 1076 | 193 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 1 | 1.658 | 1.884 | 2.006 | 1.869 | 591 | 1075 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | cpu | 16 | 26.596 | 27.431 | 27.431 | 1.725 | 600 | 1075 | 771 | cpu-neon | 0 |
| n262144-d768-ns10 | 26214 | metal | 1 | 1.276 | 1.337 | 1.428 | 1.333 | 783 | 1076 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | metal | 16 | 20.417 | 20.973 | 20.973 | 1.333 | 781 | 1076 | 771 | metal | 0 |
| n262144-d768-ns10 | 26214 | auto | 1 | 1.244 | 1.342 | 1.543 | 1.337 | 791 | 1076 | 771 | metal | 0 |

## Metal vs optimized CPU (p95 wall, median across runs)

| dataset | batch | cpu p95 ms | metal p95 ms | speedup (cpu/metal) | auto p95 ms | auto vs cpu |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.174 | 0.336 | 0.52x | 0.178 | +2% |
| n4096-d384-ns1 | 16 | 2.663 | 5.454 | 0.49x | – | – |
| n16384-d384-ns1 | 1 | 0.584 | 0.643 | 0.91x | 0.630 | +8% |
| n16384-d384-ns1 | 16 | 8.965 | 10.012 | 0.90x | – | – |
| n65536-d384-ns1 | 1 | 2.247 | 1.598 | 1.41x | 1.595 | -29% |
| n65536-d384-ns1 | 16 | 33.688 | 24.929 | 1.35x | – | – |
| n262144-d384-ns1 | 1 | 8.937 | 5.318 | 1.68x | 5.426 | -39% |
| n262144-d384-ns1 | 16 | 136.535 | 82.333 | 1.66x | – | – |
| n1048576-d384-ns1 | 1 | 34.837 | 20.023 | 1.74x | 20.632 | -41% |
| n1048576-d384-ns1 | 16 | 541.394 | 321.016 | 1.69x | – | – |
| n4096-d384-ns10 | 1 | 0.061 | 0.248 | 0.24x | 0.063 | +3% |
| n4096-d384-ns10 | 16 | 1.000 | 4.098 | 0.24x | – | – |
| n16384-d384-ns10 | 1 | 0.112 | 0.295 | 0.38x | 0.115 | +2% |
| n16384-d384-ns10 | 16 | 1.933 | 4.886 | 0.40x | – | – |
| n65536-d384-ns10 | 1 | 0.292 | 0.432 | 0.68x | 0.289 | -1% |
| n65536-d384-ns10 | 16 | 4.541 | 7.046 | 0.64x | – | – |
| n262144-d384-ns10 | 1 | 0.973 | 0.835 | 1.17x | 0.899 | -8% |
| n262144-d384-ns10 | 16 | 15.137 | 13.700 | 1.10x | – | – |
| n1048576-d384-ns10 | 1 | 3.675 | 2.347 | 1.57x | 2.386 | -35% |
| n1048576-d384-ns10 | 16 | 56.849 | 37.572 | 1.51x | – | – |
| n4096-d768-ns1 | 1 | 0.307 | 0.435 | 0.71x | 0.315 | +2% |
| n4096-d768-ns1 | 16 | 4.833 | 7.031 | 0.69x | – | – |
| n16384-d768-ns1 | 1 | 1.161 | 0.931 | 1.25x | 0.976 | -16% |
| n16384-d768-ns1 | 16 | 18.002 | 15.217 | 1.18x | – | – |
| n65536-d768-ns1 | 1 | 4.298 | 2.830 | 1.52x | 2.795 | -35% |
| n65536-d768-ns1 | 16 | 69.620 | 43.654 | 1.59x | – | – |
| n262144-d768-ns1 | 1 | 17.180 | 9.732 | 1.77x | 10.036 | -42% |
| n262144-d768-ns1 | 16 | 265.241 | 153.078 | 1.73x | – | – |
| n4096-d768-ns10 | 1 | 0.078 | 0.256 | 0.31x | 0.076 | -3% |
| n4096-d768-ns10 | 16 | 1.274 | 4.209 | 0.30x | – | – |
| n16384-d768-ns10 | 1 | 0.165 | 0.324 | 0.51x | 0.167 | +1% |
| n16384-d768-ns10 | 16 | 2.711 | 6.046 | 0.45x | – | – |
| n65536-d768-ns10 | 1 | 0.530 | 0.604 | 0.88x | 0.533 | +1% |
| n65536-d768-ns10 | 16 | 7.809 | 9.223 | 0.85x | – | – |
| n262144-d768-ns10 | 1 | 1.884 | 1.337 | 1.41x | 1.342 | -29% |
| n262144-d768-ns10 | 16 | 27.431 | 20.973 | 1.31x | – | – |

## Metal time breakdown (median of run p50s, ms)

| dataset | batch | score (dispatch+sync) | dispatch | sync | topk | gpu (supplementary) |
|---|---|---|---|---|---|---|
| n4096-d384-ns1 | 1 | 0.255 | 0.005 | 0.249 | 0.007 | 0.056 |
| n16384-d384-ns1 | 1 | 0.507 | 0.005 | 0.500 | 0.020 | 0.284 |
| n65536-d384-ns1 | 1 | 1.379 | 0.007 | 1.371 | 0.065 | 1.163 |
| n262144-d384-ns1 | 1 | 4.725 | 0.006 | 4.716 | 0.237 | 4.467 |
| n1048576-d384-ns1 | 1 | 18.225 | 0.010 | 18.212 | 0.823 | 17.920 |
| n4096-d384-ns10 | 1 | 0.179 | 0.005 | 0.173 | 0.002 | 0.011 |
| n16384-d384-ns10 | 1 | 0.208 | 0.005 | 0.203 | 0.004 | 0.038 |
| n65536-d384-ns10 | 1 | 0.328 | 0.005 | 0.322 | 0.010 | 0.121 |
| n262144-d384-ns10 | 1 | 0.679 | 0.006 | 0.672 | 0.027 | 0.470 |
| n1048576-d384-ns10 | 1 | 2.051 | 0.006 | 2.041 | 0.119 | 1.791 |
| n4096-d768-ns1 | 1 | 0.347 | 0.005 | 0.341 | 0.006 | 0.149 |
| n16384-d768-ns1 | 1 | 0.782 | 0.006 | 0.775 | 0.019 | 0.573 |
| n65536-d768-ns1 | 1 | 2.495 | 0.008 | 2.487 | 0.065 | 2.275 |
| n262144-d768-ns1 | 1 | 9.047 | 0.007 | 9.039 | 0.234 | 8.783 |
| n4096-d768-ns10 | 1 | 0.191 | 0.004 | 0.186 | 0.002 | 0.021 |
| n16384-d768-ns10 | 1 | 0.246 | 0.005 | 0.241 | 0.004 | 0.062 |
| n65536-d768-ns10 | 1 | 0.445 | 0.006 | 0.439 | 0.009 | 0.237 |
| n262144-d768-ns10 | 1 | 1.139 | 0.006 | 1.129 | 0.062 | 0.886 |

## Cold open

| dataset | backend | open ms (median) | first query ms (median) | DB MiB | footprint after open MiB |
|---|---|---|---|---|---|
| n4096-d384-ns1 | cpu | 17.9 | 0.215 | 9 | 41 |
| n4096-d384-ns1 | metal | 18.1 | 1.475 | 9 | 42 |
| n4096-d384-ns1 | auto | 18.2 | 0.210 | 9 | 41 |
| n16384-d384-ns1 | cpu | 72.2 | 0.649 | 34 | 67 |
| n16384-d384-ns1 | metal | 68.1 | 2.190 | 34 | 68 |
| n16384-d384-ns1 | auto | 67.7 | 2.130 | 34 | 68 |
| n65536-d384-ns1 | cpu | 326.1 | 2.225 | 137 | 165 |
| n65536-d384-ns1 | metal | 344.6 | 4.122 | 137 | 165 |
| n65536-d384-ns1 | auto | 343.4 | 4.050 | 137 | 165 |
| n262144-d384-ns1 | cpu | 1477.4 | 21.556 | 549 | 427 |
| n262144-d384-ns1 | metal | 1443.6 | 11.556 | 549 | 427 |
| n262144-d384-ns1 | auto | 1378.1 | 12.164 | 549 | 427 |
| n1048576-d384-ns1 | cpu | 5955.6 | 93.587 | 2198 | 1981 |
| n1048576-d384-ns1 | metal | 6419.8 | 59.068 | 2198 | 1981 |
| n1048576-d384-ns1 | auto | 6088.4 | 61.944 | 2198 | 1981 |
| n4096-d384-ns10 | cpu | 20.5 | 0.124 | 9 | 1982 |
| n4096-d384-ns10 | metal | 20.2 | 1.444 | 9 | 1982 |
| n4096-d384-ns10 | auto | 20.5 | 0.137 | 9 | 1982 |
| n16384-d384-ns10 | cpu | 76.4 | 0.171 | 34 | 2008 |
| n16384-d384-ns10 | metal | 77.0 | 1.822 | 34 | 2008 |
| n16384-d384-ns10 | auto | 76.3 | 0.178 | 34 | 2008 |
| n65536-d384-ns10 | cpu | 335.7 | 0.386 | 137 | 2103 |
| n65536-d384-ns10 | metal | 328.0 | 2.663 | 137 | 2103 |
| n65536-d384-ns10 | auto | 334.2 | 0.376 | 137 | 2103 |
| n262144-d384-ns10 | cpu | 1498.4 | 1.013 | 549 | 457 |
| n262144-d384-ns10 | metal | 1437.8 | 6.931 | 549 | 457 |
| n262144-d384-ns10 | auto | 1407.9 | 6.566 | 549 | 457 |
| n1048576-d384-ns10 | cpu | 5892.6 | 3.762 | 2197 | 2009 |
| n1048576-d384-ns10 | metal | 5933.6 | 28.720 | 2197 | 2010 |
| n1048576-d384-ns10 | auto | 5905.1 | 26.363 | 2197 | 2010 |
| n4096-d768-ns1 | cpu | 33.8 | 0.382 | 17 | 2023 |
| n4096-d768-ns1 | metal | 33.7 | 2.237 | 17 | 2023 |
| n4096-d768-ns1 | auto | 34.9 | 1.154 | 17 | 2023 |
| n16384-d768-ns1 | cpu | 158.7 | 1.476 | 66 | 2071 |
| n16384-d768-ns1 | metal | 156.9 | 2.585 | 66 | 2071 |
| n16384-d768-ns1 | auto | 157.9 | 2.603 | 66 | 2071 |
| n65536-d768-ns1 | cpu | 639.2 | 5.548 | 265 | 308 |
| n65536-d768-ns1 | metal | 632.9 | 6.144 | 265 | 302 |
| n65536-d768-ns1 | auto | 594.8 | 6.076 | 265 | 300 |
| n262144-d768-ns1 | cpu | 2845.9 | 16.691 | 1062 | 818 |
| n262144-d768-ns1 | metal | 2849.4 | 19.569 | 1062 | 818 |
| n262144-d768-ns1 | auto | 2857.9 | 20.025 | 1062 | 818 |
| n4096-d768-ns10 | cpu | 35.2 | 0.143 | 17 | 830 |
| n4096-d768-ns10 | metal | 34.7 | 1.234 | 17 | 830 |
| n4096-d768-ns10 | auto | 33.8 | 0.134 | 17 | 830 |
| n16384-d768-ns10 | cpu | 150.9 | 0.228 | 66 | 878 |
| n16384-d768-ns10 | metal | 148.7 | 1.841 | 66 | 879 |
| n16384-d768-ns10 | auto | 147.0 | 0.222 | 66 | 878 |
| n65536-d768-ns10 | cpu | 644.2 | 0.587 | 265 | 1076 |
| n65536-d768-ns10 | metal | 600.3 | 3.803 | 265 | 1077 |
| n65536-d768-ns10 | auto | 630.7 | 0.594 | 265 | 1076 |
| n262144-d768-ns10 | cpu | 2914.5 | 1.850 | 1062 | 1075 |
| n262144-d768-ns10 | metal | 2763.4 | 10.606 | 1062 | 1076 |
| n262144-d768-ns10 | auto | 2813.6 | 11.630 | 1062 | 1076 |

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
| n65536-d768-ns1 | cpu | 1 | 673.6 | 678.0 | 3/3 |
| n65536-d768-ns1 | cpu | 100 | 711.9 | 723.8 | 3/3 |
| n65536-d768-ns1 | cpu | 1000 | 743.3 | 752.7 | 3/3 |
| n65536-d768-ns1 | metal | 1 | 632.8 | 638.7 | 3/3 |
| n65536-d768-ns1 | metal | 100 | 636.5 | 642.5 | 3/3 |
| n65536-d768-ns1 | metal | 1000 | 718.0 | 725.0 | 3/3 |
| n262144-d384-ns1 | cpu | 1 | 1467.2 | 1475.2 | 3/3 |
| n262144-d384-ns1 | cpu | 100 | 1567.5 | 1575.9 | 3/3 |
| n262144-d384-ns1 | cpu | 1000 | 1489.8 | 1497.7 | 3/3 |
| n262144-d384-ns1 | metal | 1 | 1563.1 | 1572.8 | 3/3 |
| n262144-d384-ns1 | metal | 100 | 1470.9 | 1480.7 | 3/3 |
| n262144-d384-ns1 | metal | 1000 | 1592.4 | 1602.5 | 3/3 |

V0 republishes by full snapshot rebuild from SQLite, so cost grows with corpus size.

## Service level (loopback TCP, sequential client, median across runs)

| dataset | backend | transport | query | p50 ms | p95 ms | p99 ms | errors | note |
|---|---|---|---|---|---|---|---|---|
| n65536-d768-ns1 | cpu | http | cached_vector | 4.292 | 4.653 | 5.013 | 0 |  |
| n65536-d768-ns1 | cpu | grpc | cached_vector | 4.172 | 4.508 | 4.840 | 0 |  |
| n65536-d768-ns1 | cpu | http | text | 13.016 | 15.475 | 15.698 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n65536-d768-ns1 | metal | http | cached_vector | 2.944 | 3.116 | 3.340 | 0 |  |
| n65536-d768-ns1 | metal | grpc | cached_vector | 2.770 | 2.905 | 3.066 | 0 |  |
| n65536-d768-ns1 | metal | http | text | 11.063 | 13.482 | 13.749 | 0 | timing only: real query embedding against the synthetic 768-d corpus (results not semantically meaningful) |
| n262144-d384-ns1 | cpu | http | cached_vector | 8.193 | 8.671 | 9.134 | 0 |  |
| n262144-d384-ns1 | cpu | grpc | cached_vector | 8.108 | 8.645 | 9.092 | 0 |  |
| n262144-d384-ns1 | metal | http | cached_vector | 5.373 | 5.531 | 5.932 | 0 |  |
| n262144-d384-ns1 | metal | grpc | cached_vector | 5.313 | 5.683 | 6.042 | 0 |  |

## Sustained closed loop

| dataset | backend | clients | duration | QPS | p50 | p95 | p99 | errors | footprint min–max MiB | swap delta MiB |
|---|---|---|---|---|---|---|---|---|---|---|
| n262144-d384-ns1 | cpu | 4 | 10m0s | 113 | 36.050 | 59.078 | 83.706 | 0 | 670–686 | -16 |
| n262144-d384-ns1 | metal | 4 | 10m0s | 192 | 5.271 | 68.140 | 173.040 | 0 | 671–672 | 0 |

cpu per interval: 120 qps/p95 56.82ms; 119 qps/p95 57.66ms; 114 qps/p95 59.11ms; 110 qps/p95 59.50ms; 110 qps/p95 59.55ms; 111 qps/p95 59.14ms; 111 qps/p95 59.01ms; 111 qps/p95 58.77ms; 111 qps/p95 59.27ms; 111 qps/p95 59.34ms; 0 qps/p95 34.83ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

metal per interval: 192 qps/p95 68.28ms; 192 qps/p95 68.23ms; 192 qps/p95 68.55ms; 192 qps/p95 67.84ms; 192 qps/p95 67.92ms; 192 qps/p95 68.12ms; 192 qps/p95 68.52ms; 192 qps/p95 67.88ms; 192 qps/p95 67.88ms; 192 qps/p95 68.01ms; 0 qps/p95 37.15ms. Thermal at end: Note: No thermal warning level has been recorded | Note: No performance warning level has been recorded | Note: No CPU power status has been recorded

Raw per-query samples: `samples.csv.gz`; sustained samples: `sustained.csv.gz` (gzip-compressed after the run); everything else: `results.json`.
