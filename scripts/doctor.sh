#!/bin/sh
# make doctor: checks toolchains, the Metal device and optional services.
# FAIL = required for `make build test`; WARN = needed only for some targets.
set -u
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." >/dev/null && pwd -P)
cd "$ROOT" || exit 1
fails=0
ok()   { printf '  ok    %s\n' "$*"; }
warn() { printf '  WARN  %s\n' "$*"; }
fail() { printf '  FAIL  %s\n' "$*"; fails=$((fails+1)); }

echo "== toolchain"
if command -v cc >/dev/null 2>&1; then ok "cc: $(cc --version 2>/dev/null | head -1)"; else fail "cc not found (xcode-select --install)"; fi
if command -v go >/dev/null 2>&1; then
  want=$(sed -n 's/^go \([0-9.]*\)$/\1/p' go.mod)
  have=$(go env GOVERSION | sed 's/^go//')
  if [ "$(printf '%s\n%s\n' "$want" "$have" | sort -V | head -1)" = "$want" ]; then ok "go $have (go.mod requires >= $want)"
  else fail "go $have is older than go.mod's $want"; fi
else fail "go not found (https://go.dev/dl/)"; fi
for t in make ar xxd shasum curl; do
  if command -v "$t" >/dev/null 2>&1; then ok "$t"; else fail "$t not found"; fi
done
[ -f third_party/sqlite/sqlite3.c ] && ok "sqlite: $(head -1 third_party/sqlite/VERSION) (vendored)" || fail "third_party/sqlite/sqlite3.c missing"
[ -f go.sum ] && ok "go.sum present (pinned Go dependencies)" || fail "go.sum missing"

echo "== platform"
os=$(uname -s)
ok "$os $(uname -m)"
if [ "$os" = Darwin ]; then
  ok "macOS $(sw_vers -productVersion), $(sysctl -n machdep.cpu.brand_string), $(( $(sysctl -n hw.memsize) / 1073741824 )) GiB, $(sysctl -n hw.perflevel0.physicalcpu)P+$(sysctl -n hw.perflevel1.physicalcpu 2>/dev/null || echo 0)E cores"
  # Metal device probe: compiled and run here; the engine compiles its shader
  # at runtime, so the offline `metal` compiler (full Xcode) is not needed.
  probe="$ROOT/build/doctor/metal_probe"
  mkdir -p "$ROOT/build/doctor"
  if printf '%s\n' '#import <Metal/Metal.h>' '#include <stdio.h>' \
      'int main(void){ @autoreleasepool { id<MTLDevice> d = MTLCreateSystemDefaultDevice();' \
      ' if (!d) { puts("none"); return 1; } printf("%s (unified memory %d, max buffer %lu MiB)\n", d.name.UTF8String, d.hasUnifiedMemory, (unsigned long)(d.maxBufferLength >> 20)); return 0; } }' \
      | cc -x objective-c -fobjc-arc -framework Metal -framework Foundation -o "$probe" - 2>/dev/null; then
    if dev=$("$probe"); then ok "Metal device: $dev"; else fail "no Metal device (make test-metal will fail; use make verify-ci)"; fi
  else
    fail "cannot compile a Metal probe (Xcode Command Line Tools / Metal framework missing)"
  fi
  if xcrun -f metal >/dev/null 2>&1; then ok "offline metal compiler present (not required)"; else ok "offline metal compiler absent (not required: runtime shader compilation)"; fi
  gpu=$(system_profiler SPDisplaysDataType 2>/dev/null | sed -n 's/.*Total Number of Cores: *//p' | head -1)
  [ -n "$gpu" ] && ok "GPU cores: $gpu"
  ok "power: $(pmset -g batt | head -1 | sed "s/Now drawing from //;s/'//g")"
  swap=$(sysctl -n vm.swapusage | sed 's/.*used = \([0-9.]*M\).*/\1/')
  ok "swap used: $swap (benchmarks record this; a clean baseline has little swap and no competing apps)"
else
  warn "not macOS: Metal backend is not built (METAL=0); CPU backends and make verify-ci only"
fi
free=$(df -k . | awk 'NR==2 {print int($4/1048576)}')
if [ "$free" -ge 8 ]; then ok "free disk: ${free} GiB (make bench caches ~6 GiB of datasets in bench/data)"
else warn "free disk: ${free} GiB (< 8 GiB; make bench may not fit)"; fi

echo "== optional (real-mode evaluation, contention, proto)"
if command -v llama-server >/dev/null 2>&1; then ok "llama-server: $(llama-server --version 2>&1 | grep -m1 version)"
else warn "llama-server not found (brew install llama.cpp) — needed for make bench-real"; fi
if scripts/embed-server.sh status >/dev/null 2>&1; then ok "embedding server running on 127.0.0.1:8092"
else warn "embedding server not running (scripts/embed-server.sh start) — needed for make bench-real"; fi
if curl -sf -m 2 http://127.0.0.1:8091/health >/dev/null 2>&1; then ok "local LLM on 127.0.0.1:8091 (make bench-contention)"
else warn "no local LLM on 127.0.0.1:8091 — needed only for make bench-contention"; fi
if [ -x tools/bin/buf ]; then ok "proto tools installed (tools/bin)"; else ok "proto tools not installed (only for make proto; generated code is committed)"; fi

echo
if [ "$fails" -gt 0 ]; then echo "doctor: $fails required check(s) failed"; exit 1; fi
echo "doctor: OK"
