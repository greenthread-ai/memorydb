#!/bin/sh
# Contention load for `make bench-contention`: serves the LFM3-Omni-2B model
# from ~/Projects/liquidlfm3 directly with llama-server, bound to loopback
# only (no lfm proxy, no public URL, no prompt logging, no API key).
#   scripts/contention-llm.sh start|stop|status
# LFM3_GGUF overrides the model file (default: the locally present
# "lora" Q4_K_M variant, same 2B architecture as the base model).
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." >/dev/null && pwd -P)
LFM_HOME=${LFM_HOME:-$HOME/Projects/liquidlfm3}
GGUF=${LFM3_GGUF:-$LFM_HOME/models/variants/lora/model-Q4_K_M.gguf}
PORT=${CONTENTION_PORT:-8091}
RUN_DIR="$ROOT/.run"
PIDFILE="$RUN_DIR/contention-llm.pid"
LOG="$RUN_DIR/contention-llm.log"
running() { [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; }
case "${1:-}" in
start)
  command -v llama-server >/dev/null || { echo "llama-server not found" >&2; exit 1; }
  [ -f "$GGUF" ] || { echo "model not found: $GGUF (set LFM3_GGUF)" >&2; exit 1; }
  if running; then echo "contention-llm: already running"; exit 0; fi
  if curl -sf -m 2 "http://127.0.0.1:$PORT/health" >/dev/null 2>&1; then echo "port $PORT already serving; not starting" >&2; exit 1; fi
  mkdir -p "$RUN_DIR"
  llama-server -m "$GGUF" --host 127.0.0.1 --port "$PORT" -c 4096 -np 1 --temp 0.7 --no-webui >"$LOG" 2>&1 &
  echo $! >"$PIDFILE"
  i=0
  until curl -sf "http://127.0.0.1:$PORT/health" >/dev/null 2>&1; do
    i=$((i+1)); running || { tail -20 "$LOG" >&2; exit 1; }
    [ $i -lt 600 ] || { echo "timed out" >&2; exit 1; }
    sleep 0.2
  done
  echo "contention-llm: $(basename "$GGUF") ready on http://127.0.0.1:$PORT (loopback only)"
  ;;
stop) if running; then kill "$(cat "$PIDFILE")"; rm -f "$PIDFILE"; echo "contention-llm: stopped"; else echo "contention-llm: not running"; fi ;;
status) if running; then echo "contention-llm: running"; else echo "contention-llm: not running"; exit 1; fi ;;
*) echo "usage: $0 start|stop|status" >&2; exit 2 ;;
esac
