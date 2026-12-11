#!/usr/bin/env bash
# Privileged, disposable comparison of TWO real APFS source snapshots.
# No existing repositories, no cloud, no automatic snapshot deletion.
set -euo pipefail
if [[ "$(id -u)" != 0 ]]; then
  echo "Run explicitly with sudo after approving creation of local Time Machine snapshots." >&2
  exit 1
fi
BIN="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
ROOT="$(mktemp -d /private/tmp/restic-snapshot-diff-XXXXXX)"
cleanup() {
  local rc=$?
  if [[ "$rc" != 0 ]]; then
    for log in "$ROOT"/backup-*.log; do [[ ! -f "$log" ]] || cat "$log" >&2; done
    echo "Failed fixture retained: $ROOT" >&2
    return
  fi
  rm -rf "$ROOT"
}
trap cleanup EXIT
cd "$ROOT"
# Strip inherited repository/backend options before selecting our fixture.
while IFS='=' read -r k _; do
  case "$k" in RESTIC_*) unset "$k" ;; esac
done < <(env)
export RESTIC_REPOSITORY="$ROOT/repo"
export RESTIC_PASSWORD="disposable-snapshot-diff-test"
export RESTIC_CACHE_DIR="$ROOT/cache"
mkdir -p src/clean/nested src/dirty
printf 'unchanged\n' > src/clean/nested/keep
printf 'before\n' > src/dirty/edit
printf 'remove\n' > src/dirty/remove
printf 'old exclusion\n' > src/dirty/hidden.txt
"$BIN" init
backup() {
  local label="$1"; shift
  "$BIN" backup --use-fs-snapshot --apfs-snapshot-diff --use-fsevents=false --resume=false --no-scan --exclude-tm-excluded=false "$@" src >"$ROOT/backup-$label.log" 2>&1
  cat "$ROOT/backup-$label.log"
}
backup first --exclude '*.txt'
sleep 2
printf 'after!\n' > src/dirty/edit
rm src/dirty/remove
printf 'new\n' > src/dirty/add
backup second --exclude '*.txt'
grep -Fq 'apfs [snapshot-diff]' "$ROOT/backup-second.log"
grep -Eq 'apfs tree cache: [1-9][0-9]* hits' "$ROOT/backup-second.log"
"$BIN" restore latest --target "$ROOT/restore-second" --verify
cmp src/clean/nested/keep "$ROOT/restore-second/src/clean/nested/keep"
cmp src/dirty/edit "$ROOT/restore-second/src/dirty/edit"
cmp src/dirty/add "$ROOT/restore-second/src/dirty/add"
test ! -e "$ROOT/restore-second/src/dirty/remove"
test ! -e "$ROOT/restore-second/src/dirty/hidden.txt"
sleep 2
"$BIN" snapshots --json > "$ROOT/snapshots-before-noop.json"
backup noop --exclude '*.txt' --skip-if-unchanged
grep -Fq 'apfs: refreshed local snapshot baseline for unchanged repository tree' "$ROOT/backup-noop.log"
"$BIN" snapshots --json > "$ROOT/snapshots-after-noop.json"
cmp "$ROOT/snapshots-before-noop.json" "$ROOT/snapshots-after-noop.json"
sleep 2
backup changed-selection
if grep -Fq 'apfs [snapshot-diff]' "$ROOT/backup-changed-selection.log"; then
  echo "Changed selection improperly authorized an old source" >&2
  exit 1
fi
"$BIN" restore latest --target "$ROOT/restore-final" --verify
diff -r src "$ROOT/restore-final/src"
"$BIN" check --read-data
echo "REAL LOCAL APFS SNAPSHOT DIFF PASSED"
