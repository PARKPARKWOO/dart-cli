#!/usr/bin/env bash
# wy9295 user systemd에 release updater, DART sync timer, cache server를 설치한다.
set -euo pipefail
umask 077

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
TARGET_HOME="${DART_TOOLS_HOME:-$HOME}"
LIBEXEC_DIR="$TARGET_HOME/.local/libexec/dart-tools"
CONFIG_DIR="$TARGET_HOME/.config/dart-tools"
STATE_DIR="$TARGET_HOME/.local/state/dart-tools"
UNIT_DIR="$TARGET_HOME/.config/systemd/user"
TOKEN_FILE="${GITEA_TOKEN_FILE:-$CONFIG_DIR/gitea-token}"
KEY_FILE="${OPENDART_KEY_FILE:-$TARGET_HOME/.opendart_key}"
SERVE_BIND="${OPENDART_SERVE_BIND:-10.10.111.209}"
SERVE_PORT="${OPENDART_SERVE_PORT:-8091}"
DRY_RUN="${DART_TOOLS_INSTALL_DRY_RUN:-0}"

die() { echo "install-user-services: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"; }

for cmd in install python3 curl; do need "$cmd"; done
[ -s "$TOKEN_FILE" ] && [ ! -L "$TOKEN_FILE" ] || die "create a non-empty regular token file first: $TOKEN_FILE"
[ -s "$KEY_FILE" ] && [ ! -L "$KEY_FILE" ] || die "create a non-empty regular DART key file first: $KEY_FILE"
chmod 0600 "$TOKEN_FILE" "$KEY_FILE"

mkdir -p "$LIBEXEC_DIR" "$CONFIG_DIR" "$STATE_DIR" "$UNIT_DIR" "$TARGET_HOME/bin" "$TARGET_HOME/opendart-cache"
install -m 0755 "$SCRIPT_DIR/update-tools.sh" "$LIBEXEC_DIR/update-tools.sh"
install -m 0755 "$SCRIPT_DIR/sync-run.sh" "$LIBEXEC_DIR/sync-run.sh"
install -m 0755 "$SCRIPT_DIR/serve-cache.sh" "$LIBEXEC_DIR/serve-cache.sh"
install -m 0644 "$SCRIPT_DIR/systemd/"*.service "$SCRIPT_DIR/systemd/"*.timer "$UNIT_DIR/"

ENV_TMP="$CONFIG_DIR/.environment.$$"
printf '%s\n' \
  "GITEA_API_URL=http://127.0.0.1:8086/api/v1" \
  "GITEA_DOWNLOAD_ORIGIN=http://10.10.111.209:8086" \
  "GITEA_OWNER=hd-editor" \
  "GITEA_TOKEN_FILE=$TOKEN_FILE" \
  "DART_TOOLS_INSTALL_ROOT=$TARGET_HOME/.local/lib/dart-tools" \
  "DART_TOOLS_BIN_DIR=$TARGET_HOME/bin" \
  "DART_TOOLS_STATE_DIR=$STATE_DIR" \
  "OPENDART_BIN=$TARGET_HOME/bin/opendart" \
  "OPENDART_KEY_FILE=$KEY_FILE" \
  "OPENDART_CACHE_DIR=$TARGET_HOME/opendart-cache" \
  "OPENDART_SYNC_LOG=$TARGET_HOME/opendart-sync.log" \
  "OPENDART_SERVE_BIND=$SERVE_BIND" \
  "OPENDART_SERVE_PORT=$SERVE_PORT" > "$ENV_TMP"
mv -f "$ENV_TMP" "$CONFIG_DIR/environment"
chmod 0600 "$CONFIG_DIR/environment"

if [ "$DRY_RUN" = 1 ]; then
  echo "install-user-services: dry-run files installed under $TARGET_HOME"
  exit 0
fi

need systemctl
systemctl --user daemon-reload
systemctl --user start dart-tools-update.service
"$TARGET_HOME/bin/opendart" version
"$TARGET_HOME/bin/nw" version
systemctl --user enable --now dart-tools-update.timer opendart-sync.timer
systemctl --user enable --now opendart-cache.service

if command -v crontab >/dev/null 2>&1; then
  CURRENT_CRON=$(crontab -l 2>/dev/null || true)
  if printf '%s\n' "$CURRENT_CRON" | grep -Eq 'dart-deploy/(sync-run|serve-cache)\.sh'; then
    BACKUP="$STATE_DIR/crontab.before-systemd.$(date +%Y%m%d%H%M%S)"
    printf '%s\n' "$CURRENT_CRON" > "$BACKUP"
    FILTERED_CRON=$(printf '%s\n' "$CURRENT_CRON" | grep -Ev 'dart-deploy/(sync-run|serve-cache)\.sh' || true)
    printf '%s\n' "$FILTERED_CRON" | crontab -
    echo "install-user-services: removed legacy dart cron lines; backup=$BACKUP"
  fi
fi

if command -v loginctl >/dev/null 2>&1; then
  LINGER=$(loginctl show-user "${USER:-$(id -un)}" -p Linger --value 2>/dev/null || true)
  if [ "$LINGER" != yes ]; then
    echo "WARNING: run once as an administrator so user services survive logout:" >&2
    echo "  sudo loginctl enable-linger ${USER:-$(id -un)}" >&2
  fi
fi

systemctl --user --no-pager status dart-tools-update.timer opendart-sync.timer opendart-cache.service
