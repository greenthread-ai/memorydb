# MemoryDB build. Public targets: doctor build test test-metal sanitize tsan proto tools bench bench-real verify verify-ci report sdk-test demo-agents bench-agents demo-mcp bench-longmem clean
# (later phases add: test-metal proto bench bench-real verify report)

CC      ?= cc
AR      ?= ar
UNAME_S := $(shell uname -s)

WARN    := -Wall -Wextra -Wpedantic -Wshadow -Wstrict-prototypes -Wvla -Wformat=2 -Werror
INCS    := -Iinclude -Ithird_party/sqlite -Isrc/core
CSTD    := -std=c17

# Pinned SQLite compile options (see third_party/sqlite/VERSION).
SQLITE_DEFS := -DSQLITE_DQS=0 -DSQLITE_THREADSAFE=1 -DSQLITE_DEFAULT_FOREIGN_KEYS=1 \
  -DSQLITE_DEFAULT_SYNCHRONOUS=2 -DSQLITE_DEFAULT_WAL_SYNCHRONOUS=2 \
  -DSQLITE_OMIT_LOAD_EXTENSION -DSQLITE_OMIT_DEPRECATED -DSQLITE_DEFAULT_MEMSTATUS=0 \
  -DSQLITE_LIKE_DOESNT_MATCH_BLOBS -DSQLITE_ENABLE_FTS5

CORE_SRCS := src/core/util.c src/core/schema.c src/core/snapshot.c src/core/topk.c \
             src/core/engine.c src/backends/cpu/cpu_ref.c src/backends/cpu/cpu_opt.c

# Variants: release (no test hooks), test (hooks), sanitize (hooks + ASan/UBSan).
OPT_release  := -O2 -g -DNDEBUG
OPT_test     := -O2 -g -DMEM_ENABLE_TEST_HOOKS
OPT_sanitize := -O1 -g -fno-omit-frame-pointer -fsanitize=address,undefined \
                -fno-sanitize-recover=undefined -DMEM_ENABLE_TEST_HOOKS
LDS_sanitize := -fsanitize=address,undefined
OPT_tsan     := -O1 -g -fno-omit-frame-pointer -fsanitize=thread -DMEM_ENABLE_TEST_HOOKS
LDS_tsan     := -fsanitize=thread

LIBS := -lpthread -lm

# Metal backend: on by default on macOS; METAL=0 builds CPU-only.
ifeq ($(UNAME_S),Darwin)
METAL ?= 1
else
METAL := 0
endif
ifeq ($(METAL),1)
CORE_SRCS += src/backends/metal/metal_backend.m
DEFS      += -DMEM_HAVE_METAL
LIBS      += -framework Metal -framework Foundation
endif
GEN_DIR := build/gen
INCS    += -I$(GEN_DIR)

# Shader source embedded at build time; compiled at runtime by Metal.
$(GEN_DIR)/dot_metal_src.h: src/backends/metal/dot.metal
	@mkdir -p $(GEN_DIR)
	xxd -i -n mem_dot_metal $< | sed 's/^unsigned/static const unsigned/' > $@

define VARIANT
build/$(1)/obj/%.o: %.c include/memory.h src/core/internal.h src/backends/backend.h
	@mkdir -p $$(dir $$@)
	$$(CC) $$(CSTD) $$(WARN) $$(INCS) $$(DEFS) $$(OPT_$(1)) -c $$< -o $$@

build/$(1)/obj/%.o: %.m include/memory.h src/backends/backend.h $(GEN_DIR)/dot_metal_src.h
	@mkdir -p $$(dir $$@)
	$$(CC) -fobjc-arc $$(WARN) $$(INCS) $$(DEFS) $$(OPT_$(1)) -c $$< -o $$@

build/$(1)/obj/third_party/sqlite/sqlite3.o: third_party/sqlite/sqlite3.c
	@mkdir -p $$(dir $$@)
	$$(CC) $$(OPT_$(1)) $$(SQLITE_DEFS) -w -c $$< -o $$@

build/$(1)/libmemory.a: $$(patsubst %.m,build/$(1)/obj/%.o,$$(patsubst %.c,build/$(1)/obj/%.o,$$(CORE_SRCS))) build/$(1)/obj/third_party/sqlite/sqlite3.o
	@rm -f $$@
	$$(AR) rcs $$@ $$^

build/$(1)/test_%: build/$(1)/obj/tests/c/test_%.o build/$(1)/libmemory.a
	$$(CC) $$(OPT_$(1)) $$(LDS_$(1)) $$^ $$(LIBS) -o $$@
endef

$(eval $(call VARIANT,release))
$(eval $(call VARIANT,test))
$(eval $(call VARIANT,sanitize))
$(eval $(call VARIANT,tsan))

TESTS := test_core test_parity test_delta test_concurrency test_lexical test_supersede test_hygiene

.SECONDARY:

.PHONY: all build test test-metal sanitize tsan doctor clean go-build go-test smoke proto tools bench-real bench bench-large bench-quick bench-contention verify verify-ci report sdk-test demo-agents bench-agents demo-mcp bench-longmem

GO      ?= go
# Go's build cache does not track C headers outside a package directory, so a
# change to include/memory.h would leave the cgo binding compiled against the
# old struct layouts. CGO_CFLAGS is part of the cache key: hashing the header
# into it forces a recompile whenever the ABI changes.
MEM_HEADER_HASH := $(shell shasum -a 256 include/memory.h | cut -c1-16)
export CGO_CFLAGS := -O2 -g -DMEM_HEADER_HASH=$(MEM_HEADER_HASH)
GOPKG   := github.com/greenthread-ai/memorydb
TOOLS   := $(CURDIR)/tools/bin
# Pinned code-generation tools (installed into tools/bin by `make tools`).
BUF_VERSION                := v1.75.0
PROTOC_GEN_GO_VERSION      := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
# Forces a relink of Go binaries/tests whenever libmemory.a changes.
GO_LDFLAGS = -X $(GOPKG)/bindings/go/memory.nativeBuildID=$$(shasum -a 256 build/release/libmemory.a | cut -c1-16)

all: build

build: build/release/libmemory.a go-build

go-build: build/release/libmemory.a
	@mkdir -p bin
	$(GO) build -ldflags "$(GO_LDFLAGS)" -o bin/ ./cmd/...

go-test: build/release/libmemory.a
	$(GO) vet ./...
	$(GO) test -count=1 -ldflags "$(GO_LDFLAGS)" ./...

tools:
	GOBIN=$(TOOLS) GOFLAGS= $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN=$(TOOLS) GOFLAGS= $(GO) install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)
	GOBIN=$(TOOLS) GOFLAGS= $(GO) install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)

# Optional Python SDK (stdlib only) against a real memoryd. Needs python3 >= 3.10;
# not part of `make test`, which never requires Python.
PYTHON ?= python3
sdk-test: go-build
	@command -v $(PYTHON) >/dev/null 2>&1 || { echo "sdk-test: $(PYTHON) not found (Python >= 3.10 required for the optional SDK)" >&2; exit 1; }
	@$(PYTHON) -c 'import sys; sys.exit(0 if sys.version_info >= (3, 10) else 1)' || { echo "sdk-test: Python >= 3.10 required, found $$($(PYTHON) --version 2>&1)" >&2; exit 1; }
	cd sdk/python && MEMORYD=$(CURDIR)/bin/memoryd $(PYTHON) -W error::ResourceWarning -m unittest discover -s tests -v

# Multi-agent shared-memory demo (Python SDK): N agent processes share one memoryd.
AGENTS ?= 8
DEMO_BACKEND ?= auto
demo-agents: go-build
	@command -v $(PYTHON) >/dev/null 2>&1 || { echo "demo-agents: $(PYTHON) not found (Python >= 3.10 required)" >&2; exit 1; }
	MEMORYD=$(CURDIR)/bin/memoryd $(PYTHON) examples/agents/demo.py --agents $(AGENTS) --backend $(DEMO_BACKEND)

# Multi-agent benchmark (Python SDK): 1/4/8/16 agent processes, 80/20 recall/remember,
# cross-process write-to-recall latency, on seeded corpora built by bench/matrix.
AGENT_SIZES ?= 4096,65536,262144
AGENT_LEVELS ?= 1,4,8,16
AGENT_BACKENDS ?= cpu,metal,auto
AGENT_ARGS ?=
bench-agents: go-build
	@command -v $(PYTHON) >/dev/null 2>&1 || { echo "bench-agents: $(PYTHON) not found (Python >= 3.10 required)" >&2; exit 1; }
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -build-only -sizes $(AGENT_SIZES) -dims 384 -layouts 1
	MEMORYD=$(CURDIR)/bin/memoryd $(PYTHON) bench/agents/bench.py --sizes $(AGENT_SIZES) --agents $(AGENT_LEVELS) \
	  --backends $(AGENT_BACKENDS) $(AGENT_ARGS)

# Live MCP demo: two headless klaudia agents share memory through memoryd's /mcp
# (needs klaudia + model credentials + llama-server). See docs/mcp-demo.md.
demo-mcp: go-build
	scripts/mcp-klaudia-demo.sh

# Public long-memory evaluation (LongMemEval cleaned S, fixed design in GOAL.md
# Phase 4): needs scripts/embed-server.sh and scripts/rerank-server.sh running.
bench-longmem: build/release/libmemory.a
	$(GO) run -ldflags "$(GO_LDFLAGS)" ./bench/longmem

# Real-mode quality evaluation: needs the local embedding provider
# (scripts/embed-server.sh start). Never silently skipped.
# PROVIDER=llamacpp (default; scripts/embed-server.sh start) or
# PROVIDER=ollama (ollama serve + ollama pull nomic-embed-text).
BENCH_REAL_BACKENDS ?= cpu,metal
PROVIDER ?= llamacpp
# EMBED_MODEL=nomic (default, 768d, :8092) or bge-small (384d, :8094); llamacpp only.
EMBED_MODEL ?= nomic
bench-real: build/release/libmemory.a
ifeq ($(PROVIDER),ollama)
	@curl -sf -m 3 http://127.0.0.1:11434/api/version >/dev/null || { echo "bench-real: Ollama not reachable on 127.0.0.1:11434 (ollama serve)" >&2; exit 1; }
else
	@EMBED_MODEL=$(EMBED_MODEL) scripts/embed-server.sh status >/dev/null || { echo "bench-real: embedding provider not running; start it with EMBED_MODEL=$(EMBED_MODEL) scripts/embed-server.sh start" >&2; exit 1; }
endif
	$(GO) run -ldflags "$(GO_LDFLAGS)" ./bench/real -provider $(PROVIDER) -model $(EMBED_MODEL) -backends $(BENCH_REAL_BACKENDS)

# Deterministic benchmark matrix on this machine (long: ~45-60 min incl. two
# 10-minute sustained runs). Results: bench/results/<run-id>/. Pass extra
# flags via BENCH_ARGS (e.g. BENCH_ARGS='-notes "plugged in, 21C"').
BENCH_ARGS ?=
BENCH_LDFLAGS = $(GO_LDFLAGS) -X 'main.buildFlags=$(CC) $(CSTD) $(OPT_release)'
bench: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix $(BENCH_ARGS)

# Opt-in large synthetic tier for Metal's best case: 1M/2M vectors at 384/768 dims,
# batch 1, native budget up to 6 GiB. Available-memory guards stay on: cases that
# do not fit (2M x 768 = 6.4 GB) are skipped with a reason, never pushed into swap.
# Needs a clean machine (~5+ GiB available). Results: bench/results/<run-id>-large/.
LARGE_BUDGET_MIB ?= 6144
bench-large: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -sizes 1048576,2097152 -dims 384,768 -layouts 1 \
	  -backends cpu,metal,auto -batches 1 -budget-mib $(LARGE_BUDGET_MIB) -service=false -append=false -sustain 0 \
	  -concurrency-datasets "" -parity-queries 10 -run-suffix -large $(BENCH_ARGS)

# Few-minute sanity run of the same harness (not for decisions).
bench-quick: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -sizes 4096,16384 -dims 384 -runs 1 -queries 40 \
	  -sustain 10s -service-datasets n16384-d384-ns1 -sustain-dataset n16384-d384-ns1 -out build/bench-quick $(BENCH_ARGS)

# Contention case: requires a separately started local LLM on 127.0.0.1:8091
# (scripts/contention-llm.sh start: LFM3 via llama-server, loopback only; or
# `LFM_UPSTREAM_PORT=8093 lfm start` with CONTENTION_KEY_FILE=~/Projects/liquidlfm3/.api-keys).
# Measures the same datasets idle, then while the LLM generates. Reuses cached datasets.
bench-contention: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -sizes 65536,262144 -dims 384,768 -layouts 1 -backends cpu,metal \
	  -batches 1 -service=false -append=false -sustain 0 -parity-queries 0 -contention \
	  $(if $(CONTENTION_KEY_FILE),-contention-key-file $(CONTENTION_KEY_FILE)) $(BENCH_ARGS)

# Deterministic verification on the target: all CPU tests + Go + smoke, then
# the explicit Metal smoke/parity (fails clearly without Metal hardware).
verify: test test-metal
	@echo "verify: OK (CPU tests, Go, smoke, Metal)"

# CPU-only CI target (no Metal hardware required to pass).
verify-ci: test
	@echo "verify-ci: OK (CPU-only)"

# Evaluates docs/gates.md against the latest bench/results and writes
# docs/decision.md. Runs verify, sanitize and tsan first; make stops on any
# failure, so reaching the report step means they passed.
report: verify sanitize tsan
	$(GO) run ./bench/report -verified verify,sanitize,tsan

# Regenerates proto/memory/v1/*.pb.go (committed). Needs network once for tools.
proto: tools
	$(TOOLS)/buf lint
	PATH=$(TOOLS):$$PATH $(TOOLS)/buf generate

test: $(addprefix build/test/,$(TESTS)) go-test smoke
	./build/test/test_core
	./build/test/test_parity
	./build/test/test_delta
	./build/test/test_concurrency
	./build/test/test_lexical
	./build/test/test_supersede
	./build/test/test_hygiene

# Real binaries: HTTP round trip, SIGTERM drain, CLI lock, loopback enforcement.
smoke: go-build
	MEMORY_BACKEND=cpu ./scripts/smoke.sh

# Requires Metal hardware; fails clearly (never silently passes) without it.
test-metal: build/test/test_metal build/test/test_parity
ifneq ($(METAL),1)
	@echo "test-metal: this build has no Metal backend (METAL=$(METAL)); failing" >&2; exit 1
endif
	./build/test/test_metal
	MEM_TEST_BACKENDS=metal,auto ./build/test/test_parity
	MEM_TEST_BACKENDS=metal,auto ./build/test/test_concurrency

# ASan + UBSan over all C tests (supported configuration for "no sanitizer errors").
sanitize: $(addprefix build/sanitize/,$(TESTS))
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_core
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_parity
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_delta
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  MEM_TEST_BACKENDS=cpu,cpu-ref ./build/sanitize/test_concurrency
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_lexical
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_supersede
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_hygiene
ifeq ($(METAL),1)
	$(MAKE) build/sanitize/test_metal
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_metal
endif

# ThreadSanitizer over the core tests and the reader/writer/compaction
# stress test (CPU backends; the Metal framework is not TSan-instrumented).
tsan: build/tsan/test_core build/tsan/test_concurrency build/tsan/test_supersede build/tsan/test_hygiene
	TSAN_OPTIONS=halt_on_error=1 ./build/tsan/test_core
	TSAN_OPTIONS=halt_on_error=1 MEM_TEST_BACKENDS=cpu,cpu-ref ./build/tsan/test_concurrency
	TSAN_OPTIONS=halt_on_error=1 ./build/tsan/test_supersede
	TSAN_OPTIONS=halt_on_error=1 ./build/tsan/test_hygiene

doctor:
	@./scripts/doctor.sh

clean:
	rm -rf build bin
