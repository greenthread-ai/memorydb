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
- [ ] The protobuf `memory.v1.MemoryService` defines Append, Search, DeleteEvent, Stats and Backup (local admin only), with a text/vector oneof and `top_k` limited to 1..100.
- [ ] HTTP serves `/v1/events`, `/v1/search`, `DELETE /v1/events/{id}`, `/v1/stats`, `/healthz` and `/readyz`. HTTP and gRPC share service methods.
- [ ] Errors map consistently across HTTP and gRPC: 400/INVALID_ARGUMENT, 409/ALREADY_EXISTS, 404/NOT_FOUND, 429/RESOURCE_EXHAUSTED, 503/UNAVAILABLE, 500/INTERNAL.
- [ ] `memoryctl ingest|search|delete|stats|backup` reads JSONL and writes JSON.
- [ ] `memoryd` drains on SIGTERM.

### Correctness gate
- [x] `make test` (CPU-only) and `make sanitize` (ASan/UBSan) pass.
- [x] `make test-metal` passes on the M2 and fails clearly when no Metal hardware is present.
- [x] Raw bytes and search results survive restart, delete and an interrupted transaction. Concurrent read/write tests pass.

### Real-data eval
- [ ] Real-mode provider: the Homebrew `llama-server` (llama.cpp 0.9.0 build 12110, Metal) runs as a separately started service with `--embeddings` on `127.0.0.1:8092`. It serves a dedicated small embedding GGUF, defaulting to `nomic-embed-text-v1.5` (768d), with `bge-small-en-v1.5` (384d) as an option. The model is never the LFM3 chat model.
  - `scripts/embed-server.sh start|stop|status` manages it. It downloads into `~/.cache/llama.cpp` via `-hf` and needs no root.
  - The GGUF filename, SHA-256 and llama.cpp build are recorded in each run.
- [ ] The embedding adapter (`MEMORY_EMBED_PROVIDER=llamacpp`) calls the OpenAI-compatible `POST /v1/embeddings`:
  - the dimension is verified
  - batches are bounded
  - task prefixes (`search_document:` / `search_query:`) are applied as the model card requires
  - token counts for 256-token chunking come from the server's `/tokenize` endpoint, which is the model's own tokenizer
  - if `/tokenize` is unavailable, real mode halts; word counts are never used
  - an Ollama `/api/embed` adapter is optional
- [ ] The contention run (bench case `contention`) uses `~/Projects/liquidlfm3` (`lfm start`, LFM3-Omni-2B on `127.0.0.1:8091`) as the "local model active" load. The model's memory use is noted, and the case is skipped with a reason if it would cause swapping.
- [ ] A checked-in synthetic conversation fixture has at least 30 labeled queries covering exact terms, paraphrase, multi-turn, changed preference, negative and namespace cases.
- [ ] `make bench-real` reports Recall@5, Recall@10, MRR and per-query results for CPU and Metal using identical embeddings.

### Benchmarks and decision
- [ ] `make bench` runs the following matrix on the M2:
  - 4K, 16K, 64K, 256K and 1M vectors, at 384 and 768 dimensions, k=10
  - batch sizes 1 and 16
  - 1 namespace and 10 namespaces
  - warm and cold
  - append batches of 1, 100 and 1000
  - a 10-minute sustained run
- [ ] Benchmark method:
  - at least 3 runs per case, at least 200 queries per case, alternating backend order
  - report p50/p95/p99, QPS, RSS/footprint, native allocation counters, DB size, startup, ingest throughput and error count
  - the 1M×768 case is skipped with a stated reason unless it is safe to run
- [ ] Results are saved to `bench/results/<run-id>/` as JSON/CSV plus a human-readable report. Each run records:
  - environment: macOS, cores, compiler and flags, Go version, SHA, power and thermal state
  - inputs: seed and dataset hashes
- [ ] `make report` writes `docs/decision.md`. It evaluates the practical, product-signal and quality gates as fixed in the PRD, records the actual numbers and gives a GO/ITERATE/PIVOT/NO-GO verdict (UNVALIDATED if M2 data is missing). Gates are never relaxed after the fact.

### Delivery
- [ ] The repo layout matches the PRD. Dependencies are pinned, `go.sum` and the generated protobuf files are committed, and `make doctor|build|test|test-metal|sanitize|proto|bench|bench-real|verify|report` all exist.
- [ ] The README has a clean-checkout quickstart, env defaults and local model setup. It also states that deletion is not forensic erasure and that namespaces are not authentication.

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
- [ ] Phase 3 — Go bindings, service layer, HTTP + gRPC, `memoryd`/`memoryctl`, config, graceful shutdown
- [x] Phase 4 — Metal backend, dispatch counters, `make test-metal`, CPU/Metal parity
- [ ] Phase 5 — llama-server embed provider script, `/v1/embeddings` + `/tokenize` adapter, labeled fixture, `make bench-real` quality metrics
- [ ] Phase 6 — Deterministic benchmark matrix + sustained run on M2, results saved
- [ ] Phase 7 — `make report`, `docs/decision.md` verdict, README/docs complete

### Notes (updated each iteration)

- **Done:**
  - Phase 1 (873c5ab): C engine core.
  - Phase 2 (95703fc): `cpu-neon` backend plus the parity suite.
  - Phase 4 (d26024a): Metal backend (`src/backends/metal/`).
    - The shader is compiled at runtime from `dot.metal`, embedded with `xxd`.
    - `make test-metal` passes on the Apple M2. It covers verified GPU dispatch counters, restart parity, republish after writes, auto routing, and cpu-ref vs metal/auto parity: max error 2.4e-7, 0 separated mismatches.
    - `make sanitize` (ASan/UBSan, including `test_metal`) and `make tsan` pass.
  - The no-hardware failure path of `test-metal` was checked by code review only: `test_metal` exits 1, and a `METAL=0` build makes the target fail. It cannot be run on this machine.
- **Design facts to keep:**
  - The snapshot is sorted by (namespace, conversation, chunk_id), so every filter is a contiguous range `[lo,hi)`. Backends write `scores[lo,hi)`.
  - The matrix and score buffers are page-aligned and sized to whole pages. Metal wraps them with `newBufferWithBytesNoCopy` (zero copy).
  - Backend slots: slot 0 is the primary backend, slot 1 is the CPU used by `auto` for scans smaller than `auto_gpu_min_rows`. That default of 16384 is provisional; calibrate it in Phase 6. `MEMORY_AUTO_GPU_MIN_ROWS` should become an env var in Go.
  - Linking requires `-framework Metal -framework Foundation` on Darwin. `METAL=0` gives a CPU-only build, but it shares the `build/` dir, so run `make clean` when switching.
  - Informational timing at about 2000 eligible vectors × 768: metal ≈ 470 µs/query, which is dominated by dispatch and sync, vs `cpu-neon` ≈ 110 µs. The crossover is untested.
  - The optimized CPU backend is single-threaded. Whether to add a multi-threaded CPU baseline is still open; decide before Phase 6.
- **Known limitation:** every write does a full rebuild from SQLite, which is O(N). Bulk bench ingest must use large `mem_append` batches, or an incremental in-memory merge needs adding before Phase 6.
- **Next step:** Phase 3, the Go layer:
  - `go.mod`, plus `bindings/go` (cgo wrapper that copies across the ABI and links `build/release/libmemory.a` with the Metal frameworks)
  - `proto/memory/v1/memory.proto` plus committed generated code (protoc is not installed; fetch a pinned protoc into `tools/` or use a Go-installed generator)
  - `internal/{config,service,httpapi}`
  - `cmd/memoryd` (gorilla/mux + gRPC on loopback, bounded queue, graceful drain) and `cmd/memoryctl`
  - Go tests for error mapping and the endpoints.
