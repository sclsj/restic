#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$RUNNER_ARCH" = ARM64
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$GITHUB_REF" = refs/heads/test/apfs-replication-overnight-20261227
sw_vers
cli="$RUNNER_TEMP/replica"
go build -o "$cli" ./cmd/restic
go test -count=1 -run '^(TestReplication|TestNative|TestAuthenticatedAPFSDiffBaseline)' ./internal/apfs ./internal/archiver ./cmd/restic ./internal/repository
sudo -n launchctl enable system/com.apple.backupd
sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
sudo -n launchctl kickstart system/com.apple.backupd
work=$(mktemp -d /private/tmp/replica.XXXXXXXX)
cd "$work"
mkdir src cache
echo original >src/a
ln src/a src/link
echo unchanged >src/b
run() {
  sudo -n env RESTIC_PASSWORD=synthetic "$cli" --cache-dir "$work/cache" -r "$work/repo" "$@"
}
backup() {
  sleep 2
  run backup --use-fs-snapshot --one-file-system --apfs-replication-diff --no-scan --storage-profile none "$@" "$work/src"
}
run init
backup
echo replacement >src/a
backup 2>&1 | tee changed.log
grep 'replication: guarded walk' changed.log
! grep 'replication fallback' changed.log || exit 1
run restore latest --target "$work/out" --verify
sudo -n cmp "$work/out$work/src/a" src/a
sudo -n /bin/bash -c 'test "$1" -ef "$2"' _ "$work/out$work/src/link" "$work/out$work/src/a"
sudo -n find cache -name '*.owners' -exec sh -c 'printf x >> "$1"' _ {} \;
backup 2>&1 | tee broken.log
grep 'replication fallback' broken.log
backup 2>&1 | tee rebuilt.log
grep 'replication: guarded walk' rebuilt.log
backup --exclude '**/b' 2>&1 | tee selection.log
grep -E 'replication fallback|replication: full seed' selection.log
run check --read-data
echo REPLICATION_CLI_OK
