#!/usr/bin/env bash
# deploy/server 스크립트 계약 테스트: 문법 + dry-run (fake binary)
set -euo pipefail
cd "$(dirname "$0")"

bash -n sync-run.sh
bash -n serve-cache.sh
bash -n update-tools.sh
bash -n install-user-services.sh
bash -n ../release/build-linux-amd64.sh

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
echo dummy-key > "$TMP/key"; chmod 600 "$TMP/key"
cat > "$TMP/fake-opendart" <<'EOF'
#!/usr/bin/env bash
[ -n "$OPENDART_API_KEY" ] || { echo "no key env"; exit 1; }
[ -n "$OPENDART_CACHE_DIR" ] || { echo "no cache env"; exit 1; }
echo "fake sync ok: $*"
EOF
chmod +x "$TMP/fake-opendart"

OPENDART_BIN="$TMP/fake-opendart" OPENDART_KEY_FILE="$TMP/key" \
  OPENDART_CACHE_DIR="$TMP/cache" OPENDART_SYNC_LOG="$TMP/sync.log" \
  OPENDART_SYNC_LOCK="$TMP/sync.lock" \
  bash sync-run.sh
grep -q "fake sync ok: sync run" "$TMP/sync.log"
grep -q "exit=0" "$TMP/sync.log"

cat > "$TMP/fake-opendart-fail" <<'EOF'
#!/usr/bin/env bash
[ -n "$OPENDART_API_KEY" ] || { echo "no key env"; exit 1; }
[ -n "$OPENDART_CACHE_DIR" ] || { echo "no cache env"; exit 1; }
echo "boom"
exit 7
EOF
chmod +x "$TMP/fake-opendart-fail"

set +e
OPENDART_BIN="$TMP/fake-opendart-fail" OPENDART_KEY_FILE="$TMP/key" \
  OPENDART_CACHE_DIR="$TMP/cache" OPENDART_SYNC_LOG="$TMP/sync-fail.log" \
  OPENDART_SYNC_LOCK="$TMP/sync-fail.lock" \
  bash sync-run.sh
FAIL_RC=$?
set -e
[ "$FAIL_RC" -eq 7 ] || { echo "expected sync-run.sh to exit 7, got $FAIL_RC"; exit 1; }
grep -q "exit=7" "$TMP/sync-fail.log"

set +e
OPENDART_BIN="$TMP/fake-opendart" OPENDART_KEY_FILE="$TMP/key" \
  OPENDART_CACHE_DIR="$TMP/cache" OPENDART_SYNC_LOG="$TMP/no-such-dir/sync.log" \
  OPENDART_SYNC_LOCK="$TMP/unwritable.lock" \
  bash sync-run.sh
UNWRITABLE_RC=$?
set -e
[ "$UNWRITABLE_RC" -ne 0 ] || { echo "expected sync-run.sh to fail loud on an unwritable LOG, got 0"; exit 1; }
[ -e "$TMP/no-such-dir" ] && { echo "sync-run.sh should not have created $TMP/no-such-dir"; exit 1; }

: > "$TMP/empty-key"
set +e
OPENDART_BIN="$TMP/fake-opendart" OPENDART_KEY_FILE="$TMP/empty-key" \
  OPENDART_CACHE_DIR="$TMP/cache" OPENDART_SYNC_LOG="$TMP/empty-key.log" \
  OPENDART_SYNC_LOCK="$TMP/empty-key.lock" \
  bash sync-run.sh
EMPTY_KEY_RC=$?
set -e
[ "$EMPTY_KEY_RC" -ne 0 ] || { echo "expected empty key to be rejected"; exit 1; }

set +e
OPENDART_SERVE_PORT=not-a-port bash serve-cache.sh >/dev/null 2>&1
BAD_PORT_RC=$?
set -e
[ "$BAD_PORT_RC" -ne 0 ] || { echo "expected invalid serve port to be rejected"; exit 1; }

bash update_tools_test.sh

echo "PASS"
