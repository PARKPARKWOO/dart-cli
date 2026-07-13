#!/usr/bin/env bash
# deploy/server 스크립트 계약 테스트: 문법 + dry-run (fake binary)
set -euo pipefail
cd "$(dirname "$0")"

bash -n sync-run.sh
bash -n serve-cache.sh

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
  bash sync-run.sh
grep -q "fake sync ok: sync run" "$TMP/sync.log"
grep -q "exit=0" "$TMP/sync.log"
echo "PASS"
