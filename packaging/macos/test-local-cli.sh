#!/usr/bin/env bash
# Disposable, nonprivileged real CLI/FSEvents integration. No cloud or user data.
set -euo pipefail
BIN="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
ROOT="$(mktemp -d /private/tmp/restic-cli-XXXXXX)"
DAEMON_PID=""
stop_daemon() {
  if [[ -n "$DAEMON_PID" ]]; then
    kill "$DAEMON_PID" 2>/dev/null || true
    wait "$DAEMON_PID" 2>/dev/null || true
    DAEMON_PID=""
  fi
}
cleanup() {
  local rc=$?
  stop_daemon
  if [[ "$rc" != 0 ]]; then
    cat "$ROOT/daemon.log" >&2 || true
    for log in "$ROOT"/backup-*.log; do [[ ! -f "$log" ]] || cat "$log" >&2; done
  fi
  rm -rf "$ROOT"
}
trap cleanup EXIT
cd "$ROOT"
unset RESTIC_REPOSITORY_FILE RESTIC_PASSWORD_FILE RESTIC_PASSWORD_COMMAND RESTIC_KEY_HINT
export RESTIC_REPOSITORY="$ROOT/repo"
export RESTIC_PASSWORD="disposable-ci-fixture"
export RESTIC_CACHE_DIR="$ROOT/cache"
mkdir -p src/clean/nested src/dirty
printf 'keep this\n' > src/clean/nested/keep
printf 'before\n' > src/dirty/edit
printf 'delete\n' > src/dirty/delete
printf 'excluded initially\n' > src/dirty/hidden.txt
ln src/dirty/edit src/clean/alias
"$BIN" init
start_daemon() {
  "$BIN" fseventsd --socket "$ROOT/d.sock" --journal "$ROOT/events.wal" --watch "$ROOT/src" --latency 100ms >>"$ROOT/daemon.log" 2>&1 &
  DAEMON_PID=$!
  for ((i=0;i<100;i++)); do
    if "$BIN" fseventsd status --socket "$ROOT/d.sock" | grep -q 'history_done=true'; then return 0; fi
    kill -0 "$DAEMON_PID"
    sleep 0.1
  done
  echo "daemon did not become ready" >&2; return 1
}
backup() {
  local label="$1"; shift
  "$BIN" backup -vv --index-cache-size 8 --use-fsevents --fsevents-autostart=false --fsevents-socket "$ROOT/d.sock" --exclude-tm-excluded=false "$@" src >"$ROOT/backup-$label.log" 2>&1
  cat "$ROOT/backup-$label.log"
}
verify() {
  local label="$1"
  "$BIN" check --read-data
  "$BIN" restore latest --target "$ROOT/restore-$label" --verify
  diff -r src "$ROOT/restore-$label/src"
  # Both names must restore the modified hardlinked file as a hardlink.
  test "$(stat -f '%i' "$ROOT/restore-$label/src/clean/alias")" = "$(stat -f '%i' "$ROOT/restore-$label/src/dirty/edit")"
}
start_daemon
backup initial --exclude '*.txt'
grep -Fq 'fsevents [full-scan-fallback]' "$ROOT/backup-initial.log"
# Force event-based invalidation to catch a same-size overwrite.
printf 'after!\n' > src/dirty/edit
rm src/dirty/delete
printf 'new\n' > src/dirty/new
sleep 1
backup live --exclude '*.txt'
grep -Fq 'fsevents [live-daemon]' "$ROOT/backup-live.log"
# Do not stop at a repository check: restore and compare the source bytes.
"$BIN" restore latest --target "$ROOT/restore-excluded" --verify
test ! -e "$ROOT/restore-excluded/src/dirty/hidden.txt"
cmp src/dirty/edit "$ROOT/restore-excluded/src/dirty/edit"
cmp src/clean/alias "$ROOT/restore-excluded/src/clean/alias"
test ! -e "$ROOT/restore-excluded/src/dirty/delete"
stop_daemon
printf 'offline mutation\n' > src/clean/nested/keep
sleep 1
start_daemon
backup restarted --exclude '*.txt'
grep -Eq 'compact index cache: [1-9][0-9]* hits' "$ROOT/backup-restarted.log"
grep -Eq 'fsevents \[(interrupted-daemon|full-scan-fallback)\]' "$ROOT/backup-restarted.log"
"$BIN" restore latest --target "$ROOT/restore-restarted" --verify
cmp src/clean/nested/keep "$ROOT/restore-restarted/src/clean/nested/keep"
# Changed selection must rebuild, even if no event touched the excluded file.
backup changed-selection
grep -Fq 'fsevents [full-scan-fallback]' "$ROOT/backup-changed-selection.log"
verify final
stop_daemon
printf 'disk history edit\n' > src/dirty/new
sleep 1
backup disk
grep -Eq 'fsevents \[(disk-history|full-scan-fallback)\]' "$ROOT/backup-disk.log"
verify disk
echo "REAL CLI BACKUP/RESTORE PASSED"
