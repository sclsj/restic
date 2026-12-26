#!/bin/bash
# Runs only on disposable GitHub-hosted macOS (creates local snapshots).
set -euo pipefail
checker="$(cd "$(dirname "$0")" && pwd)/check-darwin-metadata.py"
test "$GITHUB_ACTIONS" = true
test "$(id -u)" = 0
BIN="$1"
OLD="$2"
ROOT=$(mktemp -d /private/tmp/restic-metadata-XXXXXX)
trap 'rm -rf "$ROOT"' EXIT
cd "$ROOT"
export RESTIC_REPOSITORY="$ROOT/repo"
export RESTIC_PASSWORD=synthetic-metadata
export RESTIC_CACHE_DIR="$ROOT/cache"
mkdir -p src/acl-dir src/acl-file
printf 'unchanged data\n' > src/acl-file/data
ln src/acl-file/data src/hardlink
python3 - <<'PY'
from pathlib import Path
import os
for i in range(7):
    Path(f'src/flags-{i}').write_bytes(b'unchanged bytes')
for i in range(8):
    os.symlink('acl-file/data',f'src/link-{i}')
PY
"$OLD" init
"$OLD" backup src
OLD_ID=$("$OLD" snapshots --json | python3 -c 'import sys,json; print(json.load(sys.stdin)[0]["id"])')
"$BIN" restore "$OLD_ID" --target "$ROOT/old-with-new" --verify
cmp src/acl-file/data old-with-new/src/acl-file/data
backup() {
    "$BIN" backup --use-fs-snapshot --use-fsevents=false --resume=false --no-scan --exclude-tm-excluded=false src
}
backup
chmod +a "everyone allow read,readattr" src/acl-file/data
chmod +a "everyone allow list,readattr" src/acl-dir
python3 - <<'PY'
import os
for i,flag in enumerate((0x8000,0x8000,0x8000,1,8,0x10000,0x40)):
    path=f'src/flags-{i}'
    os.chflags(path,flag)
    assert os.lstat(path).st_flags == flag,(path,os.lstat(path).st_flags)
PY
for i in $(seq 0 7); do touch -h -t 202012251234 "src/link-$i"; done
python3 "$checker" --seed src/link-0 src/acl-file/data src/acl-dir
sleep 2
backup
"$BIN" restore latest --target "$ROOT/new" --verify
python3 "$checker" src new/src
"$OLD" restore latest --target "$ROOT/new-with-old" --verify
cmp src/acl-file/data new-with-old/src/acl-file/data
python3 - <<'PY'
import os, subprocess, stat
from pathlib import Path
a,b=Path('src'),Path('new/src')
def acl(p): return subprocess.check_output(['/bin/ls','-led',p],text=True).splitlines()[1:]
for name in ['acl-dir','acl-file/data']:
    assert acl(a/name),name
    assert acl(a/name)==acl(b/name),(name,acl(a/name),acl(b/name))
for i in range(7):
    name=f'flags-{i}'
    assert (a/name).lstat().st_flags == (b/name).lstat().st_flags,name
for i in range(8):
    name=f'link-{i}'
    assert (a/name).lstat().st_mtime_ns==(b/name).lstat().st_mtime_ns,name
for x in [a,*a.rglob('*')]:
    y=b/x.relative_to(a)
    xs,ys=x.lstat(),y.lstat()
    assert stat.S_IFMT(xs.st_mode)==stat.S_IFMT(ys.st_mode),x
    if x.is_symlink(): assert os.readlink(x)==os.readlink(y)
    elif x.is_file(): assert x.read_bytes()==y.read_bytes()
assert (b/'acl-file/data').stat().st_ino==(b/'hardlink').stat().st_ino
print('METADATA_17_AND_COMPATIBILITY_OK')
PY
"$BIN" check --read-data

# Stable 1 cannot record these attributes. Leave the source untouched between versions and require a fresh tree even with --skip-if-unchanged.
export RESTIC_REPOSITORY="$ROOT/upgrade-repo"
export RESTIC_CACHE_DIR="$ROOT/upgrade-cache"
mkdir -p quiet/nested
printf 'quiet data\n' > quiet/nested/data
printf 'other data\n' > quiet/nested/other
chmod +a "everyone allow read,readattr" quiet/nested/data
chflags hidden quiet/nested/other
ln -s data quiet/nested/link
python3 "$checker" --seed quiet/nested/data quiet/nested/link quiet/nested
"$OLD" init
upgrade_backup() {
    sleep 3
    # Stable 1 only honors the explicit flag for its FSEvents cursor directory.
    "$1" backup --cache-dir "$RESTIC_CACHE_DIR" --use-fs-snapshot --use-fsevents --fsevents-autostart=false --resume=false --no-scan --exclude-tm-excluded=false --one-file-system --skip-if-unchanged quiet
}
check_cursor() {
    python3 - "$RESTIC_CACHE_DIR" "$1" "$2" "$BIN" <<'PY'
import json, subprocess, sys
from pathlib import Path
cache,version,count,cli=sys.argv[1:]
cursor,=Path(cache).glob("restic-fsevents-cursor-*.json")
saved=json.loads(cursor.read_bytes())
snaps=json.loads(subprocess.check_output([cli,"snapshots","--json"]))
assert len(snaps)==int(count),snaps
assert saved["baseline_version"]==int(version) and saved["event_id"]>0,saved
assert saved["snapshot_id"]==max(snaps,key=lambda s:s["time"])["id"],saved
print("UPGRADE_CURSOR_OK",version,saved["mode"],count)
PY
}
upgrade_backup "$OLD"
check_cursor 5 1
upgrade_backup "$BIN" | tee upgrade.log
grep -F 'fsevents [parent-scan]: refreshing Darwin metadata' upgrade.log
grep -E 'fsevents bootstrap: [1-9][0-9]* files reused' upgrade.log
check_cursor 6 2
"$BIN" restore latest --target "$ROOT/upgraded" --verify
python3 "$checker" quiet upgraded/quiet
cmp quiet/nested/data upgraded/quiet/nested/data
cmp quiet/nested/other upgraded/quiet/nested/other
upgrade_backup "$BIN" | tee after-upgrade.log
grep -F 'fsevents [disk-history]' after-upgrade.log
"$BIN" check --read-data
echo STABLE_METADATA_UPGRADE_OK
