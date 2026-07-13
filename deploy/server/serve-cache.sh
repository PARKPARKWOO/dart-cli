#!/usr/bin/env bash
# 캐시 정적 서빙 프로세스. 재시작과 로그 수집은 systemd가 담당한다.
set -euo pipefail

CACHE_DIR="${OPENDART_CACHE_DIR:-$HOME/opendart-cache}"
PORT="${OPENDART_SERVE_PORT:-8091}"
BIND="${OPENDART_SERVE_BIND:-127.0.0.1}"

case "$PORT" in
  ''|*[!0-9]*) echo "serve-cache: invalid port: $PORT" >&2; exit 1 ;;
esac
[ "$PORT" -ge 1024 ] && [ "$PORT" -le 65535 ] || {
  echo "serve-cache: port must be between 1024 and 65535" >&2
  exit 1
}
command -v python3 >/dev/null 2>&1 || { echo "serve-cache: python3 not found" >&2; exit 1; }
mkdir -p "$CACHE_DIR"

exec python3 -m http.server --bind "$BIND" --directory "$CACHE_DIR" "$PORT"
