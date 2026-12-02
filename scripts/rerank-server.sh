#!/bin/sh
# Manages the optional local reranker: Homebrew llama-server (llama.cpp,
# Metal) in reranking mode on loopback, serving a pinned cross-encoder.
#   scripts/rerank-server.sh start|stop|status|env
# The GGUF is downloaded once into models/ (git-ignored) from a pinned Hugging
# Face commit and verified by SHA-256. Separately started; memoryd only uses it
# when MEMORY_RERANK_PROVIDER=llamacpp.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." >/dev/null && pwd -P)
HOST=${RERANK_HOST:-127.0.0.1}
PORT=${RERANK_PORT:-8095}
NAME=bge-reranker-v2-m3
REPO=gpustack/bge-reranker-v2-m3-GGUF
REPO_SHA=3093af03b1a635e67b084b1d8c03c5f5e020fd05
FILE=bge-reranker-v2-m3-Q8_0.gguf
FILE_SHA256=a43c7c9b11a4c1517e5bf95151960e1621d1b72f7a493364b01e386cf1aaa1d3
MODEL_DIR="$ROOT/models"
MODEL="$MODEL_DIR/$FILE"
RUN_DIR="$ROOT/.run"
PIDFILE="$RUN_DIR/rerank-server.pid"
LOG="$RUN_DIR/rerank-server.log"

die() { echo "rerank-server: $*" >&2; exit 1; }

fetch() {
  if [ -f "$MODEL" ] && [ "$(shasum -a 256 "$MODEL" | cut -d' ' -f1)" = "$FILE_SHA256" ]; then
    return
  fi
  mkdir -p "$MODEL_DIR"
  echo "rerank-server: downloading $REPO@$REPO_SHA/$FILE (~640 MB)" >&2
  curl -fL --retry 3 -o "$MODEL.part" "https://huggingface.co/$REPO/resolve/$REPO_SHA/$FILE" || die "download failed"
  got=$(shasum -a 256 "$MODEL.part" | cut -d' ' -f1)
  [ "$got" = "$FILE_SHA256" ] || { rm -f "$MODEL.part"; die "sha256 mismatch: $got"; }
  mv "$MODEL.part" "$MODEL"
}

running() { [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; }

case "${1:-}" in
start)
  command -v llama-server >/dev/null || die "llama-server not found (brew install llama.cpp)"
  if running; then echo "rerank-server: already running (pid $(cat "$PIDFILE"))"; exit 0; fi
  fetch
  mkdir -p "$RUN_DIR"
  # Each (query, document) pair must fit one ubatch: documents are <= 256-token
  # chunks plus the query, so 1024 leaves ample room.
  llama-server -m "$MODEL" --rerank --pooling rank --host "$HOST" --port "$PORT" \
    -c 8192 -b 1024 -ub 1024 -np 4 --no-webui >"$LOG" 2>&1 &
  echo $! >"$PIDFILE"
  i=0
  until curl -sf "http://$HOST:$PORT/health" >/dev/null 2>&1; do
    i=$((i+1))
    running || { tail -20 "$LOG" >&2; die "llama-server exited"; }
    [ $i -lt 300 ] || die "timed out waiting for llama-server"
    sleep 0.2
  done
  echo "rerank-server: ready on http://$HOST:$PORT ($(llama-server --version 2>&1 | head -1))"
  ;;
stop)
  if running; then kill "$(cat "$PIDFILE")"; rm -f "$PIDFILE"; echo "rerank-server: stopped"; else echo "rerank-server: not running"; fi
  ;;
status)
  if running && curl -sf "http://$HOST:$PORT/health" >/dev/null; then echo "rerank-server: running (pid $(cat "$PIDFILE"))"; else echo "rerank-server: not running"; exit 1; fi
  ;;
env)
  echo "export MEMORY_RERANK_PROVIDER=llamacpp"
  echo "export MEMORY_RERANK_URL=http://$HOST:$PORT"
  echo "export MEMORY_RERANK_MODEL=$NAME"
  echo "export MEMORY_RERANK_REVISION=sha256:$FILE_SHA256"
  ;;
*)
  echo "usage: $0 start|stop|status|env" >&2; exit 2 ;;
esac
