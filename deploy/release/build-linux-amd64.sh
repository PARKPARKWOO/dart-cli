#!/usr/bin/env bash
# 태그와 일치하는 opendart Linux amd64 binary + checksum을 재현 가능하게 만든다.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"

TAG="${1:-$(git describe --exact-match --tags HEAD 2>/dev/null || true)}"
OUT_DIR="${2:-$ROOT/dist}"
ASSET=opendart-linux-amd64

[[ "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]] || {
  echo "build-linux-amd64: pass a semver tag such as v0.2.2" >&2
  exit 1
}
[ -z "$(git status --porcelain)" ] || {
  echo "build-linux-amd64: working tree must be clean" >&2
  exit 1
}
HEAD_SHA=$(git rev-parse HEAD)
TAG_SHA=$(git rev-parse "$TAG^{commit}" 2>/dev/null || true)
[ "$HEAD_SHA" = "$TAG_SHA" ] || {
  echo "build-linux-amd64: tag $TAG does not point at HEAD" >&2
  exit 1
}

command -v go >/dev/null 2>&1 || { echo "build-linux-amd64: go not found" >&2; exit 1; }
command -v sha256sum >/dev/null 2>&1 || { echo "build-linux-amd64: sha256sum not found" >&2; exit 1; }
mkdir -p "$OUT_DIR"
TMP_BINARY=$(mktemp "$OUT_DIR/.${ASSET}.XXXXXX")
TMP_SUM=$(mktemp "$OUT_DIR/.${ASSET}.sha256.XXXXXX")
trap 'rm -f "$TMP_BINARY" "$TMP_SUM"' EXIT

go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$TAG" -o "$TMP_BINARY" .
chmod 0755 "$TMP_BINARY"

if [ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" = linux/amd64 ]; then
  [ "$("$TMP_BINARY" version)" = "opendart $TAG" ] || {
    echo "build-linux-amd64: binary version mismatch" >&2
    exit 1
  }
fi

DIGEST=$(sha256sum "$TMP_BINARY" | awk '{print $1}')
printf '%s  %s\n' "$DIGEST" "$ASSET" > "$TMP_SUM"
mv -f "$TMP_BINARY" "$OUT_DIR/$ASSET"
mv -f "$TMP_SUM" "$OUT_DIR/$ASSET.sha256"
trap - EXIT

echo "$OUT_DIR/$ASSET"
echo "$OUT_DIR/$ASSET.sha256"
