# MemoryDB build. Public targets: doctor build test test-metal sanitize tsan proto tools bench bench-real verify verify-ci report clean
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

TESTS := test_core test_parity

.SECONDARY:

.PHONY: all build test test-metal sanitize tsan doctor clean go-build go-test smoke proto tools bench-real bench bench-quick bench-contention verify verify-ci report

GO      ?= go
GOPKG   := github.com/nickglynn/memorydb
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

# Real-mode quality evaluation: needs the local embedding provider
# (scripts/embed-server.sh start). Never silently skipped.
BENCH_REAL_BACKENDS ?= cpu,metal
bench-real: build/release/libmemory.a
	@scripts/embed-server.sh status >/dev/null || { echo "bench-real: embedding provider not running; start it with scripts/embed-server.sh start" >&2; exit 1; }
	$(GO) run -ldflags "$(GO_LDFLAGS)" ./bench/real -backends $(BENCH_REAL_BACKENDS)

# Deterministic benchmark matrix on this machine (long: ~45-60 min incl. two
# 10-minute sustained runs). Results: bench/results/<run-id>/. Pass extra
# flags via BENCH_ARGS (e.g. BENCH_ARGS='-notes "plugged in, 21C"').
BENCH_ARGS ?=
BENCH_LDFLAGS = $(GO_LDFLAGS) -X 'main.buildFlags=$(CC) $(CSTD) $(OPT_release)'
bench: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix $(BENCH_ARGS)

# Few-minute sanity run of the same harness (not for decisions).
bench-quick: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -sizes 4096,16384 -dims 384 -runs 1 -queries 40 \
	  -sustain 10s -service-datasets n16384-d384-ns1 -sustain-dataset n16384-d384-ns1 -out build/bench-quick $(BENCH_ARGS)

# Contention case: requires a separately started local LLM on 127.0.0.1:8091
# (e.g. `lfm start` in ~/Projects/liquidlfm3). Reuses cached datasets.
bench-contention: build/release/libmemory.a
	$(GO) run -ldflags "$(BENCH_LDFLAGS)" ./bench/matrix -sizes 65536,262144 -dims 384,768 -layouts 1 -backends cpu,metal \
	  -batches 1 -service=false -append=false -sustain 0 -parity-queries 0 -contention $(BENCH_ARGS)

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

# ASan + UBSan over all C tests (supported configuration for "no sanitizer errors").
sanitize: $(addprefix build/sanitize/,$(TESTS))
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_core
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_parity
ifeq ($(METAL),1)
	$(MAKE) build/sanitize/test_metal
	ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=print_stacktrace=1 \
	  ./build/sanitize/test_metal
endif

# ThreadSanitizer over the core tests (includes the concurrency test).
tsan: build/tsan/test_core
	TSAN_OPTIONS=halt_on_error=1 ./build/tsan/test_core

doctor:
	@echo "== toolchain"
	@$(CC) --version | head -1
	@command -v go >/dev/null && go version || echo "go: MISSING"
	@echo "== platform: $(UNAME_S) $$(uname -m)"
	@if [ "$(UNAME_S)" = "Darwin" ]; then \
	  sysctl -n machdep.cpu.brand_string; \
	  echo "memory: $$(( $$(sysctl -n hw.memsize) / 1073741824 )) GiB"; \
	  sw_vers -productVersion; \
	  xcrun -f metal >/dev/null 2>&1 && echo "metal compiler: present" || echo "metal compiler: absent (runtime shader compilation will be used)"; \
	  system_profiler SPDisplaysDataType 2>/dev/null | grep -E 'Chipset Model|Total Number of Cores|Metal' | sed 's/^ */  /'; \
	fi
	@echo "== sqlite: $$(head -1 third_party/sqlite/VERSION)"

clean:
	rm -rf build bin
