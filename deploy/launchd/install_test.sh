#!/bin/bash
set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
installer="$script_dir/install.sh"
tmp="$(mktemp -d "${TMPDIR:-/tmp}/opendart-launchd-test.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

binary_dir="$tmp/Tool & Research"
binary="$binary_dir/opendart<daily>"
log_dir="$tmp/Logs & State"
output="$tmp/generated.plist"
mkdir -p "$binary_dir"
printf '%s\n' '#!/bin/sh' 'if [ "$1" = "sync" ] && [ "$2" = "--help" ]; then exit 0; fi' 'exit 1' > "$binary"
chmod 0755 "$binary"
resolved_binary="$(cd -P -- "$binary_dir" && pwd)/$(basename -- "$binary")"

"$installer" --output "$output" --binary "$binary" --log-dir "$log_dir" >/dev/null
/usr/bin/plutil -lint "$output" >/dev/null

assert_plist() {
    local key="$1"
    local expected="$2"
    local actual
    actual="$(/usr/bin/plutil -extract "$key" raw -n "$output")"
    if [[ "$actual" != "$expected" ]]; then
        echo "assertion failed for $key: want '$expected', got '$actual'" >&2
        exit 1
    fi
}

assert_plist Label "com.hecto.opendart-sync"
assert_plist RunAtLoad "true"
assert_plist StartCalendarInterval.Hour "7"
assert_plist StartCalendarInterval.Minute "30"
assert_plist ProgramArguments.0 "/usr/bin/caffeinate"
assert_plist ProgramArguments.1 "-i"
assert_plist ProgramArguments.2 "$resolved_binary"
assert_plist ProgramArguments.3 "sync"
assert_plist ProgramArguments.4 "run"
assert_plist StandardOutPath "$log_dir/daily-sync.stdout.log"
assert_plist StandardErrorPath "$log_dir/daily-sync.stderr.log"

dry_run="$tmp/dry-run.plist"
"$installer" --dry-run --binary "$binary" --log-dir "$log_dir" > "$dry_run"
/usr/bin/plutil -lint "$dry_run" >/dev/null

old_binary="$tmp/opendart-old"
printf '%s\n' '#!/bin/sh' 'exit 1' > "$old_binary"
chmod 0755 "$old_binary"
if "$installer" --output "$tmp/old.plist" --binary "$old_binary" --log-dir "$log_dir" >/dev/null 2>&1; then
    echo "installer accepted a binary without the sync command" >&2
    exit 1
fi

echo "launchd installer tests passed"
