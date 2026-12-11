#!/usr/bin/env bash
# No OAuth credentials, network, real repositories, or APFS snapshots.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(mktemp -d /private/tmp/restic-rclone-user-test-XXXXXX)"
trap 'rm -rf -- "$ROOT"' EXIT
chmod 755 "$ROOT"
mkdir "$ROOT/bin" "$ROOT/config"
printf 'original\n' > "$ROOT/config/rclone.conf"
chmod 600 "$ROOT/config/rclone.conf"
cat > "$ROOT/bin/rclone" <<'MOCK'
#!/bin/bash
set -euo pipefail
[[ "$(id -u)" != 0 ]]
[[ "$HOME" != /var/root ]]
[[ "$1" == "serve" && "$2" == "restic" ]]
tmp="$(mktemp "$(dirname "$RCLONE_CONFIG")/.refresh-XXXXXX")"
printf 'rotated\n' > "$tmp"
chmod 600 "$tmp"
mv "$tmp" "$RCLONE_CONFIG"
printf 'binary\000stdio\n'
MOCK
cat > "$ROOT/bin/go" <<'MOCK'
#!/bin/bash
set -euo pipefail
[[ "$(id -u)" == 0 ]]
# Simulate the private working directory used by the benchmark.
work="$(mktemp -d /private/tmp/restic-wrapper-cwd-XXXXXX)"
trap 'rm -rf -- "$work"' EXIT
cd "$work"
rclone serve restic > result
printf 'binary\000stdio\n' > expected
cmp result expected
MOCK
chmod 755 "$ROOT/bin/"*
sudo -n env PATH="$ROOT/bin:$PATH" RCLONE_CONFIG="$ROOT/config/rclone.conf" \
  bash "$SCRIPT_DIR/run-live-cloud-e2e.sh" --with-apfs-snapshot --box fake: --bin /usr/bin/true
[[ "$(stat -f %u "$ROOT/config/rclone.conf")" == "$(id -u)" ]]
[[ "$(stat -f %Lp "$ROOT/config/rclone.conf")" == 600 ]]
grep -qx rotated "$ROOT/config/rclone.conf"
echo "PRIVILEGED RCLONE USER AND CONFIG OWNERSHIP TEST PASSED"
