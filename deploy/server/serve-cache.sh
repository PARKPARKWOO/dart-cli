#!/usr/bin/env bash
# 캐시 정적 서빙 래퍼 (크래시 시 2초 후 재기동). interview-scheduler serve.sh 패턴.
set -u
CACHE_DIR="${OPENDART_CACHE_DIR:-$HOME/opendart-cache}"
PORT="${OPENDART_SERVE_PORT:-8091}"
LOG="${OPENDART_SERVE_LOG:-$HOME/opendart-serve.log}"
mkdir -p "$CACHE_DIR"
cd "$CACHE_DIR" || exit 1
command -v python3 >/dev/null 2>&1 || { echo "serve-cache: python3 not found" >&2; exit 1; }
while true; do
  python3 -m http.server "$PORT" >>"$LOG" 2>&1
  echo "$(date '+%F %T') http.server exited; restart in 2s" >>"$LOG"
  sleep 2
done
