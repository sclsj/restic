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
  local label="$1"; shift
  sleep 3
  "$bin" backup --no-scan --resume=false --use-fs-snapshot --one-file-system \
    "$@" --exclude-cloud-files --exclude-tm-excluded --exclude-caches \
    --exclude "$data/*" --exclude "!$src" "$data" 2>&1 | tee "$root/$label.log"
}
# Model an older full backup without an event certificate. The new
# baseline must walk the fixture, notice the edit and reuse unchanged files.
backup legacy --use-fsevents=false
printf 'change' >"$src/edit/file"
backup first --use-fsevents --fsevents-bootstrap
grep -F 'Open or memory-mapped files may have stale contents' "$root/first.log"
grep -F 'fsevents [parent-scan]'  "$root/first.log"
grep -Eq 'fsevents bootstrap: [1-9][0-9]* files reused' "$root/first.log"
find "$root/cache" -name 'restic-data-events-*.enc' -print | grep -q .
"$bin" restore latest --target "$root/before" --verify
cmp "$src/edit/file" "$root/before$src/edit/file"
cmp "$src/clean/sub/file" "$root/before$src/clean/sub/file"
test ! -e "$root/before$src/tagged/file"
test ! -e "$root/before$src/tm/file"
printf 'after!' >"$src/edit/file"
rm "$src/tagged/CACHEDIR.TAG"
printf '%s' "$tag" >"$src/untagged/CACHEDIR.TAG"
xattr -d "$attr" "$src/tm/file"
backup second --use-fsevents
grep -Eq 'apfs tree cache: [1-9][0-9]* hits' "$root/second.log"
grep -F 'fsevents [disk-history]' "$root/second.log"
grep -F -- '--force --resume=false' "$root/second.log"
"$bin" restore latest --target "$root/after" --verify
for file in clean/sub/file edit/file tagged/file tm/file; do
  cmp "$src/$file" "$root/after$src/$file"
done
test ! -e "$root/after$src/untagged/file"
# A no-op refreshes the cursor without uploading a duplicate snapshot.
"$bin" snapshots --json >"$root/before-noop.json"
backup noop --use-fsevents --skip-if-unchanged
grep -F 'fsevents [disk-history]' "$root/noop.log"
"$bin" snapshots --json >"$root/after-noop.json"
if cmp -s "$root/before-noop.json" "$root/after-noop.json"; then
  grep -F 'refreshed Data history for the unchanged parent' "$root/noop.log"
else
  # Metadata on the runner's actual Data mount root can change independently.
  grep -Eq 'snapshot [[:xdigit:]]+ saved' "$root/noop.log"
  echo 'Root metadata changed, new snapshot published'
fi
# Existing damaged event state must never silently opt into metadata trust.
certificates=("$root/cache"/restic-data-events-*.enc)
[[ ${#certificates[@]} == 1 && -f "${certificates[0]}" ]]
printf 'damaged fixture' >"${certificates[0]}"
backup damaged --use-fsevents --fsevents-bootstrap --no-apfs-metadata-cache
grep -F 'fsevents [full-scan-fallback]' "$root/damaged.log"
if grep -Eq 'fsevents bootstrap:|apfs tree cache:' "$root/damaged.log"; then
  echo 'Unsafe fallback or disabled cache used' >&2
  exit 1
fi
"$bin" check --read-data
echo 'DATA VOLUME DEVICE HISTORY AND DYNAMIC EXCLUSIONS PASSED'
