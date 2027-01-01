#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT/$RUNNER_OS/$RUNNER_ARCH" = github-hosted/macOS/ARM64
test "$GITHUB_REPOSITORY/$GITHUB_REF_NAME" = sclsj/restic/test/macos-hybrid-20270101
test "$(id -u)" -ne 0
test "$(git -C fixtures rev-parse HEAD)" = "$FIXTURES"
lab="$PWD/packaging/macos/hybrid"
mkdir "$RUNNER_TEMP/report"
sw_vers
python3 "$lab/overlay.py" "$RUNNER_TEMP/overlay"
GOARCH=arm64 CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=12.0 go build -overlay "$RUNNER_TEMP/overlay/overlay.json" -buildvcs=false -trimpath -o "$RUNNER_TEMP/hybrid" ./cmd/restic
clang -O2 -dynamiclib "$lab/../replication/v3-scale/meter.c" -o "$RUNNER_TEMP/meter.dylib"
clang -O2 -Wall -Wextra -Werror -dynamiclib "$lab/writers.c" -framework CoreServices -framework CoreFoundation -o "$RUNNER_TEMP/writers.dylib"
if [[ "$SCENARIO" == extended ]]; then
    clang -O2 overnight/packaging/macos/replication/io.c -o "$RUNNER_TEMP/darwin-io"
fi
state=/Volumes/ResticV3Bench
test ! -e "$state" && test ! -L "$state" || exit 1
container=$(diskutil info -plist /System/Volumes/Data | plutil -extract APFSContainerReference raw -)
[[ "$container" =~ ^disk[0-9]+$ ]]
sudo -n diskutil apfs addVolume "$container" APFS ResticV3Bench
test "$(diskutil info -plist "$state" | plutil -extract MountPoint raw -)" = "$state"
sudo -n diskutil enableOwnership "$state"
uuid=$(diskutil info -plist "$state" | plutil -extract VolumeUUID raw -)
[[ "$uuid" =~ ^[a-fA-F0-9-]{36}$ ]]
sudo -n launchctl enable system/com.apple.backupd
sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
sudo -n launchctl kickstart system/com.apple.backupd
sudo -n env RUNNER_ENVIRONMENT=github-hosted GITHUB_ACTIONS=true RESTIC_EPHEMERAL_MAC=1 RUNNER_TEMP="$RUNNER_TEMP" STATE_UUID="$uuid" \
  MEASURED_MINUTES=359 MEASURED_SCALE=volume MATRIX_VERIFY="$PWD/packaging/macos/check-darwin-metadata.py" \
  MUTATION_VERIFIER="$PWD/fixtures/packaging/macos/profiles/verify_mutations.py" \
  "$(command -v python3)" -u "$lab/driver.py" "$SCENARIO"
