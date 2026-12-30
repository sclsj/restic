#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$RUNNER_OS/$RUNNER_ARCH" = macOS/ARM64
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$GITHUB_REF" = refs/heads/test/apfs-replication-coverage-20261227
test "$(id -u)" -ne 0
sw_vers
work=$(mktemp -d /private/tmp/idx-cli.XXXXXXXX)
go build -o "$work/restic" ./cmd/restic
# Only the second binary contains the oracle pin and abrupt-exit hooks.
python3 - <<'PY'
from pathlib import Path
def replace(file, token, body):
    p=Path("cmd/restic",file)
    s=p.read_text()
    assert s.count(token)==1,token
    p.write_text(s.replace(token,body+token))
meter = Path("packaging/macos/replication/measure.go.txt").read_text()
Path("cmd/restic/index_meter_darwin.go").write_text(meter.replace("package archiver","package main"))
replace("cmd_backup.go","var success atomic.Bool",'''
    if opts.APFSIndexed && os.Getenv("LAB_STEP")!="" {
        measure:=repStart()
        defer measure.end("cli",os.Getenv("LAB_LIST"),os.Getenv("LAB_STEP"))
    }
    ''')
replace("cmd_backup.go","apfsHandle, err = apfs.CreateOrResumeSnapshot",'''
        if name:=os.Getenv("LAB_USE_SNAPSHOT"); name!="" {
            resumeSnapName, resumeSnapUUID = name, os.Getenv("LAB_USE_UUID")
        }
        ''')
replace("cmd_backup.go","targetFS = view",'''
        if opts.APFSIndexed { view.CollectOwners=true }
        ''')
replace("indexed_backup.go","id, summary, err := pass.Archive",'''
    if os.Getenv("LAB_EXIT")=="before" { os.Exit(73) }
    ''')
replace("indexed_backup.go",'if err := s.repo.StoreAPFSDiffBaseline', '''
    if os.Getenv("LAB_EXIT")=="between" {
        fmt.Fprintln(os.Stderr,"LAB_AMBIGUOUS",head.Parent,head.Tree,head.Name,head.UUID)
        os.Exit(74)
    }
    ''')
replace("indexed_backup_darwin.go","s.policy.ForkMatches = s.sameFrozenFork",'''
    if os.Getenv("LAB_LIST")=="yes" { return nil }
    ''')
PY
go build -o "$work/instrumented" ./cmd/restic
if [[ "$SCENARIO" == data-* ]]; then
  volume=/System/Volumes/Data
  uuid=$(diskutil info -plist "$volume" | plutil -extract VolumeUUID raw -)
  [[ "$uuid" =~ ^[a-fA-F0-9-]{36}$ ]]
  sudo -n launchctl enable system/com.apple.backupd
  sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
  sudo -n launchctl kickstart system/com.apple.backupd
  sudo -n env RESTIC_EPHEMERAL_MAC=1 RESTIC_PASSWORD=synthetic HOSTED_VOLUME="$uuid" GITHUB_ACTIONS=true GOMEMLIMIT=3GiB GOMAXPROCS=4 "$(command -v python3)" -u packaging/macos/replication/cli/process.py "$work" "$SCENARIO"
  exit 0
fi
volume=/Volumes/DeltaLabSource
test ! -e "$volume" && test ! -L "$volume" || exit 1
container=$(diskutil info -plist /System/Volumes/Data | plutil -extract APFSContainerReference raw -)
[[ "$container" =~ ^disk[0-9]+$ ]]
sudo -n diskutil apfs addVolume "$container" APFS DeltaLabSource -quota 2g
test "$(diskutil info -plist "$volume" | plutil -extract MountPoint raw -)" = "$volume"
sudo -n diskutil enableOwnership "$volume"
uuid=$(diskutil info -plist "$volume" | plutil -extract VolumeUUID raw -)
[[ "$uuid" =~ ^[a-fA-F0-9-]{36}$ ]]
sudo -n launchctl enable system/com.apple.backupd
sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
sudo -n launchctl kickstart system/com.apple.backupd
if sudo -n tmutil isexcluded "$volume" | grep -Fq '[Excluded]'; then
  sudo -n tmutil removeexclusion -v "$volume"
fi
if [[ "$SCENARIO" = mutations ]]; then
  fixture=regression-fixture/packaging/macos
  cp "$fixture/profiles/mutations.py" "$work/mutations.py"
  clang -O2 -dynamiclib -framework CoreServices -framework CoreFoundation "$fixture/mapping-probe.c" -o "$work/mapping.dylib"
fi
sudo -n env RESTIC_EPHEMERAL_MAC=1 RESTIC_PASSWORD=synthetic HOSTED_VOLUME="$uuid" GITHUB_ACTIONS=true "$(command -v python3)" -u packaging/macos/replication/cli/process.py "$work" "$SCENARIO"
