#!/usr/bin/env bash
# opendart sync 일일 실행 래퍼 (cron용). 모든 내부값은 env로 주입한다.
set -u
BIN="${OPENDART_BIN:-$HOME/bin/opendart}"
KEY_FILE="${OPENDART_KEY_FILE:-$HOME/.opendart_key}"
export OPENDART_CACHE_DIR="${OPENDART_CACHE_DIR:-$HOME/opendart-cache}"
LOG="${OPENDART_SYNC_LOG:-$HOME/opendart-sync.log}"
touch "$LOG" 2>/dev/null || { echo "sync-run: cannot write $LOG" >&2; exit 1; }
RC=0
{
  echo "=== $(date '+%F %T') sync run start ==="
  OPENDART_API_KEY="$(cat "$KEY_FILE")" "$BIN" sync run
  RC=$?
  echo "=== $(date '+%F %T') exit=$RC ==="
} >>"$LOG" 2>&1
exit "$RC"
