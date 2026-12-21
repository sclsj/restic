#!/usr/bin/env bash
# Privileged, disposable comparison of TWO real APFS source snapshots.
# No existing repositories, no cloud, no automatic snapshot deletion.
set -euo pipefail
if [[ "$(id -u)" != 0 ]]; then
  echo "Run explicitly with sudo after approving creation of local Time Machine snapshots." >&2
  exit 1
fi
BIN="$(cd "$(dirname "$1")" && pwd -P)/$(basename "$1")"
ROOT="$(mktemp -d /private/tmp/restic-snapshot-diff-XXXXXX)"
cleanup() {
  local rc=$?
  if [[ "$rc" != 0 ]]; then
    for log in "$ROOT"/backup-*.log; do [[ ! -f "$log" ]] || cat "$log" >&2; done
    echo "Failed fixture retained: $ROOT" >&2
    return
  fi
  rm -rf "$ROOT"
}
trap cleanup EXIT
cd "$ROOT"
# Strip inherited repository/backend options before selecting our fixture.
while IFS='=' read -r k _; do
  case "$k" in RESTIC_*) unset "$k" ;; esac
done < <(env)
export RESTIC_REPOSITORY="$ROOT/repo"
export RESTIC_PASSWORD="disposable-snapshot-diff-test"
export RESTIC_CACHE_DIR="$ROOT/cache"
mkdir -p src/clean/nested src/dirty
printf 'unchanged\n' > src/clean/nested/keep
printf 'before\n' > src/dirty/edit
printf 'remove\n' > src/dirty/remove
printf 'old exclusion\n' > src/dirty/hidden.txt
# Restore the original image first, then update the same destination
# after allocated bytes have turned back into holes at unchanged EOF.
mkdir src/vm
python3 - <<'CREATE'
import random
with open("src/vm/disk", "wb") as f:
    f.truncate(64*1024**2+13)
    for offset in (0, 8<<20, 32<<20, 60<<20):
        f.seek(offset)
        f.write(random.Random(offset).randbytes(2<<20))
CREATE
/bin/cp -c src/vm/disk src/vm/clone
/bin/cp -c src/vm/disk src/vm/append
"$BIN" init
backup() {
  local label="$1"; shift
  "$BIN" backup --use-fs-snapshot --apfs-snapshot-diff --use-fsevents=false --resume=false --no-scan --exclude-tm-excluded=false "$@" src >"$ROOT/backup-$label.log" 2>&1
  cat "$ROOT/backup-$label.log"
}
backup first --exclude '*.txt'
"$BIN" restore latest --target "$ROOT/overwrite" --include /src/vm --sparse --verify
diff -r src/vm "$ROOT/overwrite/src/vm"
python3 - <<'MUTATE'
import os
p = "src/vm/disk"
st = os.stat(p)
with open(p, "r+b") as f:
    f.truncate((8<<20)+123)
    f.truncate(st.st_size)
    f.seek((48<<20)-1)
    f.write(b'abc')
    f.flush()
    os.fsync(f.fileno())
    # A clone's aggregate block accounting need not decline when this
    # particular region becomes a hole. Check that range directly.
    old_offset = 32 << 20
    assert os.fstat(f.fileno()).st_size == st.st_size
    assert os.pread(f.fileno(), 2<<20, old_offset) == bytes(2<<20)
    with open('overwrite/src/vm/disk', 'rb') as previous:
        assert any(os.pread(previous.fileno(), 4096, old_offset))
    # Darwin SEEK_HOLE and SEEK_DATA are 3 and 4, respectively.
    assert os.lseek(f.fileno(), old_offset, 3) == old_offset
    assert os.lseek(f.fileno(), old_offset, 4) >= old_offset + (2<<20)
    print("TRUNCATE_REGROW", st.st_size, st.st_blocks, os.fstat(f.fileno()).st_blocks)
os.utime(p, ns=(st.st_atime_ns, st.st_mtime_ns))
with open("src/vm/clone","r+b") as f:
    f.seek((32<<20)+4095)
    b=f.read(1)
    f.seek(-1,1)
    f.write(bytes([b[0]^255]))
with open("src/vm/append","ab") as f:
    f.write(b'plus-one-block'*1000)
MUTATE
sleep 2
printf 'after!\n' > src/dirty/edit
rm src/dirty/remove
printf 'new\n' > src/dirty/add
backup second --exclude '*.txt'
grep -Fq 'apfs [snapshot-diff]' "$ROOT/backup-second.log"
grep -Eq 'apfs tree cache: [1-9][0-9]* hits' "$ROOT/backup-second.log"
"$BIN" restore latest --target "$ROOT/overwrite" --include /src/vm --sparse --overwrite always --verify
diff -r src/vm "$ROOT/overwrite/src/vm"
"$BIN" restore latest --target "$ROOT/restore-second" --verify
diff -r src/vm "$ROOT/restore-second/src/vm"
python3 - <<'SPARSE'
import os
for name in ("disk","clone","append"):
    fresh=os.stat("restore-second/src/vm/"+name)
    updated=os.stat("overwrite/src/vm/"+name)
    assert fresh.st_blocks*512 < fresh.st_size//2
    print("RESTORE_ALLOCATION",name,"logical",fresh.st_size,"fresh",fresh.st_blocks*512,"overwritten",updated.st_blocks*512)
SPARSE
cmp src/clean/nested/keep "$ROOT/restore-second/src/clean/nested/keep"
cmp src/dirty/edit "$ROOT/restore-second/src/dirty/edit"
cmp src/dirty/add "$ROOT/restore-second/src/dirty/add"
test ! -e "$ROOT/restore-second/src/dirty/remove"
test ! -e "$ROOT/restore-second/src/dirty/hidden.txt"
sleep 2
"$BIN" snapshots --json > "$ROOT/snapshots-before-noop.json"
backup noop --exclude '*.txt' --skip-if-unchanged
grep -Fq 'apfs: refreshed local snapshot baseline for unchanged repository tree' "$ROOT/backup-noop.log"
"$BIN" snapshots --json > "$ROOT/snapshots-after-noop.json"
cmp "$ROOT/snapshots-before-noop.json" "$ROOT/snapshots-after-noop.json"
sleep 2
backup changed-selection
if grep -Fq 'apfs [snapshot-diff]' "$ROOT/backup-changed-selection.log"; then
  echo "Changed selection improperly authorized an old source" >&2
  exit 1
fi
"$BIN" restore latest --target "$ROOT/restore-final" --verify
diff -r src "$ROOT/restore-final/src"
"$BIN" check --read-data
echo "REAL LOCAL APFS SNAPSHOT DIFF PASSED"
