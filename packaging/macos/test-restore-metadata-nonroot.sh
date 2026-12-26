#!/bin/bash
# Only fixture ownership setup needs sudo. Every backup and restore runs as the hosted runner user.
set -euo pipefail
test "$GITHUB_ACTIONS" = true
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$(id -u)" -gt 0
bin="$1"
nocgo="$2"
checker="$(cd "$(dirname "$0")" && pwd)/check-darwin-metadata.py"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
export RESTIC_PASSWORD=synthetic-metadata RESTIC_REPOSITORY="$tmp/repo" RESTIC_CACHE_DIR="$tmp/cache"
mkdir source source/empty
printf 'foreign owner\n' > source/data
chmod 0644 source/data
chmod +a "everyone allow read,readattr" source/data
chflags hidden,nodump source/data
python3 "$checker" --seed source/data source/empty
sudo -n chown 0:0 source/data
test "$(stat -f %u source/data)" = 0
python3 -c 'import os, stat; assert os.lstat("source/data").st_flags == stat.UF_HIDDEN | stat.UF_NODUMP'
/bin/ls -led source/data | grep -q 'everyone allow'
"$bin" init
"$bin" backup source
"$bin" restore latest --target restored --verify
test "$(stat -f %u restored/source/data)" = "$(id -u)"
cmp source/data restored/source/data
python3 "$checker" source restored/source
echo "FOREIGN_OWNER_RESTORE_OK uid=$(id -u)"

# A pre-existing root-owned directory permits traversal but denies the final birth-time change.
mkdir -p denied/source/empty
sudo -n chown 0:0 denied/source/empty
if "$bin" restore latest --target denied --verify >denied.log 2>&1; then
    echo "unexpected success restoring protected directory" >&2
    exit 1
fi
grep -E 'restore birthtime .*empty.*(operation not permitted|permission denied)' denied.log
cmp source/data denied/source/data
if "$nocgo" restore latest --target unsupported >unsupported.log 2>&1; then
    echo "unexpected success restoring Darwin metadata without cgo" >&2
    exit 1
fi
grep 'cannot restore Darwin metadata .* without cgo' unsupported.log
echo "FINAL_METADATA_DENIAL_OK"


# An absolute target includes macOS-protected temp ancestors as structural containers. Restore selected metadata strictly without applying those ancestors' protection flags.
chmod +a "everyone allow list,readattr" source
chflags hidden source
"$bin" backup "$tmp/source"
"$bin" restore latest --target absolute --verify
python3 "$checker" source "absolute$tmp/source"
cmp source/data "absolute$tmp/source/data"
echo ABSOLUTE_TARGET_RESTORE_OK
