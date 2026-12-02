#!/bin/sh
# Live multi-agent test of memoryd's MCP endpoint with two headless klaudia
# runs (alice, bob) sharing memory through one memoryd with real embeddings.
#
#   scripts/mcp-klaudia-demo.sh          (or: make demo-mcp)
#
# Needs: klaudia on PATH with working model credentials, llama-server
# (scripts/embed-server.sh starts it if not running), and `make build`.
# Uses scratch projects under .run/mcp-demo/. Running klaudia headless with
# --allow-host-changes approves the scratch projects' MCP server and records
# that in ~/.klaudia/mcp-approvals.json (klaudia's own state).
# Optional: KLAUDIA_MODEL=sonnet|opus|haiku|<id>, KEEP=1 keeps the work dir.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." >/dev/null && pwd -P)
cd "$ROOT"
WORK="$ROOT/.run/mcp-demo"
PID=""
STARTED_EMBED=0

fail() { echo "mcp-demo: FAIL: $*" >&2; exit 1; }
cleanup() {
  [ -n "$PID" ] && kill -TERM "$PID" 2>/dev/null && wait "$PID" 2>/dev/null || true
  [ "$STARTED_EMBED" = 1 ] && scripts/embed-server.sh stop >/dev/null 2>&1 || true
  [ "${KEEP:-0}" = 1 ] || rm -rf "$WORK/db"
}
trap cleanup EXIT

command -v klaudia >/dev/null || fail "klaudia not on PATH"
[ -x bin/memoryd ] || fail "bin/memoryd missing (make build)"
if ! scripts/embed-server.sh status >/dev/null 2>&1; then
  scripts/embed-server.sh start >/dev/null || fail "could not start the embedding server"
  STARTED_EMBED=1
fi

rm -rf "$WORK"
mkdir -p "$WORK/db" "$WORK/alice" "$WORK/bob"
RUN=$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')
CODENAME="BLUE-HERON-$RUN"
PIN="PIN-$(od -An -N3 -tu4 /dev/urandom | tr -d ' ')"

# memoryd with real-text mode (embedding provider settings from embed-server.sh).
# shellcheck disable=SC2046
export $(scripts/embed-server.sh env | sed 's/^export //')
MEMORY_DB_PATH="$WORK/db/memory.db" MEMORY_HTTP_ADDR=127.0.0.1:0 MEMORY_GRPC_ADDR=127.0.0.1:0 \
  MEMORY_MCP=on MEMORY_MCP_TEAM=team bin/memoryd 2>"$WORK/memoryd.log" &
PID=$!
i=0
until grep -q '"msg":"listening"' "$WORK/memoryd.log" 2>/dev/null; do
  i=$((i+1)); [ $i -lt 300 ] || fail "memoryd did not start: $(tail -3 "$WORK/memoryd.log")"; sleep 0.1
done
HTTP=$(sed -n 's/.*"msg":"listening","http":"\([^"]*\)".*/\1/p' "$WORK/memoryd.log")
echo "mcp-demo: memoryd at http://$HTTP (MCP at /mcp), run $RUN"

for agent in alice bob; do
  cat >"$WORK/$agent/.mcp.json" <<EOF
{ "mcpServers": {
  "memory": { "type": "http", "url": "http://$HTTP/mcp", "headers": { "X-Memory-Agent": "$agent" } }
} }
EOF
done

klaudia_run() { # dir, prompt, out
  ( cd "$1" && klaudia -p "$2" --allow-host-changes --output-format stream-json --verbose --max-turns 8 \
      ${KLAUDIA_MODEL:+--model "$KLAUDIA_MODEL"} ) >"$3" 2>"$3.err" || fail "klaudia run in $1 exited $? ($(tail -3 "$3.err"))"
}

echo "mcp-demo: alice remembers a team fact and a private fact..."
klaudia_run "$WORK/alice" "You have a shared-memory MCP server called memory. Use its remember tool twice:
1) scope team, text: \"Team decision: the release codename for Q1 is $CODENAME.\"
2) scope private, text: \"Alice's personal note: my locker code is $PIN.\"
Then reply with the single word DONE." "$WORK/alice.jsonl"

echo "mcp-demo: bob (a separate klaudia process) recalls..."
klaudia_run "$WORK/bob" "You have a shared-memory MCP server called memory. Use its recall tool (scope all) to find
(a) the Q1 release codename and (b) any locker code. Answer on one line exactly as:
CODENAME=<value or NONE> LOCKER=<value or NONE>" "$WORK/bob.jsonl"

# ---- checks ----
pass=1
check() { if eval "$2"; then echo "  PASS  $1"; else echo "  FAIL  $1"; pass=0; fi; }
check "alice called remember twice" "[ \$(grep -o 'mcp__memory__remember' '$WORK/alice.jsonl' | wc -l) -ge 2 ]"
check "team fact stored in namespace team/team (HTTP API)" \
  "curl -sf -X POST http://$HTTP/v1/search -d '{\"namespace\":\"team/team\",\"text\":\"release codename\",\"top_k\":3}' | grep -q '$CODENAME'"
check "private fact stored in agent/alice only" \
  "curl -sf -X POST http://$HTTP/v1/search -d '{\"namespace\":\"agent/alice\",\"text\":\"locker code\",\"top_k\":3}' | grep -q '$PIN' && \
   ! curl -sf -X POST http://$HTTP/v1/search -d '{\"namespace\":\"team/team\",\"text\":\"locker code\",\"top_k\":10}' | grep -q '$PIN'"
check "bob called recall" "grep -q 'mcp__memory__recall' '$WORK/bob.jsonl'"
check "bob's recall returned alice's team fact (author=alice)" "grep -q '$CODENAME' '$WORK/bob.jsonl' && grep -q 'author=alice' '$WORK/bob.jsonl'"
check "alice's private fact never reached bob" "! grep -q '$PIN' '$WORK/bob.jsonl'"
ANSWER=$(grep '"type":"result"' "$WORK/bob.jsonl" | tail -1 | sed -n 's/.*"result":"\([^"]*\)".*/\1/p')
echo "  bob answered: ${ANSWER:-<no result line>}"
check "bob's answer has the codename and no locker code" "echo \"\$ANSWER\" | grep -q '$CODENAME' && ! echo \"\$ANSWER\" | grep -q '$PIN'"
grep -q -e "$CODENAME" -e "$PIN" "$WORK/memoryd.log" && { echo "  FAIL  memoryd log contains request text"; pass=0; } || echo "  PASS  memoryd log has no request text"

if [ "$pass" = 1 ]; then echo "mcp-demo: PASS (transcripts in $WORK)"; else echo "mcp-demo: FAIL (transcripts in $WORK)"; exit 1; fi
