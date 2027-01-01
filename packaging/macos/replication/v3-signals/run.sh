#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT/$RUNNER_OS/$RUNNER_ARCH" = github-hosted/macOS/ARM64
test "$GITHUB_REPOSITORY/$GITHUB_REF_NAME" = sclsj/restic/test/apfs-replication-coverage-20261227
test "$(id -u)" -ne 0
sw_vers
lab="$PWD/packaging/macos/replication/v3-signals"
root="$PWD"
cd code
git diff --exit-code
if [[ "$ARM" == signed || "$ARM" == paired ]]; then
    test "$(git rev-parse HEAD)" = 439935c86b23545b6b6c056311e01d26e96df69b
    (cd ../package; unzip -qo restic-macos12-v3-review.zip
     shasum -a 256 -c SHA256SUMS
     echo 'a2fb6eccaabb671b7b1129e7e8fbd0b79309f71a3221aa2977d42d9dfd94429b  restic-macos' | shasum -a 256 -c -
     codesign --verify --strict --all-architectures restic-macos)
    python3 "$lab/../v3-scale/pin.py"
    git diff > "$RUNNER_TEMP/changes.patch"
    go build -trimpath -buildvcs=false -o "$RUNNER_TEMP/control" ./cmd/restic
    script="$lab/signed.py"
else
    test "$ARM" = augmented
    test "$(git rev-parse HEAD)" = a5e10070251f53751896bd7430c9f88ee0123d38
    python3 "$lab/augment.py"
    git diff > "$RUNNER_TEMP/changes.patch"
    python3 packaging/macos/native-overlay.py
    sed -i '' 's/total\[r.kind\]++/total[r.kind]++; ProbeIDs[r.id]=true/' "$RUNNER_TEMP/native_host_darwin.go"
    grep -Fq 'ProbeIDs[r.id]=true' "$RUNNER_TEMP/native_host_darwin.go"
    clang -dynamiclib -framework CoreServices -framework CoreFoundation packaging/macos/mapping-probe.c -o "$RUNNER_TEMP/mapping.dylib"
    go test -tags mapcoverage -overlay="$RUNNER_TEMP/native_overlay.json" -c -o "$RUNNER_TEMP/native.test" ./internal/archiver
    script="$PWD/packaging/macos/profiles/mapping_trials.py"
fi
sudo -n launchctl enable system/com.apple.backupd
sudo -n launchctl print system/com.apple.backupd >/dev/null || sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
sudo -n launchctl kickstart system/com.apple.backupd
sudo -n env HOME=/var/root ARM="$ARM" GITHUB_ACTIONS=true RESTIC_EPHEMERAL_MAC=1 ROOT="$root" RUNNER_TEMP="$RUNNER_TEMP"   "$(command -v python3)" -Bu "$script" 2>&1 | tee "$RUNNER_TEMP/probe.log"
if [[ "$ARM" == augmented ]]; then
    test "$(grep -c '^RESULT .* forced mismatches=0' "$RUNNER_TEMP/probe.log")" = 2
    test "$(grep -c '^RESULT .* writers-replay mismatches=' "$RUNNER_TEMP/probe.log")" = 2
    test "$(grep -c '^WRITER_PLAN .* maps=true ' "$RUNNER_TEMP/probe.log")" = 2
    grep -E '^(BOUNDARY|PUNCH|RESULT|SAMPLE |WRITER_PLAN)' "$RUNNER_TEMP/probe.log" >> "$GITHUB_STEP_SUMMARY"
else
    grep -q "^COMPLETE $ARM " "$RUNNER_TEMP/probe.log"
    grep -E '^(RESULT|COMPLETE)' "$RUNNER_TEMP/probe.log" >> "$GITHUB_STEP_SUMMARY"
fi
