#!/usr/bin/env bash
# Hosted runner only. Restrict the Data root to a single disposable directory.
set -euo pipefail
[[ "$(id -u)" == 0 && "${RESTIC_CI_DATA_EVENTS:-}" == 1 ]]
bin="$1"
data=/System/Volumes/Data
root="$(mktemp -d /private/tmp/restic-data-ci-XXXXXX)"
src="$(mktemp -d "$data/restic-data-ci-XXXXXX")"
trap 'rm -rf "$src" "$root"' EXIT
export RESTIC_REPOSITORY="$root/repo" RESTIC_PASSWORD=disposable-ci-fixture RESTIC_CACHE_DIR="$root/cache"
mkdir -p "$src"/{clean/sub,edit,tagged,untagged,tm}
printf 'keep' >"$src/clean/sub/file"
printf 'before' >"$src/edit/file"
printf 'reveal' >"$src/tagged/file"
printf 'hide' >"$src/untagged/file"
printf 'return' >"$src/tm/file"
tag='Signature: 8a477f597d28d172789f06886806bc55'
printf '%s' "$tag" >"$src/tagged/CACHEDIR.TAG"
attr='com.apple.metadata:com_apple_backup_excludeItem'
xattr -w "$attr" yes "$src/tm/file"
"$bin" init
backup() {
  sleep 3
  "$bin" backup --no-scan --resume=false --use-fs-snapshot --one-file-system \
    --use-fsevents --exclude-cloud-files --exclude-tm-excluded --exclude-caches \
    --exclude "$data/*" --exclude "!$src" "$data" 2>&1 | tee "$root/$1.log"
}
backup first
grep -F 'fsevents [full-scan-fallback]' "$root/first.log"
find "$root/cache" -name 'restic-data-events-*.enc' -print | grep -q .
"$bin" restore latest --target "$root/before" --verify
cmp "$src/clean/sub/file" "$root/before$src/clean/sub/file"
test ! -e "$root/before$src/tagged/file"
test ! -e "$root/before$src/tm/file"
printf 'after!' >"$src/edit/file"
rm "$src/tagged/CACHEDIR.TAG"
printf '%s' "$tag" >"$src/untagged/CACHEDIR.TAG"
xattr -d "$attr" "$src/tm/file"
backup second
grep -F 'fsevents [disk-history]' "$root/second.log"
"$bin" restore latest --target "$root/after" --verify
for file in clean/sub/file edit/file tagged/file tm/file; do
  cmp "$src/$file" "$root/after$src/$file"
done
test ! -e "$root/after$src/untagged/file"
"$bin" check --read-data
echo 'DATA VOLUME DEVICE HISTORY AND DYNAMIC EXCLUSIONS PASSED'
