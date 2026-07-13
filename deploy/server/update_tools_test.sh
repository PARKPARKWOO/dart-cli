#!/usr/bin/env bash
# update-tools.sh와 systemd 설치 파일의 로컬 계약 테스트.
set -euo pipefail
cd "$(dirname "$0")"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
API_ROOT="$TMP/gitea/api/v1"
ASSET_ROOT="$TMP/gitea/assets"
TARGET_HOME="$TMP/home"
mkdir -p "$ASSET_ROOT" "$TARGET_HOME/.config/dart-tools"
printf 'test-read-token\n' > "$TARGET_HOME/.config/dart-tools/gitea-token"
chmod 0600 "$TARGET_HOME/.config/dart-tools/gitea-token"

sha256_file() {
  sha256sum "$1" | awk '{print $1}'
}

make_asset() {
  local name=$1 version=$2 path="$ASSET_ROOT/$1" digest tool="${1%-linux-amd64}"
  cat > "$path" <<EOF
#!/usr/bin/env bash
[ "\${1:-}" = version ] || exit 2
printf '%s\\n' '$tool $version'
EOF
  chmod 0755 "$path"
  digest=$(sha256_file "$path")
  printf '%s  %s\n' "$digest" "$name" > "$path.sha256"
}

make_release() {
  local repo=$1 tag=$2 asset=$3 dir="$API_ROOT/repos/hd-editor/$1/releases"
  mkdir -p "$dir"
  cat > "$dir/latest" <<EOF
{"tag_name":"$tag","draft":false,"prerelease":false,"assets":[
  {"name":"$asset","browser_download_url":"file://$ASSET_ROOT/$asset"},
  {"name":"$asset.sha256","browser_download_url":"file://$ASSET_ROOT/$asset.sha256"}
]}
EOF
}

run_updater() {
  HOME="$TARGET_HOME" \
  GITEA_API_URL="file://$API_ROOT" \
  GITEA_DOWNLOAD_ORIGIN="file://$TMP/gitea" \
  GITEA_TOKEN_FILE="$TARGET_HOME/.config/dart-tools/gitea-token" \
  DART_TOOLS_INSTALL_ROOT="$TARGET_HOME/.local/lib/dart-tools" \
  DART_TOOLS_BIN_DIR="$TARGET_HOME/bin" \
  DART_TOOLS_STATE_DIR="$TARGET_HOME/.local/state/dart-tools" \
  DART_TOOLS_UPDATE_LOCK="$TARGET_HOME/.local/state/dart-tools/update.lock" \
  DART_TOOLS_SKIP_PLATFORM_CHECK=1 \
  DART_TOOLS_ALLOW_FILE_URLS=1 \
  bash update-tools.sh
}

make_asset opendart-linux-amd64 v9.1.0
make_asset nw-linux-amd64 v8.1.0
make_release dart-cli v9.1.0 opendart-linux-amd64
make_release naver-works-cli v8.1.0 nw-linux-amd64
run_updater

[ -L "$TARGET_HOME/bin/opendart" ]
[ -L "$TARGET_HOME/bin/nw" ]
[ "$("$TARGET_HOME/bin/opendart" version)" = 'opendart v9.1.0' ]
[ "$("$TARGET_HOME/bin/nw" version)" = 'nw v8.1.0' ]
grep -q '^v9\.1\.0 ' "$TARGET_HOME/.local/state/dart-tools/opendart.release"
grep -q '^v8\.1\.0 ' "$TARGET_HOME/.local/state/dart-tools/nw.release"

# 같은 release 재확인은 바이너리를 다시 바꾸지 않아야 한다.
OLD_LINK=$(readlink "$TARGET_HOME/bin/nw")
run_updater
[ "$(readlink "$TARGET_HOME/bin/nw")" = "$OLD_LINK" ]

# 새 release의 checksum이 틀리면 기존 symlink를 보존한다.
make_asset nw-linux-amd64 v8.1.1
printf '%064d  nw-linux-amd64\n' 0 > "$ASSET_ROOT/nw-linux-amd64.sha256"
make_release naver-works-cli v8.1.1 nw-linux-amd64
set +e
run_updater >/dev/null 2>&1
BAD_SUM_RC=$?
set -e
[ "$BAD_SUM_RC" -ne 0 ] || { echo "expected bad checksum to fail"; exit 1; }
[ "$(readlink "$TARGET_HOME/bin/nw")" = "$OLD_LINK" ]
[ "$("$TARGET_HOME/bin/nw" version)" = 'nw v8.1.0' ]

# checksum을 바로잡은 새 release는 배포된다.
DIGEST=$(sha256_file "$ASSET_ROOT/nw-linux-amd64")
printf '%s  nw-linux-amd64\n' "$DIGEST" > "$ASSET_ROOT/nw-linux-amd64.sha256"
run_updater
[ "$("$TARGET_HOME/bin/nw" version)" = 'nw v8.1.1' ]

# checksum이 맞더라도 binary version과 release tag가 다르면 거부한다.
GOOD_LINK=$(readlink "$TARGET_HOME/bin/nw")
make_asset nw-linux-amd64 v8.1.9
make_release naver-works-cli v8.1.2 nw-linux-amd64
set +e
run_updater >/dev/null 2>&1
BAD_VERSION_RC=$?
set -e
[ "$BAD_VERSION_RC" -ne 0 ] || { echo "expected mismatched binary version to fail"; exit 1; }
[ "$(readlink "$TARGET_HOME/bin/nw")" = "$GOOD_LINK" ]
[ "$("$TARGET_HOME/bin/nw" version)" = 'nw v8.1.1' ]

# 설치기는 dry-run에서 user unit과 비밀 경로만 만들고 systemctl을 호출하지 않는다.
INSTALL_HOME="$TMP/install-home"
mkdir -p "$INSTALL_HOME/.config/dart-tools"
printf 'test-read-token\n' > "$INSTALL_HOME/.config/dart-tools/gitea-token"
printf 'test-dart-key\n' > "$INSTALL_HOME/.opendart_key"
DART_TOOLS_HOME="$INSTALL_HOME" DART_TOOLS_INSTALL_DRY_RUN=1 \
  GITEA_TOKEN_FILE="$INSTALL_HOME/.config/dart-tools/gitea-token" \
  OPENDART_KEY_FILE="$INSTALL_HOME/.opendart_key" \
  bash install-user-services.sh >/dev/null
[ -x "$INSTALL_HOME/.local/libexec/dart-tools/update-tools.sh" ]
[ -f "$INSTALL_HOME/.config/systemd/user/dart-tools-update.timer" ]
[ -f "$INSTALL_HOME/.config/systemd/user/opendart-sync.timer" ]
[ -f "$INSTALL_HOME/.config/systemd/user/opendart-cache.service" ]
grep -q "GITEA_TOKEN_FILE=$INSTALL_HOME/.config/dart-tools/gitea-token" \
  "$INSTALL_HOME/.config/dart-tools/environment"
grep -q '^GITEA_DOWNLOAD_ORIGIN=http://10\.10\.111\.209:8086$' \
  "$INSTALL_HOME/.config/dart-tools/environment"

echo "update_tools_test: PASS"
