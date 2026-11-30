#!/bin/sh
# Manages the local embedding provider for real-mode evaluation: Homebrew
# llama-server (llama.cpp, Metal) in embeddings-only mode on loopback.
#   [EMBED_MODEL=nomic|bge-small] scripts/embed-server.sh start|stop|status|env
# nomic (default): nomic-embed-text-v1.5 Q8_0, 768d, mean pooling, port 8092.
# bge-small:       bge-small-en-v1.5 Q8_0, 384d, CLS pooling, port 8094.
# The model GGUF is downloaded once into models/ (inside the project, git-
# ignored) from a pinned Hugging Face commit and verified by SHA-256.
# This is a separately started service; the engine never requires it.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." >/dev/null && pwd -P)
HOST=${EMBED_HOST:-127.0.0.1}
case "${EMBED_MODEL:-nomic}" in
nomic)
  NAME=nomic-embed-text-v1.5
  REPO=nomic-ai/nomic-embed-text-v1.5-GGUF
  REPO_SHA=0188c9bf409793f810680a5a431e7b899c46104c
  FILE=nomic-embed-text-v1.5.Q8_0.gguf
  FILE_SHA256=3e24342164b3d94991ba9692fdc0dd08e3fd7362e0aacc396a9a5c54a544c3b7
  DIM=768 POOLING=mean DEFAULT_PORT=8092 PROFILE=nomic-embed-text-v1.5-q8_0 TAG=embed-server ;;
bge-small)
  NAME=bge-small-en-v1.5
  REPO=ggml-org/bge-small-en-v1.5-Q8_0-GGUF
  REPO_SHA=f2068edd9b54f2a369549ccc71f70ed273a2a801
  FILE=bge-small-en-v1.5-q8_0.gguf
  FILE_SHA256=f046db1dc724cf4f6f0a0c5917e922823b73eb1d27b8f9a9c2797f7866974804
  DIM=384 POOLING=cls DEFAULT_PORT=8094 PROFILE=bge-small-en-v1.5-q8_0 TAG=embed-server-bge-small ;;
*) echo "embed-server: EMBED_MODEL must be nomic or bge-small" >&2; exit 2 ;;
esac
PORT=${EMBED_PORT:-$DEFAULT_PORT}
MODEL_DIR="$ROOT/models"
MODEL="$MODEL_DIR/$FILE"
RUN_DIR="$ROOT/.run"
PIDFILE="$RUN_DIR/$TAG.pid"
LOG="$RUN_DIR/$TAG.log"

die() { echo "embed-server: $*" >&2; exit 1; }

fetch() {
  if [ -f "$MODEL" ] && [ "$(shasum -a 256 "$MODEL" | cut -d' ' -f1)" = "$FILE_SHA256" ]; then
    return
  fi
  mkdir -p "$MODEL_DIR"
  echo "embed-server: downloading $REPO@$REPO_SHA/$FILE" >&2
  curl -fL --retry 3 -o "$MODEL.part" "https://huggingface.co/$REPO/resolve/$REPO_SHA/$FILE" || die "download failed"
  got=$(shasum -a 256 "$MODEL.part" | cut -d' ' -f1)
  [ "$got" = "$FILE_SHA256" ] || { rm -f "$MODEL.part"; die "sha256 mismatch: $got"; }
  mv "$MODEL.part" "$MODEL"
}

running() { [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE")" 2>/dev/null; }

case "${1:-}" in
start)
  command -v llama-server >/dev/null || die "llama-server not found (brew install llama.cpp)"
  if running; then echo "embed-server: already running (pid $(cat "$PIDFILE"))"; exit 0; fi
  fetch
  mkdir -p "$RUN_DIR"
  # -c/-b/-ub: each 256-token chunk (+prefix, specials) fits one ubatch.
  llama-server -m "$MODEL" --embeddings --pooling "$POOLING" --host "$HOST" --port "$PORT" \
    -c 4096 -b 2048 -ub 2048 -np 2 --no-webui >"$LOG" 2>&1 &
  echo $! >"$PIDFILE"
  i=0
  until curl -sf "http://$HOST:$PORT/health" >/dev/null 2>&1; do
    i=$((i+1))
    running || { tail -20 "$LOG" >&2; die "llama-server exited"; }
    [ $i -lt 300 ] || die "timed out waiting for llama-server"
    sleep 0.2
  done
  echo "embed-server: ready on http://$HOST:$PORT ($(llama-server --version 2>&1 | head -1))"
  ;;
stop)
  if running; then kill "$(cat "$PIDFILE")"; rm -f "$PIDFILE"; echo "embed-server: stopped"; else echo "embed-server: not running"; fi
  ;;
status)
  if running && curl -sf "http://$HOST:$PORT/health" >/dev/null; then echo "embed-server: running (pid $(cat "$PIDFILE"))"; else echo "embed-server: not running"; exit 1; fi
  ;;
env)
  # Configuration for memoryd/memoryctl/bench-real.
  echo "export MEMORY_EMBED_PROVIDER=llamacpp"
  echo "export MEMORY_EMBED_URL=http://$HOST:$PORT"
  echo "export MEMORY_EMBED_MODEL=$NAME"
  echo "export MEMORY_EMBED_DIM=$DIM"
  echo "export MEMORY_EMBED_REVISION=sha256:$FILE_SHA256"
  echo "export MEMORY_PROFILE_ID=$PROFILE"
  ;;
*)
  echo "usage: $0 start|stop|status|env" >&2; exit 2 ;;
esac
