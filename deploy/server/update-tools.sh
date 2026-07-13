#!/usr/bin/env bash
# Gitea의 최신 정식 release에서 opendart/nw를 검증해 원자적으로 교체한다.
set -euo pipefail
umask 077

GITEA_API_URL="${GITEA_API_URL:-http://127.0.0.1:8086/api/v1}"
GITEA_API_URL="${GITEA_API_URL%/}"
GITEA_OWNER="${GITEA_OWNER:-hd-editor}"
GITEA_TOKEN_FILE="${GITEA_TOKEN_FILE:-$HOME/.config/dart-tools/gitea-token}"
GITEA_DOWNLOAD_ORIGIN="${GITEA_DOWNLOAD_ORIGIN:-${GITEA_API_URL%/api/v1}}"
INSTALL_ROOT="${DART_TOOLS_INSTALL_ROOT:-$HOME/.local/lib/dart-tools}"
BIN_DIR="${DART_TOOLS_BIN_DIR:-$HOME/bin}"
STATE_DIR="${DART_TOOLS_STATE_DIR:-$HOME/.local/state/dart-tools}"
LOCK_FILE="${DART_TOOLS_UPDATE_LOCK:-$STATE_DIR/update.lock}"

TOOLS=(
  "opendart|dart-cli|opendart-linux-amd64"
  "nw|naver-works-cli|nw-linux-amd64"
)

log() { printf '[%s] %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"; }

for cmd in curl python3 sha256sum mktemp install ln mv readlink uname; do
  need "$cmd"
done

if [ "${DART_TOOLS_SKIP_PLATFORM_CHECK:-0}" != 1 ]; then
  [ "$(uname -s)" = Linux ] || die "only Linux targets are supported"
  [ "$(uname -m)" = x86_64 ] || die "only linux/amd64 targets are supported"
fi

[ -f "$GITEA_TOKEN_FILE" ] && [ ! -L "$GITEA_TOKEN_FILE" ] || \
  die "token file missing or is a symlink: $GITEA_TOKEN_FILE"
TOKEN="$(tr -d '\r\n' < "$GITEA_TOKEN_FILE")"
[ -n "$TOKEN" ] || die "token file is empty: $GITEA_TOKEN_FILE"

mkdir -p "$INSTALL_ROOT" "$BIN_DIR" "$STATE_DIR"

LOCK_DIR=''
if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  flock -n 9 || { log "another updater is already running"; exit 0; }
else
  LOCK_DIR="${LOCK_FILE}.d"
  mkdir "$LOCK_DIR" 2>/dev/null || { log "another updater is already running"; exit 0; }
fi

STAGE_DIRS=()
HEADER_FILE="$STATE_DIR/.curl-header.$$"
cleanup() {
  local dir
  for dir in "${STAGE_DIRS[@]:-}"; do
    [ -n "$dir" ] && [ -d "$dir" ] && rm -rf -- "$dir"
  done
  rm -f -- "$HEADER_FILE"
  [ -n "$LOCK_DIR" ] && rmdir "$LOCK_DIR" 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

printf 'Authorization: token %s\n' "$TOKEN" > "$HEADER_FILE"
chmod 0600 "$HEADER_FILE"
unset TOKEN

curl_get() {
  curl --fail --silent --show-error --location \
    --connect-timeout 5 --max-time 120 --retry 2 \
    -H "@$HEADER_FILE" "$1" -o "$2"
}

validate_download_url() {
  local url=$1
  case "$url" in
    "$GITEA_DOWNLOAD_ORIGIN"/*) ;;
    *) die "release asset URL is outside configured Gitea origin" ;;
  esac
  if [ "${DART_TOOLS_ALLOW_FILE_URLS:-0}" != 1 ]; then
    case "$url" in
      http://*|https://*) ;;
      *) die "release asset URL must use HTTP(S)" ;;
    esac
  fi
}

atomic_link() {
  local target=$1 link=$2 tmp
  tmp="$(dirname "$link")/.$(basename "$link").new.$$"
  rm -f -- "$tmp"
  ln -s "$target" "$tmp"
  mv -f -- "$tmp" "$link"
}

update_one() {
  local tool=$1 repo=$2 asset=$3 checksum_asset metadata tag binary_url checksum_url
  local tool_root state_file expected current_tag current_sha stage downloaded actual final release_fields
  local link old_target='' legacy_dir state_tmp version_output

  checksum_asset="${asset}.sha256"
  tool_root="$INSTALL_ROOT/$tool"
  state_file="$STATE_DIR/$tool.release"
  link="$BIN_DIR/$tool"
  mkdir -p "$tool_root"
  stage=$(mktemp -d "$tool_root/.stage.XXXXXX")
  STAGE_DIRS+=("$stage")
  metadata="$stage/release.json"

  curl_get "$GITEA_API_URL/repos/$GITEA_OWNER/$repo/releases/latest" "$metadata"
  release_fields=$(
    python3 - "$metadata" "$asset" "$checksum_asset" <<'PY'
import json, sys

path, binary_name, checksum_name = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    release = json.load(f)
assets = {item.get("name"): item.get("browser_download_url") for item in release.get("assets", [])}
missing = [name for name in (binary_name, checksum_name) if not assets.get(name)]
if missing:
    raise SystemExit("missing required release asset(s): " + ", ".join(missing))
tag = release.get("tag_name", "")
if any(ch in tag for ch in "\t\r\n"):
    raise SystemExit("invalid release tag")
print(tag, assets[binary_name], assets[checksum_name], sep="\t")
PY
  )
  IFS=$'\t' read -r tag binary_url checksum_url <<< "$release_fields"
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]] || die "$repo returned invalid tag: $tag"
  validate_download_url "$binary_url"
  validate_download_url "$checksum_url"

  curl_get "$checksum_url" "$stage/$checksum_asset"
  expected=$(
    python3 - "$stage/$checksum_asset" "$asset" <<'PY'
import re, sys

path, expected_name = sys.argv[1:]
with open(path, encoding="ascii") as f:
    lines = [line.strip() for line in f if line.strip()]
if len(lines) != 1:
    raise SystemExit("checksum file must contain exactly one non-empty line")
parts = lines[0].split()
if len(parts) != 2 or parts[1].lstrip("*") != expected_name:
    raise SystemExit("checksum filename mismatch")
digest = parts[0].lower()
if not re.fullmatch(r"[0-9a-f]{64}", digest):
    raise SystemExit("invalid sha256 digest")
print(digest)
PY
  )

  current_tag=''
  current_sha=''
  if [ -f "$state_file" ]; then
    read -r current_tag current_sha < "$state_file" || true
  fi
  if [ "$current_tag" = "$tag" ] && [ "$current_sha" = "$expected" ] && [ -x "$link" ]; then
    actual=$(sha256sum "$link" | awk '{print $1}')
    if [ "$actual" = "$expected" ]; then
      log "$tool is already current ($tag)"
      return 0
    fi
  fi

  downloaded="$stage/$asset"
  curl_get "$binary_url" "$downloaded"
  actual=$(sha256sum "$downloaded" | awk '{print $1}')
  [ "$actual" = "$expected" ] || die "$tool $tag checksum mismatch"
  chmod 0755 "$downloaded"
  version_output=$("$downloaded" version 2>/dev/null) || die "$tool $tag pre-install version check failed"
  [ "$version_output" = "$tool $tag" ] || die "$tool binary version does not match release tag $tag"

  final="$tool_root/$tag"
  if [ -e "$final" ]; then
    [ -x "$final/$asset" ] || die "$tool immutable release directory is incomplete: $final"
    actual=$(sha256sum "$final/$asset" | awk '{print $1}')
    [ "$actual" = "$expected" ] || die "$tool tag $tag already exists with a different digest"
  else
    mv "$stage" "$final"
    stage=''
  fi

  if [ -L "$link" ]; then
    old_target=$(readlink "$link")
  elif [ -e "$link" ]; then
    legacy_dir="$tool_root/legacy-$(date +%Y%m%d%H%M%S)"
    mkdir -p "$legacy_dir"
    mv "$link" "$legacy_dir/$tool"
    old_target="$legacy_dir/$tool"
  fi

  atomic_link "$final/$asset" "$link"
  version_output=$("$link" version 2>/dev/null) || version_output=''
  if [ "$version_output" != "$tool $tag" ]; then
    if [ -n "$old_target" ]; then
      atomic_link "$old_target" "$link"
    else
      rm -f -- "$link"
    fi
    die "$tool $tag post-install version check failed; previous version restored"
  fi

  state_tmp="$STATE_DIR/.$tool.release.$$"
  printf '%s %s\n' "$tag" "$expected" > "$state_tmp"
  mv -f -- "$state_tmp" "$state_file"
  log "deployed $tool $tag ($expected)"
}

for spec in "${TOOLS[@]}"; do
  IFS='|' read -r tool repo asset <<< "$spec"
  update_one "$tool" "$repo" "$asset"
done
