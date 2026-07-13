#!/usr/bin/env bash
# opendart sync 일일 실행 래퍼. systemd timer와 수동 실행에서 함께 사용한다.
set -uo pipefail
umask 077

BIN="${OPENDART_BIN:-$HOME/bin/opendart}"
KEY_FILE="${OPENDART_KEY_FILE:-$HOME/.opendart_key}"
export OPENDART_CACHE_DIR="${OPENDART_CACHE_DIR:-$HOME/opendart-cache}"
LOG="${OPENDART_SYNC_LOG:-$HOME/opendart-sync.log}"
LOCK="${OPENDART_SYNC_LOCK:-$HOME/.local/state/dart-tools/sync.lock}"

[ -x "$BIN" ] || { echo "sync-run: executable not found: $BIN" >&2; exit 1; }
[ -s "$KEY_FILE" ] || { echo "sync-run: key file missing or empty: $KEY_FILE" >&2; exit 1; }
mkdir -p "$OPENDART_CACHE_DIR" "$(dirname "$LOCK")"
touch "$LOG" 2>/dev/null || { echo "sync-run: cannot write $LOG" >&2; exit 1; }

if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK"
  flock -n 9 || { echo "sync-run: another sync is already running" >&2; exit 0; }
else
  LOCK_DIR="${LOCK}.d"
  mkdir "$LOCK_DIR" 2>/dev/null || { echo "sync-run: another sync is already running" >&2; exit 0; }
  trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT
fi

API_KEY="$(tr -d '\r\n' < "$KEY_FILE")"
[ -n "$API_KEY" ] || { echo "sync-run: key file contains no usable value" >&2; exit 1; }

RC=0
{
  echo "=== $(date '+%F %T') sync run start ==="
  OPENDART_API_KEY="$API_KEY" "$BIN" sync run
  RC=$?
  echo "=== $(date '+%F %T') exit=$RC ==="
} >>"$LOG" 2>&1
unset API_KEY
exit "$RC"
