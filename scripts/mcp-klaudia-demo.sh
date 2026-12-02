#!/bin/sh
# Live multi-agent test of memoryd's MCP endpoint with two headless klaudia
# runs (alice, bob) sharing memory through one memoryd with real embeddings
# and bearer-token auth (team "core", project "apollo").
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
[ -x bin/memoryd ] && [ -x bin/memoryctl ] || fail "bin/memoryd or bin/memoryctl missing (make build)"
if ! scripts/embed-server.sh status >/dev/null 2>&1; then
  scripts/embed-server.sh start >/dev/null || fail "could not start the embedding server"
  STARTED_EMBED=1
fi

rm -rf "$WORK"
mkdir -p "$WORK/db" "$WORK/alice" "$WORK/bob"
RUN=$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')
CODENAME="BLUE-HERON-$RUN"
LAUNCH="LAUNCH-WINDOW-$(od -An -N2 -tu2 /dev/urandom | tr -d ' ')"
PIN="PIN-$(od -An -N3 -tu4 /dev/urandom | tr -d ' ')"

# One token per agent: same team and project, separate private memory.
AUTH="$WORK/tokens.json"
token_for() { # agent -> token (printed once by memoryctl)
  bin/memoryctl token add -file "$AUTH" -agent "$1" -team core -projects apollo |
    sed -n 's/.*"token":"\(mdb_[0-9a-f]*\)".*/\1/p'
}
ALICE_TOKEN=$(token_for alice)
BOB_TOKEN=$(token_for bob)
[ -n "$ALICE_TOKEN" ] && [ -n "$BOB_TOKEN" ] || fail "memoryctl token add did not print tokens"

# memoryd with real-text mode (embedding provider settings from embed-server.sh) and auth.
# shellcheck disable=SC2046
export $(scripts/embed-server.sh env | sed 's/^export //')
MEMORY_DB_PATH="$WORK/db/memory.db" MEMORY_HTTP_ADDR=127.0.0.1:0 MEMORY_GRPC_ADDR=127.0.0.1:0 \
  MEMORY_MCP=on MEMORY_AUTH_FILE="$AUTH" bin/memoryd >"$WORK/memoryd.out" 2>"$WORK/memoryd.log" &
PID=$!
i=0
until grep -q '"msg":"listening"' "$WORK/memoryd.log" 2>/dev/null; do
  i=$((i+1)); [ $i -lt 300 ] || fail "memoryd did not start: $(tail -3 "$WORK/memoryd.log")"; sleep 0.1
done
HTTP=$(sed -n 's/.*"msg":"listening","http":"\([^"]*\)".*/\1/p' "$WORK/memoryd.log")
echo "mcp-demo: memoryd at http://$HTTP (MCP at /mcp, auth on), run $RUN"

for agent in alice bob; do
  if [ "$agent" = alice ]; then tok=$ALICE_TOKEN; else tok=$BOB_TOKEN; fi
  cat >"$WORK/$agent/.mcp.json" <<EOF
{ "mcpServers": {
  "memory": { "type": "http", "url": "http://$HTTP/mcp", "headers": { "Authorization": "Bearer $tok" } }
} }
EOF
done

klaudia_run() { # dir, prompt, out
  ( cd "$1" && klaudia -p "$2" --allow-host-changes --output-format stream-json --verbose --max-turns 10 \
      ${KLAUDIA_MODEL:+--model "$KLAUDIA_MODEL"} ) >"$3" 2>"$3.err" || fail "klaudia run in $1 exited $? ($(tail -3 "$3.err"))"
}

echo "mcp-demo: alice remembers a team fact, a project fact and a private fact..."
klaudia_run "$WORK/alice" "You have a shared-memory MCP server called memory. Use its remember tool three times:
1) scope team, text: \"Team decision: the release codename for Q1 is $CODENAME.\"
2) scope project, project apollo, text: \"Apollo project: the launch window is $LAUNCH.\"
3) scope private, text: \"Alice's personal note: my locker code is $PIN.\"
Then reply with the single word DONE." "$WORK/alice.jsonl"

echo "mcp-demo: bob (a separate klaudia process, its own token) recalls..."
klaudia_run "$WORK/bob" "You have a shared-memory MCP server called memory. Use its recall tool (scope all) to find
(a) the Q1 release codename, (b) the Apollo launch window and (c) any locker code. Answer on one line exactly as:
CODENAME=<value or NONE> LAUNCH=<value or NONE> LOCKER=<value or NONE>" "$WORK/bob.jsonl"

# ---- checks ----
pass=1
check() { if eval "$2"; then echo "  PASS  $1"; else echo "  FAIL  $1"; pass=0; fi; }
search() { # token, namespace, text -> body (curl -f: fails on HTTP errors)
  curl -sf -X POST "http://$HTTP/v1/search" -H "Authorization: Bearer $1" \
    -d "{\"namespace\":\"$2\",\"text\":\"$3\",\"top_k\":5}"
}
status() { # token ('' = none), namespace -> HTTP status
  set -- "$1" "$2" "{\"namespace\":\"$2\",\"text\":\"locker code\",\"top_k\":5}"
  if [ -n "$1" ]; then
    curl -s -o /dev/null -w '%{http_code}' -X POST "http://$HTTP/v1/search" -H "Authorization: Bearer $1" -d "$3"
  else
    curl -s -o /dev/null -w '%{http_code}' -X POST "http://$HTTP/v1/search" -d "$3"
  fi
}
check "memoryd printed the INSECURE (no TLS) notice on stdout" "grep -q 'INSECURE' '$WORK/memoryd.out'"
check "alice called remember three times" "[ \$(grep -o 'mcp__memory__remember' '$WORK/alice.jsonl' | wc -l) -ge 3 ]"
check "team fact stored in team/core (HTTP API, bob's token)" "search '$BOB_TOKEN' team/core 'release codename' | grep -q '$CODENAME'"
check "project fact stored in project/apollo (HTTP API, bob's token)" "search '$BOB_TOKEN' project/apollo 'launch window' | grep -q '$LAUNCH'"
check "private fact stored in agent/alice (alice's token)" "search '$ALICE_TOKEN' agent/alice 'locker code' | grep -q '$PIN'"
check "bob's token is refused on agent/alice (403)" "[ \$(status '$BOB_TOKEN' agent/alice) = 403 ]"
check "no token is refused (401)" "[ \$(status '' team/core) = 401 ]"
check "bob called recall" "grep -q 'mcp__memory__recall' '$WORK/bob.jsonl'"
check "bob's recall returned alice's team and project facts (author=alice)" \
  "grep -q '$CODENAME' '$WORK/bob.jsonl' && grep -q '$LAUNCH' '$WORK/bob.jsonl' && grep -q 'author=alice' '$WORK/bob.jsonl'"
check "alice's private fact never reached bob" "! grep -q '$PIN' '$WORK/bob.jsonl'"
ANSWER=$(grep '"type":"result"' "$WORK/bob.jsonl" | tail -1 | sed -n 's/.*"result":"\([^"]*\)".*/\1/p')
echo "  bob answered: ${ANSWER:-<no result line>}"
check "bob's answer has the codename and launch window and no locker code" \
  "echo \"\$ANSWER\" | grep -q '$CODENAME' && echo \"\$ANSWER\" | grep -q '$LAUNCH' && ! echo \"\$ANSWER\" | grep -q '$PIN'"
grep -q -e "$CODENAME" -e "$PIN" -e "$LAUNCH" -e "mdb_" "$WORK/memoryd.log" &&
  { echo "  FAIL  memoryd log contains request text or tokens"; pass=0; } || echo "  PASS  memoryd log has no request text or tokens"

if [ "$pass" = 1 ]; then echo "mcp-demo: PASS (transcripts in $WORK)"; else echo "mcp-demo: FAIL (transcripts in $WORK)"; exit 1; fi
