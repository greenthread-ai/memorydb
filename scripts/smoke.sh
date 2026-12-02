#!/bin/sh
# End-to-end smoke test of the real binaries: memoryd over HTTP, SIGTERM
# drain, memoryctl against the same database, insecure notice and the
# MEMORY_REQUIRE_SECURE gate.
set -eu
BIN=${BIN:-bin}
TMP=$(mktemp -d)
trap 'kill "$PID" 2>/dev/null || true; rm -rf "$TMP"' EXIT
export MEMORY_DB_PATH="$TMP/smoke.db" MEMORY_EMBED_DIM=4 MEMORY_HTTP_ADDR=127.0.0.1:0 MEMORY_GRPC_ADDR=127.0.0.1:0
export MEMORY_BACKEND=${MEMORY_BACKEND:-auto}

fail() { echo "smoke: FAIL: $*" >&2; cat "$TMP/log" >&2 2>/dev/null || true; exit 1; }

# With MEMORY_REQUIRE_SECURE, non-loopback listeners need auth+TLS.
if MEMORY_REQUIRE_SECURE=1 MEMORY_HTTP_ADDR=0.0.0.0:18080 "$BIN/memoryd" 2>"$TMP/err" >/dev/null; then fail "non-loopback accepted under MEMORY_REQUIRE_SECURE"; fi
grep -q non-loopback "$TMP/err" || fail "missing non-loopback message"

"$BIN/memoryd" 2>"$TMP/log" >"$TMP/out" &
PID=$!
i=0
while ! grep -q '"msg":"listening"' "$TMP/log"; do
  i=$((i+1)); [ $i -lt 100 ] || fail "memoryd did not start"; sleep 0.1
done
HTTP=$(sed -n 's/.*"msg":"listening","http":"\([^"]*\)".*/\1/p' "$TMP/log")
grep -q "INSECURE" "$TMP/out" || fail "missing insecure startup notice on stdout"
curl -sf "http://$HTTP/healthz" >/dev/null || fail healthz
curl -sf "http://$HTTP/readyz" >/dev/null || fail readyz
curl -sf -X POST "http://$HTTP/v1/events" -d '{"namespace":"ns","events":[{"event_id":"e1","conversation_id":"c","role":"user","text":"smoke test","created_at_ms":1,"chunks":[{"byte_start":0,"byte_end":5,"token_count":1,"vector":[1,0,0,0]}]}]}' >/dev/null || fail append
curl -sf -X POST "http://$HTTP/v1/search" -d '{"namespace":"ns","vector":{"values":[1,0,0,0]},"top_k":1}' | grep -q '"text":"smoke"' || fail search
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://$HTTP/v1/search" -d '{"namespace":"ns","vector":{"values":[1,0,0,0]},"top_k":0}')
[ "$code" = 400 ] || fail "want 400, got $code"
# memoryctl refuses while memoryd holds the database.
if "$BIN/memoryctl" stats 2>"$TMP/err" >/dev/null; then fail "memoryctl ran concurrently"; fi
grep -q "in use" "$TMP/err" || fail "missing lock message"
grep -q "smoke test" "$TMP/log" && fail "request text leaked into logs"

kill -TERM "$PID"
wait "$PID" || fail "memoryd exited non-zero after SIGTERM"
grep -q '"msg":"stopped"' "$TMP/log" || fail "no clean stop"
"$BIN/memoryctl" stats | grep -q '"events":"1"' || fail "data not durable after shutdown"
echo "smoke: ok (backend=$MEMORY_BACKEND)"
