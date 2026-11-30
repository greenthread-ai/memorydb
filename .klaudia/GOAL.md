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
- [x] The contention run (bench case `contention`) uses the LFM3-Omni-2B model from `~/Projects/liquidlfm3` on `127.0.0.1:8091` as the "local model active" load. The model's memory use is noted, and the case is skipped with a reason if it would cause swapping. (Final run used `lfm` itself, with the user's approval: `LFM_UPSTREAM_PORT=8093 lfm start` and `CONTENTION_KEY_FILE`. `scripts/contention-llm.sh` is a loopback-only alternative.)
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

### Evidence and notes

- **Engine and backends:**
  - `include/memory.h`; `src/core/*`; `src/backends/{cpu,metal}`.
  - Tests: `tests/c/test_core.c` (1792 checks: validation, replay, atomicity, publish failure, delete/restart, fork-crash interrupted transaction, budget, corruption, backup, concurrency); `tests/c/test_parity.c`; `tests/c/test_metal.c` (hardware check and GPU dispatch counters).
  - Commits: 873c5ab, 95703fc, d26024a.
- **Service and CLI (28e8812):**
  - `proto/memory/v1` (generated code committed), `internal/{service,httpapi,config,lockfile}`, `cmd/{memoryd,memoryctl}`.
  - Tests: Go tests for HTTP/gRPC error mapping and the daemon lifecycle; `scripts/smoke.sh` covers SIGTERM drain, the CLI lock, loopback rejection and no request text in logs.
- **Real mode:**
  - `scripts/embed-server.sh`: `EMBED_MODEL=nomic` (768d, :8092, default) or `bge-small` (384d, :8094, CLS pooling, added in 86848f4). Each GGUF is pinned to an HF commit and verified by SHA-256.
  - Adapters: `internal/embed/llamacpp.go` (`/v1/embeddings` + `/tokenize`) and `internal/embed/ollama.go` with a pinned Go WordPiece tokenizer (ea4ffd7), which is exact against llama.cpp IDs and Ollama counts on 411 texts.
  - `fixtures/real`: 96 events, 41 queries.
  - `make bench-real [PROVIDER=ollama | EMBED_MODEL=bge-small]`.
  - Results:

    | provider and model | Recall@1 | Recall@10 | MRR |
    |---|---|---|---|
    | llama.cpp nomic | 0.909 | 1.000 | 0.944 |
    | Ollama nomic | 0.909 | 1.000 | 0.944 |
    | llama.cpp bge-small | 0.818 | 1.000 | 0.894 |

    - Every provider and model gives identical results on CPU and Metal, with 0 cross-namespace hits.
- **Benchmarks:**
  - `bench/matrix` (`make bench`, `bench-quick`, `bench-contention`).
  - Three full matrix runs of the same engine code: f32a1bb (dirty machine), 0e663e0 and d3dd439 (final Verify).
    - All three have 0 errors, swap flat, and 1M×768 skipped by budget.
    - Metal per-query p95 at 64K+: 1.2–1.8×; CPU wins at 4K.
    - Sustained in the final run: cpu 105 vs metal 178 QPS.
  - Contention via `lfm` (`20261130T114815Z-d90304d`): p95 roughly doubles under load, and Metal's edge mostly vanishes at 256K.
- **Decision:**
  - `docs/gates.md` (fixed, plus rule 11) → `make report` → `docs/decision.md`: **ITERATE (provisional)**.
  - Correctness, product signal, quality and on-M2 pass. Practical fails only on Metal ≥2×.
  - Rule 11 (reproducibility):
    - **Why it was added:** the final run's lone 2.55× case (1M×384 ns10) was driven by CPU p95 tail spikes and measured 1.55× and 1.57× in the earlier runs.
    - **What it does:** it implements the PRD's own "pass with reproducible data" clause, which the report had not checked.
    - **How it is recorded:** the reason it was added is written in `docs/gates.md`, and `docs/decision.md` shows the single-run pass as a sensitivity.
- **Verify block:** passed end to end at HEAD d3dd439 (`build/verify-final.log`: doctor, build, test, sanitize, test-metal, verify, embed server, bench, bench-real, report). `make report` was re-run at fdcff54 and passes (verify + sanitize + tsan).
- **Housekeeping:**
  - The user chose to keep the lfm contention results; a hosted DeepSeek endpoint was considered and declined.
  - Ollama is installed but not running.
  - All embedding servers are stopped after runs.
- **Next step (beyond V0):** the single optimization cycle the gates allow. In order: a native batched Metal kernel, lower-latency GPU completion, then incremental snapshot publication. Then rerun `make bench` + `make report`.
