#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$GITHUB_REF" = refs/heads/test/apfs-replication-coverage-20261227
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$RUNNER_OS/$RUNNER_ARCH" = macOS/ARM64
test "$(id -u)" -ne 0
test -n "$RUNNER_TEMP"
export SCENARIO=chain LAB_CHAIN_STEPS=24
python3 -c 'import sys;print("HARNESS_PYTHON",sys.version);assert sys.version_info>=(3,13)'
lab=candidate/packaging/macos/replication
cp "$lab/rolling.py" "$lab/chain.py"
volume=/Volumes/DeltaLabSource
test ! -e "$volume" && test ! -L "$volume" || exit 1
container=$(diskutil info -plist /System/Volumes/Data | plutil -extract APFSContainerReference raw -)
[[ "$container" =~ ^disk[0-9]+$ ]]
sudo -n diskutil apfs addVolume "$container" APFS DeltaLabSource -quota 2g
test -d "$volume" && test ! -L "$volume" || exit 1
test "$(diskutil info -plist "$volume" | plutil -extract MountPoint raw -)" = "$volume"
sudo -n diskutil enableOwnership "$volume"
ROLLING_UUID=$(diskutil info -plist "$volume" | plutil -extract VolumeUUID raw -)
[[ "$ROLLING_UUID" =~ ^[a-fA-F0-9-]{36}$ ]]
export ROLLING_UUID
bash "$lab/shadow.sh"
log="$RUNNER_TEMP/native-results/result.log"
test "$(grep -c '^ADVANCED ' "$log")" -eq 25
test "$(grep -c '^RESTORE indexed ' "$log")" -eq 24
test "$(grep -c '^RESTORE forced ' "$log")" -eq 24
grep -q '^--- PASS: TestShadowChain' "$log"
echo "ROLLING_VERIFIED steps=24 restores=48 candidate=$CANDIDATE"
