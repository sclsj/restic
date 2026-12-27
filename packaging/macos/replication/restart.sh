#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$RUNNER_ARCH" = ARM64
test "$RUNNER_OS" = macOS
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$GITHUB_REF" = refs/heads/test/apfs-replication-overnight-20261227
sw_vers
# No fault switches in the shipped sources. Omit one old inventory row
# in memory only. Fail a save just before writing the repository snapshot.
python3 - <<'PY'
from pathlib import Path
import os,json
root=Path(os.environ["RUNNER_TEMP"])
overlay={}
for path,anchor,injection in [
 ("internal/apfs/snapshot_darwin.go","if err := verifyPersistentSnapshot(before, cfg.ExistingName, cfg.ExistingUUID)",
  'if cfg.BorrowExisting && os.Getenv("TEST_REPLICA_FAULT")=="inventory" { delete(before,cfg.ExistingName) }'),
 ("internal/archiver/archiver.go","id, err := data.SaveSnapshot(ctx, arch.Repo, sn)",
  'if os.Getenv("TEST_REPLICA_FAULT")=="publish" { return nil, restic.ID{}, nil, fmt.Errorf("injected snapshot publication failure") }')]:
    original=Path(path).resolve()
    dest=root/original.name
    source=original.read_text()
    assert source.count(anchor)==1
    dest.write_text(source.replace(anchor,injection+"\n\t"+anchor))
    overlay[str(original)]=str(dest)
(root/"faults.json").write_text(json.dumps({"Replace":overlay}))
PY
cli="$RUNNER_TEMP/fault-CLI"
go build -overlay "$RUNNER_TEMP/faults.json" -o "$cli" ./cmd/restic
sudo -n launchctl enable system/com.apple.backupd
sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
sudo -n launchctl kickstart system/com.apple.backupd
work=$(mktemp -d /private/tmp/replica-restart.XXXXXXXX)
cd "$work"
mkdir src cache
echo original >src/a
ln src/a src/link
echo stable >src/b
run() {
  sudo -n env RESTIC_PASSWORD=synthetic TEST_REPLICA_FAULT="$fault" "$cli" --cache-dir "$work/cache" -r "$work/repo" "$@"
}
backup() {
  sleep 2
  run backup --use-fs-snapshot --one-file-system --apfs-replication-diff --no-scan --storage-profile none "$work/src"
}
state() {
  sudo -n find cache -type f -name 'restic-replication-*' -exec shasum -a 256 '{}' + | sort
}
restore() {
  run restore latest --target "$work/$1" --verify
  sudo -n cmp "$work/$1$work/src/a" "$2"
  sudo -n /bin/bash -c 'test "$1" -ef "$2"' _ "$work/$1$work/src/link" "$work/$1$work/src/a"
}
fault=
run init
backup
state >before.txt
test "$(wc -l <before.txt)" -eq 2
echo before-failure >src/a
cp src/a expected
fault=publish
set +e
backup 2>&1 | tee failure.log
rc=${PIPESTATUS[0]}
set -e
test "$rc" -ne 0
grep -q 'replication: guarded walk' failure.log
grep -q 'injected snapshot publication failure' failure.log
state | cmp - before.txt
run snapshots --json | python3 -c 'import sys,json; assert len(json.load(sys.stdin))==1'
echo FAILED_PUBLISH_PRESERVED_PARENT
fault=
echo after-failure-live >src/a
backup 2>&1 | tee resume.log
grep -q 'resume: restored checkpoint' resume.log
grep -q 'replication fallback: no parent reuse or mapping publication' resume.log
state | cmp - before.txt
restore resumed expected
echo RESUME_FROZEN_SOURCE_OK
backup 2>&1 | tee stale.log
grep -q 'replication fallback: forced reread (absent or incompatible authenticated parent mapping)' stale.log
restore rebuilt src/a
echo STALE_PARENT_REBUILT
echo lost-view >src/a
fault=inventory
backup 2>&1 | tee inventory.log
grep -q 'replication fallback: forced reread .*missing from inventory' inventory.log
restore lost src/a
echo MISSING_SNAPSHOT_REBUILT
fault=
echo healthy >src/a
backup 2>&1 | tee healthy.log
grep -q 'replication: guarded walk' healthy.log
if grep -q 'replication fallback' healthy.log; then exit 1; fi
restore final src/a
run check --read-data
echo RESTART_OK
