# MemoryDB — V0 Goal Spec

Status: experimental | Target: Apple Silicon M2 Air, 16 GB | Full requirements: see sections below (condensed from the V0 PRD)

## Objective

Build an embedded memory engine for LLMs that works like SQLite: a C17 `libmemory` keeps raw conversation events in SQLite (WAL, synchronous FULL) and does exact dense-vector retrieval through interchangeable backends (scalar CPU, NEON/Accelerate CPU, Metal). A Go daemon (`memoryd`: HTTP via gorilla/mux and gRPC) and a CLI (`memoryctl`) sit on top. The goal is to find out, with reproducible measurements on a fanless M2 Air, whether Metal materially improves the complete retrieval workload. The outcome is a GO / ITERATE / PIVOT / NO-GO verdict in `docs/decision.md`. Raw evidence is preserved: no generative write-time transformation, no LLM-driven mutation. This is a research engine, not a production database. It does not reproduce RAW-RAG.

## Constraints (non-negotiable)

- **Languages:** C17 (Apple Clang), Objective-C ARC only in the Metal bridge, MSL shaders, Go. No Rust, Python, Docker, cloud or external DB.
- **Persistence:** C is the only persistence owner. It uses the SQLite C API with WAL, foreign keys, prepared statements, busy timeout, versioned migrations and the backup API. There is no global mutable engine state.
- **CGO safety:** no retained Go pointers, no callbacks into Go, and copies made across the ABI. C-owned memory stays alive until GPU work completes.
- **Backend selection:** backends are `cpu|metal|auto`. Explicit `metal` fails clearly if Metal is unavailable. `auto` reports the effective backend and the reason. No CUDA stub.
- **Twelve-Factor:**
  - configuration comes from env (`MEMORY_*` vars listed in the PRD)
  - listeners bind to loopback only (nonloopback is rejected)
  - body sizes, timeouts and queue depth are bounded
  - SIGINT/SIGTERM triggers a graceful drain
  - no request text or secrets are logged
- **Memory:** the native memory budget defaults to 2 GiB. Over-budget operations are rejected before commit. Tests and builds use no network once dependencies are fetched.
- **Out of scope:** CUDA, ANN/HNSW, quantization, auth/TLS, multi-process writers, MCP, GUI, hosting, replication.

## Acceptance criteria

### Engine and data
- [x] `include/memory.h` defines a versioned opaque ABI: `mem_open/close/append/search/delete/stats/free_results/backup`. It documents ownership, threading, units and status codes. Invalid public input returns an error and never aborts.
- [x] The schema has `events`, `chunks` and `embeddings` tables:
  - exact original UTF-8 bytes are preserved
  - ordering is by ordinal
  - chunks are at most 256 tokens, stored as byte offsets, with no invalid-UTF-8 splits
  - there is one embedding profile per DB
  - mixed dimensions or profiles, NaN, Inf and zero-norm vectors are rejected
- [x] `(namespace, event_id)` is unique. An identical replay returns the original ID and a conflicting replay fails.
- [x] An event and its chunks and vectors commit atomically. Success is acknowledged only after the search snapshot is published. If publication fails, the index is marked dirty and rebuilt before any successful query.
- [x] Delete removes the event's chunks and vectors transactionally and invalidates the snapshot.
- [x] The namespace filter is applied before scoring. There is no global top-k followed by filtering. Ties break deterministically by chunk ID.

### Backends
- [x] The scalar reference backend and the NEON/Accelerate backend produce identical deterministic top-k.
- [x] The Metal backend:
  - uses shared MTLBuffers, a persistent queue and pipeline, and a resident snapshot
  - does not copy the matrix per query
  - uses CPU top-k
  - times dispatch, sync and top-k separately
- [x] Parity between backends:
  - absolute score error is at most 1e-4
  - top-k matches exactly where scores are separated, with a tie-aware comparison within tolerance
  - there are zero cross-namespace hits
- [x] Metal dispatch is verified by native counters plus a hardware check.

### Service and CLI
- [x] The protobuf `memory.v1.MemoryService` defines Append, Search, DeleteEvent, Stats and Backup (local admin only), with a text/vector oneof and `top_k` limited to 1..100.
- [x] HTTP serves `/v1/events`, `/v1/search`, `DELETE /v1/events/{id}`, `/v1/stats`, `/healthz` and `/readyz`. HTTP and gRPC share service methods.
- [x] Errors map consistently across HTTP and gRPC: 400/INVALID_ARGUMENT, 409/ALREADY_EXISTS, 404/NOT_FOUND, 429/RESOURCE_EXHAUSTED, 503/UNAVAILABLE, 500/INTERNAL.
- [x] `memoryctl ingest|search|delete|stats|backup` reads JSONL and writes JSON.
- [x] `memoryd` drains on SIGTERM.

### Correctness gate
- [x] `make test` (CPU-only) and `make sanitize` (ASan/UBSan) pass.
- [x] `make test-metal` passes on the M2 and fails clearly when no Metal hardware is present.
- [x] Raw bytes and search results survive restart, delete and an interrupted transaction. Concurrent read/write tests pass.

### Real-data eval
- [x] Real-mode provider: the Homebrew `llama-server` (llama.cpp 0.9.0 build 12110, Metal) runs as a separately started service with `--embeddings` on `127.0.0.1:8092`. It serves a dedicated small embedding GGUF, defaulting to `nomic-embed-text-v1.5` (768d), with `bge-small-en-v1.5` (384d) as an option. The model is never the LFM3 chat model.
  - `scripts/embed-server.sh start|stop|status` manages it. It downloads the GGUF from a pinned Hugging Face commit into the git-ignored `models/` directory in the project (not `~/.cache`, so nothing is written outside the project), verifies its SHA-256 and needs no root.
  - The GGUF filename, SHA-256 and llama.cpp build are recorded in each run.
- [x] The embedding adapter (`MEMORY_EMBED_PROVIDER=llamacpp`) calls the OpenAI-compatible `POST /v1/embeddings`:
  - the dimension is verified
  - batches are bounded
  - task prefixes (`search_document:` / `search_query:`) are applied as the model card requires
  - token counts for 256-token chunking come from the server's `/tokenize` endpoint, which is the model's own tokenizer
  - if `/tokenize` is unavailable, real mode halts; word counts are never used
  - an Ollama `/api/embed` adapter (`MEMORY_EMBED_PROVIDER=ollama`) uses a pinned Go WordPiece tokenizer (`internal/embed/wordpiece`), validated against both runtimes
- [x] The contention run (bench case `contention`) uses the LFM3-Omni-2B model from `~/Projects/liquidlfm3` on `127.0.0.1:8091` as the "local model active" load. The model's memory use is noted, and the case is skipped with a reason if it would cause swapping. (Implementation note: `scripts/contention-llm.sh` serves the model with llama-server bound to loopback, instead of `lfm start`. `lfm`'s proxy on :8091 fronts a public URL and logs prompts, and its upstream defaults to :8092, the embedding server's port.)
- [x] A checked-in synthetic conversation fixture has at least 30 labeled queries covering exact terms, paraphrase, multi-turn, changed preference, negative and namespace cases.
- [x] `make bench-real` reports Recall@5, Recall@10, MRR and per-query results for CPU and Metal using identical embeddings.

### Benchmarks and decision
- [x] `make bench` runs the following matrix on the M2:
  - 4K, 16K, 64K, 256K and 1M vectors, at 384 and 768 dimensions, k=10
  - batch sizes 1 and 16
  - 1 namespace and 10 namespaces
  - warm and cold
  - append batches of 1, 100 and 1000
  - a 10-minute sustained run
- [x] Benchmark method:
  - at least 3 runs per case, at least 200 queries per case, alternating backend order
  - report p50/p95/p99, QPS, RSS/footprint, native allocation counters, DB size, startup, ingest throughput and error count
  - the 1M×768 case is skipped with a stated reason unless it is safe to run
- [x] Results are saved to `bench/results/<run-id>/` as JSON/CSV plus a human-readable report. Each run records:
  - environment: macOS, cores, compiler and flags, Go version, SHA, power and thermal state
  - inputs: seed and dataset hashes
- [x] `make report` writes `docs/decision.md`. It evaluates the practical, product-signal and quality gates as fixed in the PRD, records the actual numbers and gives a GO/ITERATE/PIVOT/NO-GO verdict (UNVALIDATED if M2 data is missing). Gates are never relaxed after the fact.

### Delivery
- [x] The repo layout matches the PRD. Dependencies are pinned, `go.sum` and the generated protobuf files are committed, and `make doctor|build|test|test-metal|sanitize|proto|bench|bench-real|verify|report` all exist.
- [x] The README has a clean-checkout quickstart, env defaults and local model setup. It also states that deletion is not forensic erasure and that namespaces are not authentication.

## Verify

```sh
make doctor && make build && make test && make sanitize && make test-metal && make verify
# Decision phase (real mode needs the embed server up):
scripts/embed-server.sh start && curl -sf 127.0.0.1:8092/health && \
make bench && make bench-real && make report && test -s docs/decision.md
```

## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phases 1–6.
    - Phase 1 (873c5ab): C engine core.
    - Phase 2 (95703fc): `cpu-neon` backend and parity suite.
    - Phase 3 (28e8812): Go layer.
    - Phase 4 (d26024a): Metal backend.
    - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - Phase 6 (harness f32a1bb, results c0ec3c7).
  - `make test`, `make sanitize`, `make tsan`, `make test-metal` and `make bench-real` all pass.
- **Phase 6 harness (`bench/matrix`):**
  - Targets: `make bench` (~47 min), `make bench-quick` (~30 s, sanity only) and `make bench-contention`.
  - Datasets are cached in the git-ignored `bench/data`, with a `manifest.json` and a vector SHA-256 re-verified from the generator.
- **Full run `bench/results/20261130T093828Z-f32a1bb`:**
  - **Correctness and memory:**
    - 0 errors; parity vs cpu-ref has 0 mismatches and 0 cross-namespace hits over 36 dataset×backend pairs (max score diff ≤ 2.2e-7).
    - Native peak 1548 MiB, within the 2 GiB budget. Process peak RSS 3.1 GiB, including Go-side ingest copies.
    - 1M×768 was skipped (3.01 GiB estimate exceeds the budget).
  - **Native p95, cpu vs metal (single namespace):**

    | dataset | cpu | metal | speedup |
    |---|---|---|---|
    | 4K×384 | 0.179 ms | 0.346 ms | 0.52× (CPU wins) |
    | 16K×384 | 0.62 ms | 0.63 ms | ≈1× |
    | 64K×384 | 2.37 ms | 1.63 ms | 1.45× |
    | 256K×384 | 9.8 ms | 6.0 ms | 1.63× |
    | 1M×384 | 42.3 ms | 23.2 ms | 1.82× |
    | 64K×768 | 4.4 ms | 2.8 ms | 1.57× |
    | 256K×768 | 17.5 ms | 10.4 ms | 1.68× |

    - Batch-16 reaches 2.09× at 64K×384 and 2.01× at 256K×384.
    - Metal time is dominated by sync (waiting for the GPU). Dispatch is about 0.01 ms, and the per-query GPU floor is about 0.2–0.25 ms.
    - `auto`: within ±3–7% of cpu below its threshold, and 20–43% faster than cpu above it.
  - **Service level, p95 (sequential client):**
    - 64K×768 cached-vector: cpu 4.99 ms vs metal 3.14 ms over HTTP (−37%); gRPC 4.73 vs 2.92 ms.
    - 64K×768 text query over HTTP (includes embedding): 15.5 vs 13.9 ms, so embedding dominates.
    - 256K×384 HTTP: 8.97 vs 5.79 ms.
  - **Append-to-searchable:** about 0.7 s at 64K×768 and 1.6–1.8 s at 256K×384, from the O(N) full rebuild. This is the main product weakness.
  - **Sustained, 10 min, 4 clients, 256K×384:** cpu 110 QPS at p95 59 ms; metal 190 QPS at p95 68 ms. Throughput is 1.73×, but not at matched p95. Calls are serialized by the engine mutex, so p95 here is mostly queueing.
  - **Cold open:** 11–13 s at 1M×384 (rebuild from SQLite).
  - **Caveat — not a clean baseline:** the notes record that a VM (~2 GB), Chrome and Slack were running, and 7 GB of swap was already in use. Swap went from 7007 to 7746 MiB across the run, with about +1.25 GB during the first 1M build (not cleanly attributable). Sustained runs had a swap delta ≤ 0.
  - The process footprint in "cold open" is process-global and includes Go heap that is reclaimed lazily. Use the native MiB column for engine memory.
- **Contention case: not run.**
  - It needs the LFM3 server on :8091. `lfm start` also manages a public URL, so ask the user before starting it.
  - Run `make bench-contention` once it is up. It skips with a recorded reason if the server is unreachable or memory is short.
- **Design facts to keep:**
  - Snapshot ranges per (namespace, conversation).
  - Metal wraps core buffers with no copy.
  - `auto` threshold is 16384, provisional. Per the data the crossover is about 16K–64K at 384 dims and about 8K–16K at 768 dims.
  - Use Makefile targets, not bare `go test`.
  - The user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
- **Phase 7 (65c2c37, 04e6c8c, 8b0a788):**
  - `docs/gates.md` (fixed gates and evaluation rules) and `bench/report` behind `make report`, which writes `docs/decision.md` and `gates.json`.
  - `make verify` / `make verify-ci`.
  - `README.md`: quickstart sections verified verbatim on this machine (deterministic daemon, CLI, real-text mode); env table; error mapping; guarantees and limits.
  - `scripts/doctor.sh` (`make doctor`): real checks including a compiled Metal device probe; exits 1 on missing requirements.
  - Default ports moved to 127.0.0.1:7700/7701, because 8080 is taken by Docker Desktop here.
  - `MEMORY_EMBED_PROVIDER` accepts only `none|llamacpp`.
  - Latest `make report` (verify + sanitize + tsan all passing) gives **ITERATE (provisional)**. Practical fails only on "Metal ≥2× at a 64K+ workload" (1.46–1.82×).
  - Qualifiers that make it provisional:
    - dirty baseline, with swap already in use;
    - contention not measured;
    - 1M×768 skipped;
    - service code changed after benchmark commit f32a1bb (config defaults only; engine `src/` and `include/` are unchanged).
- **Contention (d3abe1f, results 20261130T103638Z-d3abe1f):**
  - LFM3 generated continuously on loopback :8091 (RSS 1.9 GiB, 22 completions, 0 errors, swap delta 0).
  - p95 roughly doubled under contention: 64K×768 cpu 4.46→8.82 ms, metal 2.81→5.78 ms; 256K×384 cpu 8.55→17.76 ms, metal 5.52→16.65 ms. Metal's edge mostly vanishes at 256K while the LLM shares the GPU.
  - `bench/report` now picks the latest full matrix run for the gates and the latest measured contention run separately. `docs/decision.md` has a contention section.
- **Final state (after the user closed Chrome/Slack/VM and approved lfm + Ollama):**
  - **Ollama provider (ea4ffd7):** `brew install ollama` (approved host change), `ollama serve` on loopback, `nomic-embed-text` pulled. The adapter uses `/api/embed` with `truncate=false` and a digest check.
  - **Pinned Go WordPiece tokenizer:** exact IDs vs llama.cpp and exact counts vs Ollama on 411 texts. It follows the runtimes where they deviate from the HF reference (all combining marks stripped, no 100-char word limit).
  - **Full Verify block passed** at 0e663e0/24e47e6: doctor, build, test, sanitize, test-metal, verify, embed server, `make bench`, `make bench-real` for both providers, and `make report` (which re-runs verify + sanitize + tsan).
  - **Matrix `20261130T111610Z-0e663e0`** (cleaner machine, 0 errors, swap flat):
    - Metal at 64K+ batch 1 is 1.41–1.77×.
    - Batch-16 at 64K×384 is now 1.35×, versus 2.09× in the dirty run. That confirms gates rule 3: a 13-sample p95 is noise.
    - Sustained: cpu 113 vs metal 192 QPS at p95 59 vs 68 ms.
  - **Real mode:** llama.cpp and Ollama both give Recall@1 0.909, Recall@10 1.000, MRR 0.944, identical on CPU and Metal.
  - **Contention via `lfm` itself** (`LFM_UPSTREAM_PORT=8093 lfm start`, key from `.api-keys` read at runtime and verified absent from results):
    - 17 completions, 0 errors, swap delta 0.
    - p95 roughly doubles; at 256K×384 Metal's advantage mostly disappears (5.3→16.2 ms vs cpu 9.0→17.2 ms).
    - The reported LLM RSS (224 MiB) likely excludes GPU-resident weights.
  - **`docs/decision.md`: ITERATE (provisional).**
    - Correctness, product signal, quality and Metal-on-M2 pass.
    - Practical fails only on Metal ≥2× (best 1.76×).
    - Remaining qualifiers: 4.6 GiB swap already in use; 1M×768 skipped by budget, which the spec allows.
  - Ollama and embedding servers stopped after the evaluation. Ollama stays installed.
- **All acceptance criteria are ticked and verification passes.**
- **Next step (beyond V0):** the single optimization cycle the gates allow. In order: a native batched Metal kernel, lower-latency completion, then incremental snapshot publication. Rerun `make bench` and `make report` afterwards.
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phases 1–6.
    - Phase 1 (873c5ab): C engine core.
    - Phase 2 (95703fc): `cpu-neon` backend and parity suite.
    - Phase 3 (28e8812): Go layer.
    - Phase 4 (d26024a): Metal backend.
    - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - Phase 6 (harness f32a1bb, results c0ec3c7).
  - `make test`, `make sanitize`, `make tsan`, `make test-metal` and `make bench-real` all pass.
- **Phase 6 harness (`bench/matrix`):**
  - Targets: `make bench` (~47 min), `make bench-quick` (~30 s, sanity only) and `make bench-contention`.
  - Datasets are cached in the git-ignored `bench/data`, with a `manifest.json` and a vector SHA-256 re-verified from the generator.
- **Full run `bench/results/20261130T093828Z-f32a1bb`:**
  - **Correctness and memory:**
    - 0 errors; parity vs cpu-ref has 0 mismatches and 0 cross-namespace hits over 36 dataset×backend pairs (max score diff ≤ 2.2e-7).
    - Native peak 1548 MiB, within the 2 GiB budget. Process peak RSS 3.1 GiB, including Go-side ingest copies.
    - 1M×768 was skipped (3.01 GiB estimate exceeds the budget).
  - **Native p95, cpu vs metal (single namespace):**

    | dataset | cpu | metal | speedup |
    |---|---|---|---|
    | 4K×384 | 0.179 ms | 0.346 ms | 0.52× (CPU wins) |
    | 16K×384 | 0.62 ms | 0.63 ms | ≈1× |
    | 64K×384 | 2.37 ms | 1.63 ms | 1.45× |
    | 256K×384 | 9.8 ms | 6.0 ms | 1.63× |
    | 1M×384 | 42.3 ms | 23.2 ms | 1.82× |
    | 64K×768 | 4.4 ms | 2.8 ms | 1.57× |
    | 256K×768 | 17.5 ms | 10.4 ms | 1.68× |

    - Batch-16 reaches 2.09× at 64K×384 and 2.01× at 256K×384.
    - Metal time is dominated by sync (waiting for the GPU). Dispatch is about 0.01 ms, and the per-query GPU floor is about 0.2–0.25 ms.
    - `auto`: within ±3–7% of cpu below its threshold, and 20–43% faster than cpu above it.
  - **Service level, p95 (sequential client):**
    - 64K×768 cached-vector: cpu 4.99 ms vs metal 3.14 ms over HTTP (−37%); gRPC 4.73 vs 2.92 ms.
    - 64K×768 text query over HTTP (includes embedding): 15.5 vs 13.9 ms, so embedding dominates.
    - 256K×384 HTTP: 8.97 vs 5.79 ms.
  - **Append-to-searchable:** about 0.7 s at 64K×768 and 1.6–1.8 s at 256K×384, from the O(N) full rebuild. This is the main product weakness.
  - **Sustained, 10 min, 4 clients, 256K×384:** cpu 110 QPS at p95 59 ms; metal 190 QPS at p95 68 ms. Throughput is 1.73×, but not at matched p95. Calls are serialized by the engine mutex, so p95 here is mostly queueing.
  - **Cold open:** 11–13 s at 1M×384 (rebuild from SQLite).
  - **Caveat — not a clean baseline:** the notes record that a VM (~2 GB), Chrome and Slack were running, and 7 GB of swap was already in use. Swap went from 7007 to 7746 MiB across the run, with about +1.25 GB during the first 1M build (not cleanly attributable). Sustained runs had a swap delta ≤ 0.
  - The process footprint in "cold open" is process-global and includes Go heap that is reclaimed lazily. Use the native MiB column for engine memory.
- **Contention case: not run.**
  - It needs the LFM3 server on :8091. `lfm start` also manages a public URL, so ask the user before starting it.
  - Run `make bench-contention` once it is up. It skips with a recorded reason if the server is unreachable or memory is short.
- **Design facts to keep:**
  - Snapshot ranges per (namespace, conversation).
  - Metal wraps core buffers with no copy.
  - `auto` threshold is 16384, provisional. Per the data the crossover is about 16K–64K at 384 dims and about 8K–16K at 768 dims.
  - Use Makefile targets, not bare `go test`.
  - The user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
- **Phase 7 (65c2c37, 04e6c8c, 8b0a788):**
  - `docs/gates.md` (fixed gates and evaluation rules) and `bench/report` behind `make report`, which writes `docs/decision.md` and `gates.json`.
  - `make verify` / `make verify-ci`.
  - `README.md`: quickstart sections verified verbatim on this machine (deterministic daemon, CLI, real-text mode); env table; error mapping; guarantees and limits.
  - `scripts/doctor.sh` (`make doctor`): real checks including a compiled Metal device probe; exits 1 on missing requirements.
  - Default ports moved to 127.0.0.1:7700/7701, because 8080 is taken by Docker Desktop here.
  - `MEMORY_EMBED_PROVIDER` accepts only `none|llamacpp`.
  - Latest `make report` (verify + sanitize + tsan all passing) gives **ITERATE (provisional)**. Practical fails only on "Metal ≥2× at a 64K+ workload" (1.46–1.82×).
  - Qualifiers that make it provisional:
    - dirty baseline, with swap already in use;
    - contention not measured;
    - 1M×768 skipped;
    - service code changed after benchmark commit f32a1bb (config defaults only; engine `src/` and `include/` are unchanged).
- **Contention (d3abe1f, results 20261130T103638Z-d3abe1f):**
  - LFM3 generated continuously on loopback :8091 (RSS 1.9 GiB, 22 completions, 0 errors, swap delta 0).
  - p95 roughly doubled under contention: 64K×768 cpu 4.46→8.82 ms, metal 2.81→5.78 ms; 256K×384 cpu 8.55→17.76 ms, metal 5.52→16.65 ms. Metal's edge mostly vanishes at 256K while the LLM shares the GPU.
  - `bench/report` now picks the latest full matrix run for the gates and the latest measured contention run separately. `docs/decision.md` has a contention section.
- **All acceptance criteria are ticked.**
  - Final step: run the full Verify block (doctor/build/test/sanitize/test-metal/verify, then embed server + `make bench` + `make bench-real` + `make report`).
  - The fresh `make bench` at HEAD also clears the "code changed since benchmark" qualifier.
  - The remaining provisional qualifiers are the dirty baseline (user apps and swap; only the user can clear that) and the 1M×768 budget skip, which the spec allows.
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phases 1–6.
    - Phase 1 (873c5ab): C engine core.
    - Phase 2 (95703fc): `cpu-neon` backend and parity suite.
    - Phase 3 (28e8812): Go layer.
    - Phase 4 (d26024a): Metal backend.
    - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - Phase 6 (harness f32a1bb, results c0ec3c7).
  - `make test`, `make sanitize`, `make tsan`, `make test-metal` and `make bench-real` all pass.
- **Phase 6 harness (`bench/matrix`):**
  - Targets: `make bench` (~47 min), `make bench-quick` (~30 s, sanity only) and `make bench-contention`.
  - Datasets are cached in the git-ignored `bench/data`, with a `manifest.json` and a vector SHA-256 re-verified from the generator.
- **Full run `bench/results/20261130T093828Z-f32a1bb`:**
  - **Correctness and memory:**
    - 0 errors; parity vs cpu-ref has 0 mismatches and 0 cross-namespace hits over 36 dataset×backend pairs (max score diff ≤ 2.2e-7).
    - Native peak 1548 MiB, within the 2 GiB budget. Process peak RSS 3.1 GiB, including Go-side ingest copies.
    - 1M×768 was skipped (3.01 GiB estimate exceeds the budget).
  - **Native p95, cpu vs metal (single namespace):**

    | dataset | cpu | metal | speedup |
    |---|---|---|---|
    | 4K×384 | 0.179 ms | 0.346 ms | 0.52× (CPU wins) |
    | 16K×384 | 0.62 ms | 0.63 ms | ≈1× |
    | 64K×384 | 2.37 ms | 1.63 ms | 1.45× |
    | 256K×384 | 9.8 ms | 6.0 ms | 1.63× |
    | 1M×384 | 42.3 ms | 23.2 ms | 1.82× |
    | 64K×768 | 4.4 ms | 2.8 ms | 1.57× |
    | 256K×768 | 17.5 ms | 10.4 ms | 1.68× |

    - Batch-16 reaches 2.09× at 64K×384 and 2.01× at 256K×384.
    - Metal time is dominated by sync (waiting for the GPU). Dispatch is about 0.01 ms, and the per-query GPU floor is about 0.2–0.25 ms.
    - `auto`: within ±3–7% of cpu below its threshold, and 20–43% faster than cpu above it.
  - **Service level, p95 (sequential client):**
    - 64K×768 cached-vector: cpu 4.99 ms vs metal 3.14 ms over HTTP (−37%); gRPC 4.73 vs 2.92 ms.
    - 64K×768 text query over HTTP (includes embedding): 15.5 vs 13.9 ms, so embedding dominates.
    - 256K×384 HTTP: 8.97 vs 5.79 ms.
  - **Append-to-searchable:** about 0.7 s at 64K×768 and 1.6–1.8 s at 256K×384, from the O(N) full rebuild. This is the main product weakness.
  - **Sustained, 10 min, 4 clients, 256K×384:** cpu 110 QPS at p95 59 ms; metal 190 QPS at p95 68 ms. Throughput is 1.73×, but not at matched p95. Calls are serialized by the engine mutex, so p95 here is mostly queueing.
  - **Cold open:** 11–13 s at 1M×384 (rebuild from SQLite).
  - **Caveat — not a clean baseline:** the notes record that a VM (~2 GB), Chrome and Slack were running, and 7 GB of swap was already in use. Swap went from 7007 to 7746 MiB across the run, with about +1.25 GB during the first 1M build (not cleanly attributable). Sustained runs had a swap delta ≤ 0.
  - The process footprint in "cold open" is process-global and includes Go heap that is reclaimed lazily. Use the native MiB column for engine memory.
- **Contention case: not run.**
  - It needs the LFM3 server on :8091. `lfm start` also manages a public URL, so ask the user before starting it.
  - Run `make bench-contention` once it is up. It skips with a recorded reason if the server is unreachable or memory is short.
- **Design facts to keep:**
  - Snapshot ranges per (namespace, conversation).
  - Metal wraps core buffers with no copy.
  - `auto` threshold is 16384, provisional. Per the data the crossover is about 16K–64K at 384 dims and about 8K–16K at 768 dims.
  - Use Makefile targets, not bare `go test`.
  - The user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
- **Phase 7 (65c2c37, 04e6c8c, 8b0a788):**
  - `docs/gates.md` (fixed gates and evaluation rules) and `bench/report` behind `make report`, which writes `docs/decision.md` and `gates.json`.
  - `make verify` / `make verify-ci`.
  - `README.md`: quickstart sections verified verbatim on this machine (deterministic daemon, CLI, real-text mode); env table; error mapping; guarantees and limits.
  - `scripts/doctor.sh` (`make doctor`): real checks including a compiled Metal device probe; exits 1 on missing requirements.
  - Default ports moved to 127.0.0.1:7700/7701, because 8080 is taken by Docker Desktop here.
  - `MEMORY_EMBED_PROVIDER` accepts only `none|llamacpp`.
  - Latest `make report` (verify + sanitize + tsan all passing) gives **ITERATE (provisional)**. Practical fails only on "Metal ≥2× at a 64K+ workload" (1.46–1.82×).
  - Qualifiers that make it provisional:
    - dirty baseline, with swap already in use;
    - contention not measured;
    - 1M×768 skipped;
    - service code changed after benchmark commit f32a1bb (config defaults only; engine `src/` and `include/` are unchanged).
- **All phases are ticked. The only open acceptance criterion is the contention run** (Real-data eval: LFM3 as the "local model active" load).
  - It needs LFM3 serving on 127.0.0.1:8091. `lfm start` in `~/Projects/liquidlfm3` also manages a public URL, so **ask the user before starting it**, or ask them to start it.
  - Then run `make bench-contention` (it reuses cached datasets in `bench/data`) followed by `make report`. Results go to a new `bench/results/<run-id>/` with a `contention` section. `bench/report` currently reads contention only from the latest matrix run, so the contention run must be that latest run, or `bench/report` must be taught to merge it.
- **Next step:** get the user's go-ahead for LFM3, then run `make bench-contention`. Make `bench/report` pick the latest full matrix run for the gates and the latest contention run for the qualifier (today "latest" would pick the contention-only run). Ideally also rerun `make bench` on a clean baseline at HEAD to clear the provisional qualifiers. That baseline needs the user to close the VM, Chrome and Slack, so ask them.
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phases 1–6.
    - Phase 1 (873c5ab): C engine core.
    - Phase 2 (95703fc): `cpu-neon` backend and parity suite.
    - Phase 3 (28e8812): Go layer.
    - Phase 4 (d26024a): Metal backend.
    - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - Phase 6 (harness f32a1bb, results c0ec3c7).
  - `make test`, `make sanitize`, `make tsan`, `make test-metal` and `make bench-real` all pass.
- **Phase 6 harness (`bench/matrix`):**
  - Targets: `make bench` (~47 min), `make bench-quick` (~30 s, sanity only) and `make bench-contention`.
  - Datasets are cached in the git-ignored `bench/data`, with a `manifest.json` and a vector SHA-256 re-verified from the generator.
- **Full run `bench/results/20261130T093828Z-f32a1bb`:**
  - **Correctness and memory:**
    - 0 errors; parity vs cpu-ref has 0 mismatches and 0 cross-namespace hits over 36 dataset×backend pairs (max score diff ≤ 2.2e-7).
    - Native peak 1548 MiB, within the 2 GiB budget. Process peak RSS 3.1 GiB, including Go-side ingest copies.
    - 1M×768 was skipped (3.01 GiB estimate exceeds the budget).
  - **Native p95, cpu vs metal (single namespace):**

    | dataset | cpu | metal | speedup |
    |---|---|---|---|
    | 4K×384 | 0.179 ms | 0.346 ms | 0.52× (CPU wins) |
    | 16K×384 | 0.62 ms | 0.63 ms | ≈1× |
    | 64K×384 | 2.37 ms | 1.63 ms | 1.45× |
    | 256K×384 | 9.8 ms | 6.0 ms | 1.63× |
    | 1M×384 | 42.3 ms | 23.2 ms | 1.82× |
    | 64K×768 | 4.4 ms | 2.8 ms | 1.57× |
    | 256K×768 | 17.5 ms | 10.4 ms | 1.68× |

    - Batch-16 reaches 2.09× at 64K×384 and 2.01× at 256K×384.
    - Metal time is dominated by sync (waiting for the GPU). Dispatch is about 0.01 ms, and the per-query GPU floor is about 0.2–0.25 ms.
    - `auto`: within ±3–7% of cpu below its threshold, and 20–43% faster than cpu above it.
  - **Service level, p95 (sequential client):**
    - 64K×768 cached-vector: cpu 4.99 ms vs metal 3.14 ms over HTTP (−37%); gRPC 4.73 vs 2.92 ms.
    - 64K×768 text query over HTTP (includes embedding): 15.5 vs 13.9 ms, so embedding dominates.
    - 256K×384 HTTP: 8.97 vs 5.79 ms.
  - **Append-to-searchable:** about 0.7 s at 64K×768 and 1.6–1.8 s at 256K×384, from the O(N) full rebuild. This is the main product weakness.
  - **Sustained, 10 min, 4 clients, 256K×384:** cpu 110 QPS at p95 59 ms; metal 190 QPS at p95 68 ms. Throughput is 1.73×, but not at matched p95. Calls are serialized by the engine mutex, so p95 here is mostly queueing.
  - **Cold open:** 11–13 s at 1M×384 (rebuild from SQLite).
  - **Caveat — not a clean baseline:** the notes record that a VM (~2 GB), Chrome and Slack were running, and 7 GB of swap was already in use. Swap went from 7007 to 7746 MiB across the run, with about +1.25 GB during the first 1M build (not cleanly attributable). Sustained runs had a swap delta ≤ 0.
  - The process footprint in "cold open" is process-global and includes Go heap that is reclaimed lazily. Use the native MiB column for engine memory.
- **Contention case: not run.**
  - It needs the LFM3 server on :8091. `lfm start` also manages a public URL, so ask the user before starting it.
  - Run `make bench-contention` once it is up. It skips with a recorded reason if the server is unreachable or memory is short.
- **Design facts to keep:**
  - Snapshot ranges per (namespace, conversation).
  - Metal wraps core buffers with no copy.
  - `auto` threshold is 16384, provisional. Per the data the crossover is about 16K–64K at 384 dims and about 8K–16K at 768 dims.
  - Use Makefile targets, not bare `go test`.
  - The user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
- **Phase 7 so far (65c2c37):**
  - `docs/gates.md` holds the PRD gates verbatim plus explicit evaluation rules.
  - `bench/report` behind `make report`: runs verify + sanitize + tsan, then writes `docs/decision.md` and `gates.json`.
  - `make verify` (CPU tests + Go + smoke + Metal) and `make verify-ci` (CPU-only) exist and pass.
  - Verdict: **ITERATE (provisional)**.
    - Practical gate fails only on "Metal ≥2× at a 64K+ workload": 1.46–1.82× at batch 1. Batch-16 reaches 2.09× but has about 13 samples per run, so rule 3 excludes it; the report shows this as a sensitivity note.
    - Correctness, product signal (cached-vector service p95 −35 to −40%) and quality all pass.
    - Provisional because the baseline was not clean and swap was in use, contention was not run, and 1M×768 was skipped.
- **Remaining (Phase 7):**
  - `README.md` with clean-checkout quickstart, example commands, env defaults table, local model setup (`scripts/embed-server.sh`), and the statements that deletion is not forensic erasure and namespaces are not authentication. Also cover build requirements (Apple Clang/CLT, Go 1.2x, `xxd`; no full Xcode, since the shader compiles at runtime), `make` targets, and proto regeneration (`make tools proto`).
  - A stronger `make doctor`: check go, cc, xxd, the Metal device via a tiny probe (e.g. `build/test/test_metal` or a dedicated probe), llama-server presence, the SQLite version and free disk.
  - Confirm the repo layout matches the PRD; there is no `tests/` Go dir, and C tests live in `tests/c`, which is fine.
  - Contention case: needs the user to start LFM3 (`lfm start` also manages a public URL; ask first). Its GOAL item stays open until measured.
- **Next step:** write `README.md` and harden `make doctor`. Then tick the Delivery items and Phase 7, re-run `make report`, and confirm the Verify block end to end.
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phases 1–6.
    - Phase 1 (873c5ab): C engine core.
    - Phase 2 (95703fc): `cpu-neon` backend and parity suite.
    - Phase 3 (28e8812): Go layer.
    - Phase 4 (d26024a): Metal backend.
    - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - Phase 6 (harness f32a1bb, results c0ec3c7).
  - `make test`, `make sanitize`, `make tsan`, `make test-metal` and `make bench-real` all pass.
- **Phase 6 harness (`bench/matrix`):**
  - Targets: `make bench` (~47 min), `make bench-quick` (~30 s, sanity only) and `make bench-contention`.
  - Datasets are cached in the git-ignored `bench/data`, with a `manifest.json` and a vector SHA-256 re-verified from the generator.
- **Full run `bench/results/20261130T093828Z-f32a1bb`:**
  - **Correctness and memory:**
    - 0 errors; parity vs cpu-ref has 0 mismatches and 0 cross-namespace hits over 36 dataset×backend pairs (max score diff ≤ 2.2e-7).
    - Native peak 1548 MiB, within the 2 GiB budget. Process peak RSS 3.1 GiB, including Go-side ingest copies.
    - 1M×768 was skipped (3.01 GiB estimate exceeds the budget).
  - **Native p95, cpu vs metal (single namespace):**

    | dataset | cpu | metal | speedup |
    |---|---|---|---|
    | 4K×384 | 0.179 ms | 0.346 ms | 0.52× (CPU wins) |
    | 16K×384 | 0.62 ms | 0.63 ms | ≈1× |
    | 64K×384 | 2.37 ms | 1.63 ms | 1.45× |
    | 256K×384 | 9.8 ms | 6.0 ms | 1.63× |
    | 1M×384 | 42.3 ms | 23.2 ms | 1.82× |
    | 64K×768 | 4.4 ms | 2.8 ms | 1.57× |
    | 256K×768 | 17.5 ms | 10.4 ms | 1.68× |

    - Batch-16 reaches 2.09× at 64K×384 and 2.01× at 256K×384.
    - Metal time is dominated by sync (waiting for the GPU). Dispatch is about 0.01 ms, and the per-query GPU floor is about 0.2–0.25 ms.
    - `auto`: within ±3–7% of cpu below its threshold, and 20–43% faster than cpu above it.
  - **Service level, p95 (sequential client):**
    - 64K×768 cached-vector: cpu 4.99 ms vs metal 3.14 ms over HTTP (−37%); gRPC 4.73 vs 2.92 ms.
    - 64K×768 text query over HTTP (includes embedding): 15.5 vs 13.9 ms, so embedding dominates.
    - 256K×384 HTTP: 8.97 vs 5.79 ms.
  - **Append-to-searchable:** about 0.7 s at 64K×768 and 1.6–1.8 s at 256K×384, from the O(N) full rebuild. This is the main product weakness.
  - **Sustained, 10 min, 4 clients, 256K×384:** cpu 110 QPS at p95 59 ms; metal 190 QPS at p95 68 ms. Throughput is 1.73×, but not at matched p95. Calls are serialized by the engine mutex, so p95 here is mostly queueing.
  - **Cold open:** 11–13 s at 1M×384 (rebuild from SQLite).
  - **Caveat — not a clean baseline:** the notes record that a VM (~2 GB), Chrome and Slack were running, and 7 GB of swap was already in use. Swap went from 7007 to 7746 MiB across the run, with about +1.25 GB during the first 1M build (not cleanly attributable). Sustained runs had a swap delta ≤ 0.
  - The process footprint in "cold open" is process-global and includes Go heap that is reclaimed lazily. Use the native MiB column for engine memory.
- **Contention case: not run.**
  - It needs the LFM3 server on :8091. `lfm start` also manages a public URL, so ask the user before starting it.
  - Run `make bench-contention` once it is up. It skips with a recorded reason if the server is unreachable or memory is short.
- **Design facts to keep:**
  - Snapshot ranges per (namespace, conversation).
  - Metal wraps core buffers with no copy.
  - `auto` threshold is 16384, provisional. Per the data the crossover is about 16K–64K at 384 dims and about 8K–16K at 768 dims.
  - Use Makefile targets, not bare `go test`.
  - The user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
- **Remaining (Phase 7):**
  - `make report`, generating `docs/decision.md` from the results JSON with the fixed gates. Expected verdict per the data: practical gate fails the "Metal ≥2× at p95 batch 1" part (1.45–1.82×; only batch-16 reaches about 2×); product signal passes the ≥20% p95 cached-vector HTTP improvement (−37%); quality passes. So likely ITERATE (isolated GPU win short of 2×, plus a dominant append/rebuild and embedding cost). Compute it mechanically and don't change the gates.
  - `README.md` with quickstart, env defaults, local model setup, deletion-is-not-erasure and namespace-is-not-auth.
  - `make verify` (deterministic tests + Metal smoke) and a CPU-only CI target.
  - A stronger `make doctor` (go, Metal device, xxd, llama-server presence).
  - The contention case if the user agrees.
- **Next step:** Phase 7, starting with `bench/report` (Go) behind `make report`. It reads the latest `bench/results/*` and the `*-real` results, evaluates each gate exactly as written in the PRD, and writes `docs/decision.md` with the numbers, verdict and limitations (dirty baseline, single-threaded CPU baseline, mutex-serialized engine, O(N) republish). Then the README and `make verify`.
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phase 1 (873c5ab): C engine core.
  - Phase 2 (95703fc): `cpu-neon` backend plus the parity suite.
  - Phase 4 (d26024a): Metal backend, `make test-metal`.
  - Phase 3 (28e8812): Go layer (bindings, proto, service, HTTP/gRPC, `memoryd`, `memoryctl`).
  - Phase 5 (72b0251, results daad653): real-mode evaluation.
    - `scripts/embed-server.sh` runs llama-server with nomic-embed-text-v1.5 Q8_0 (HF commit 0188c9b, sha256 3e2434…c3b7).
    - `internal/embed/llamacpp.go`: `/v1/embeddings` in bounded batches with task prefixes; the served file's SHA-256 must match `MEMORY_EMBED_REVISION`; `ChunkText` uses `/tokenize` counts.
    - `fixtures/real`: 96 events, 41 queries.
    - `bench/real` (`make bench-real`).
    - First run (`bench/results/20261130T093017Z-72b0251-real`): Recall@1 0.909, Recall@5/10 1.000, MRR 0.944 for both `cpu-neon` and `metal`, 0 cross-namespace hits, identical top-k on all 41 queries.
    - Full text search p50 ≈ 8.3 ms, almost all of it query embedding. Native search: `cpu-neon` 0.04 ms vs `metal` 0.21 ms at about 30 vectors per namespace.
    - Also verified live: `memoryd` with `MEMORY_EMBED_PROVIDER=llamacpp` does a text append and a text search over HTTP, with no request text in the logs.
  - `make test`, `make sanitize`, `make tsan` and `make test-metal` all pass.
- **Caveat:** the fixture is small (26–39 chunks per namespace), so Recall@10 says little and Recall@1/MRR matter more. The provider's Metal offload is recorded only as "available" via `llama-server --list-devices`, not verified.
- **Design facts to keep:**
  - The snapshot is sorted by (namespace, conversation, chunk_id), so every filter is a contiguous range `[lo,hi)`. Metal wraps the core's page-aligned buffers without copying.
  - `auto` uses metal for scans of at least `auto_gpu_min_rows` vectors (default 16384, provisional; env `MEMORY_AUTO_GPU_MIN_ROWS`) and the CPU below that.
  - Service rules: errors map through one `service.Kind` table; embedding runs before admission and before the transaction; `ctx` is checked before the native call.
  - Use the Makefile targets, not bare `go test`. Go relinks via `-ldflags -X nativeBuildID=<hash of libmemory.a>`.
  - Shell gotcha: the user's `CDPATH` is set, so scripts must use `CDPATH= cd --`.
  - The CPU backend is single-threaded. Whether to add a multi-threaded baseline is still open; decide in Phase 6 and label it in reports.
- **Known limitation:** every write does a full rebuild from SQLite, which is O(N). Bench ingest must use large batches (tens of thousands of events per `mem_append`), or an incremental merge needs adding.
- **Remaining:**
  - Phase 6: `make bench`, matrix plus sustained plus contention case.
  - Phase 7: `make report`, `docs/decision.md`, README, `make verify`, and a stronger `make doctor` (check go, the Metal device and the provider).
- **Next step:** Phase 6. Build `bench/native`, a Go or C harness with a seeded generator and fixture hashes, that:
  - ingests 4K–1M vectors at 384 and 768 dims in large batches
  - for each backend (cpu-ref, cpu-neon, metal) runs at least 3 runs × 200+ queries with warm-up and alternating backend order, k=10, batch 1 and 16 (labelled as repeated single calls), 1 and 10 namespaces, warm vs cold open, and appends of 1, 100 and 1000
  - records p50/p95/p99, QPS, RSS/footprint and native counters
  - adds service-level HTTP/gRPC cached-vector recall, a 10-minute sustained run and the LFM3 contention case
  - writes JSON/CSV plus a report to `bench/results/<run-id>/`
  - skips 1M×768 with a stated reason
## Progress

- [x] Phase 1 — C engine core: schema, migrations, append/delete/search, scalar backend, C tests
- [x] Phase 2 — Optimized CPU (NEON/Accelerate) backend + parity tests + sanitizers
- [x] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [x] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [x] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [x] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phase 1 (873c5ab): C engine core.
  - Phase 2 (95703fc): `cpu-neon` backend plus the parity suite.
  - Phase 4 (d26024a): Metal backend, `make test-metal`.
  - Phase 3 (28e8812): Go layer.
    - `bindings/go/memory` (cgo) and `proto/memory/v1` (generated code committed; `make tools proto` uses buf v1.75.0 with pinned plugins in `tools/bin`).
    - `internal/{config,service,httpapi,embed,lockfile}`, plus `cmd/memoryd` and `cmd/memoryctl`.
    - `make test` now runs the C tests, `go vet`, `go test` (also clean under `-race`, run manually) and `scripts/smoke.sh`. The smoke script runs the real binaries: HTTP, SIGTERM drain, CLI lock, loopback rejection, and no request text in logs.
  - Earlier verifications still hold: `make sanitize`, `make tsan` and `make test-metal` pass.
- **Design facts to keep:**
  - The snapshot is sorted by (namespace, conversation, chunk_id), so every filter is a contiguous range `[lo,hi)`. Metal wraps the core's page-aligned buffers without copying.
  - `auto` uses metal for scans of at least `auto_gpu_min_rows` vectors (default 16384, provisional; env `MEMORY_AUTO_GPU_MIN_ROWS`) and the CPU below that.
  - Service rules:
    - Errors map through one `service.Kind` table.
    - Embedding runs before admission and before the transaction.
    - `admit()` bounds in-flight calls and the queue.
    - `ctx` is checked before the native call.
  - Go env extras: `MEMORY_BACKUP_DIR` (enables the Backup RPC), `MEMORY_PROFILE_ID`, `MEMORY_MAX_BODY_BYTES`, `MEMORY_REQUEST_TIMEOUT`, `MEMORY_MAX_INFLIGHT`, `MEMORY_MAX_QUEUE`, `MEMORY_DRAIN_TIMEOUT`, `MEMORY_EMBED_BATCH`, `MEMORY_EMBED_TIMEOUT`.
  - A profile is created from `MEMORY_EMBED_DIM` (provider `none` means `precomputed/...`).
  - `embed.New` returns "not implemented" for `llamacpp` and `ollama` until Phase 5. The `embed.Embedder` interface has `Embed(kind)`, `Chunk(maxTokens)` and `Tokenizer()`.
  - `memoryctl` ingest JSONL lines are `memory.v1.EventRecord` (`{"namespace","profile_id","event":{...}}`).
  - Go relinks whenever `libmemory.a` changes, via `-ldflags -X nativeBuildID=<hash>`. Use the Makefile targets rather than bare `go test`.
  - The CPU backend is single-threaded. Whether to add a multi-threaded baseline is still open; decide before Phase 6.
- **Known limitation:** every write does a full rebuild from SQLite, which is O(N). Bulk bench ingest must use large `mem_append` batches, or an incremental merge needs adding before Phase 6.
- **Remaining:**
  - Phase 5: llama-server embedder, tokenizer chunking, labeled fixture, `make bench-real`.
  - Phase 6: bench matrix on the M2.
  - Phase 7: `make report`, `docs/decision.md`, README, `make verify`, `make doctor` (it exists but needs to check go/metal properly), `make bench`, `make bench-real`.
- **Next step:** Phase 5.
  - Write `scripts/embed-server.sh` (llama-server `--embeddings` on 127.0.0.1:8092 with nomic-embed-text-v1.5 GGUF via `-hf`; record the file SHA-256).
  - Implement `internal/embed` `llamacpp`: `/v1/embeddings` with `search_document:`/`search_query:` prefixes, and `/tokenize` with `with_pieces` to map tokens to byte offsets, then chunk at ≤256 tokens on UTF-8 boundaries.
  - Add `fixtures/real/` with authored conversations and at least 30 labeled queries, and a `bench/real` Go program that reports Recall@5/10, MRR and per-query results for cpu and metal.
