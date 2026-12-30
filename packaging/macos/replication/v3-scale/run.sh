#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT/$RUNNER_OS/$RUNNER_ARCH" = github-hosted/macOS/ARM64
test "$GITHUB_REPOSITORY/$GITHUB_REF_NAME" = sclsj/restic/test/apfs-replication-coverage-20261227
test "$(id -u)" -ne 0
test "$SCENARIO" = pilot || test "$SCENARIO" = short || test "$SCENARIO" = long
test "$(git -C fixtures rev-parse HEAD)" = "$FIXTURES"
test "$(git -C code rev-parse HEAD)" = "$V3"
lab="$PWD/packaging/macos/replication/v3-scale"
mkdir -p "$RUNNER_TEMP/report"
sw_vers
test "$(sw_vers -buildVersion)" = 25G342
cd package
unzip -qo restic-macos12-v3-review.zip
echo "$DIGEST  restic-macos" | shasum -a 256 -c -
codesign --verify --strict --all-architectures restic-macos
echo "SIGNED $DIGEST"
cd ../code
git diff --exit-code
python3 "$lab/pin.py"
git diff -- cmd/restic/cmd_backup.go > "$RUNNER_TEMP/report/control.patch"
GOARCH=arm64 CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=12.0 go build -buildvcs=false -trimpath -ldflags="-s -w" -o "$RUNNER_TEMP/control" ./cmd/restic
cd ..
clang -O2 -dynamiclib "$lab/meter.c" -o "$RUNNER_TEMP/meter.dylib"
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
sudo -n env GITHUB_ACTIONS=true RESTIC_EPHEMERAL_MAC=1 RUNNER_TEMP="$RUNNER_TEMP" STATE_UUID="$uuid" \
  MEASURED_MINUTES=359 MEASURED_SCALE=volume MATRIX_VERIFY="$PWD/code/packaging/macos/check-darwin-metadata.py" \
  MUTATION_VERIFIER="$PWD/fixtures/packaging/macos/profiles/verify_mutations.py" \
  "$(command -v python3)" -u "$lab/driver.py" "$SCENARIO"
