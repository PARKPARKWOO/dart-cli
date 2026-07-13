#!/bin/bash
set -euo pipefail

label="com.hecto.opendart-sync"
script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
template="$script_dir/$label.plist.tmpl"

usage() {
    cat <<'EOF'
Usage:
  install.sh install [--binary PATH] [--log-dir PATH]
  install.sh --output PATH [--binary PATH] [--log-dir PATH]
  install.sh --dry-run [--binary PATH] [--log-dir PATH]

Modes:
  install       Generate ~/Library/LaunchAgents/com.hecto.opendart-sync.plist,
                replace a loaded user agent safely, and bootstrap it.
  --output      Generate and validate a plist only; never calls launchctl.
  --dry-run     Write the generated plist to stdout; never calls launchctl.

The install mode must be named explicitly. Running this script without a mode
does not modify launchd.
EOF
}

die() {
    echo "error: $*" >&2
    exit 2
}

absolute_executable() {
    local candidate="$1"
    local resolved=""

    if [[ "$candidate" != */* ]]; then
        resolved="$(command -v -- "$candidate" 2>/dev/null || true)"
        [[ -n "$resolved" ]] || die "executable not found: $candidate"
        candidate="$resolved"
    fi
    [[ -x "$candidate" && ! -d "$candidate" ]] || die "not an executable file: $candidate"

    if command -v realpath >/dev/null 2>&1; then
        resolved="$(realpath "$candidate")"
    else
        local dir
        dir="$(cd -P -- "$(dirname -- "$candidate")" && pwd)"
        resolved="$dir/$(basename -- "$candidate")"
    fi
    [[ "$resolved" == /* ]] || die "could not resolve an absolute binary path: $candidate"
    printf '%s\n' "$resolved"
}

validate_sync_binary() {
    local binary="$1"
    if ! "$binary" sync --help >/dev/null 2>&1; then
        die "binary does not provide 'opendart sync': $binary"
    fi
}

render_plist() {
    local target="$1"
    local binary="$2"
    local log_dir="$3"

    cp "$template" "$target"
    # plutil treats a numeric terminal key path as an array insertion even for
    # -replace. Remove the placeholder first, then insert the resolved value at
    # the same index. Passing it as a dedicated argv keeps XML characters safe.
    /usr/bin/plutil -remove ProgramArguments.2 "$target"
    /usr/bin/plutil -insert ProgramArguments.2 -string "$binary" "$target"
    /usr/bin/plutil -replace StandardOutPath -string "$log_dir/daily-sync.stdout.log" "$target"
    /usr/bin/plutil -replace StandardErrorPath -string "$log_dir/daily-sync.stderr.log" "$target"
    /usr/bin/plutil -lint "$target" >/dev/null
    chmod 0644 "$target"
}

render_atomic() {
    local destination="$1"
    local binary="$2"
    local log_dir="$3"
    local parent tmp

    parent="$(dirname -- "$destination")"
    mkdir -p "$parent"
    tmp="$(mktemp "$parent/.$label.XXXXXX")"
    if ! render_plist "$tmp" "$binary" "$log_dir"; then
        rm -f "$tmp"
        return 1
    fi
    if ! mv -f "$tmp" "$destination"; then
        rm -f "$tmp"
        return 1
    fi
}

mode=""
binary_arg="opendart"
log_dir="${HOME}/.local/state/opendart/logs"
output=""

while [[ $# -gt 0 ]]; do
    case "$1" in
        install)
            [[ -z "$mode" ]] || die "choose exactly one mode"
            mode="install"
            shift
            ;;
        --dry-run)
            [[ -z "$mode" ]] || die "choose exactly one mode"
            mode="dry-run"
            shift
            ;;
        --output)
            [[ -z "$mode" ]] || die "choose exactly one mode"
            [[ $# -ge 2 ]] || die "--output requires a path"
            mode="output"
            output="$2"
            shift 2
            ;;
        --binary)
            [[ $# -ge 2 ]] || die "--binary requires a path"
            binary_arg="$2"
            shift 2
            ;;
        --log-dir)
            [[ $# -ge 2 ]] || die "--log-dir requires a path"
            log_dir="$2"
            shift 2
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            die "unknown argument: $1"
            ;;
    esac
done

[[ -n "$mode" ]] || {
    usage >&2
    exit 2
}
[[ -f "$template" ]] || die "template not found: $template"
[[ "$log_dir" == /* ]] || die "--log-dir must be an absolute path"

binary="$(absolute_executable "$binary_arg")"
validate_sync_binary "$binary"

case "$mode" in
    dry-run)
        dry_dir="$(mktemp -d "${TMPDIR:-/tmp}/opendart-launchd.XXXXXX")"
        trap 'rm -rf "$dry_dir"' EXIT
        dry_plist="$dry_dir/$label.plist"
        render_plist "$dry_plist" "$binary" "$log_dir"
        cat "$dry_plist"
        ;;
    output)
        [[ -n "$output" ]] || die "--output requires a path"
        render_atomic "$output" "$binary" "$log_dir"
        printf '%s\n' "$output"
        ;;
    install)
        agent_dir="$HOME/Library/LaunchAgents"
        destination="$agent_dir/$label.plist"
        mkdir -p "$agent_dir"
        stage="$(mktemp "$agent_dir/.$label.XXXXXX")"
        backup=""
        had_previous=false
        was_loaded=false
        trap 'rm -f "$stage" "${backup:-}"' EXIT
        render_plist "$stage" "$binary" "$log_dir"

        /usr/bin/install -d -m 0700 "$log_dir"
        /usr/bin/touch "$log_dir/daily-sync.stdout.log" "$log_dir/daily-sync.stderr.log"
        chmod 0600 "$log_dir/daily-sync.stdout.log" "$log_dir/daily-sync.stderr.log"

        domain="gui/$(id -u)"
        if [[ -f "$destination" ]]; then
            backup="$(mktemp "$agent_dir/.$label.backup.XXXXXX")"
            cp -p "$destination" "$backup"
            had_previous=true
        fi
        if /bin/launchctl print "$domain/$label" >/dev/null 2>&1; then
            was_loaded=true
            /bin/launchctl bootout "$domain/$label"
        fi
        if ! mv -f "$stage" "$destination"; then
            if [[ "$was_loaded" == true && "$had_previous" == true ]]; then
                /bin/launchctl bootstrap "$domain" "$destination" || true
            fi
            die "could not replace $destination"
        fi
        if ! /bin/launchctl bootstrap "$domain" "$destination"; then
            rm -f "$destination"
            if [[ "$had_previous" == true ]]; then
                mv -f "$backup" "$destination"
                backup=""
            fi
            if [[ "$was_loaded" == true && "$had_previous" == true ]]; then
                if ! /bin/launchctl bootstrap "$domain" "$destination"; then
                    die "new bootstrap failed and the previous agent could not be restored"
                fi
            fi
            die "new bootstrap failed; previous plist/load state restored"
        fi
        rm -f "${backup:-}"
        trap - EXIT
        echo "installed $label from $destination"
        ;;
esac
