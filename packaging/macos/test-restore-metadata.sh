#!/bin/bash
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export RESTIC_PASSWORD=synthetic-metadata
export RESTIC_REPOSITORY="$tmp/repository"
bin="$1"
mkdir -p "$tmp/source/dir"
printf 'original content\n' > "$tmp/source/dir/data"
ln "$tmp/source/dir/data" "$tmp/source/hardlink"
ln -s dir/data "$tmp/source/alias"
"$bin" init
"$bin" backup "$tmp/source"
chmod +a "everyone allow read,readattr" "$tmp/source/dir/data"
chmod +a "everyone allow list,readattr" "$tmp/source/dir"
chflags hidden,nodump "$tmp/source/dir/data"
touch -h -t 202012251234 "$tmp/source/alias"
"$bin" backup "$tmp/source"
"$bin" restore latest --target "$tmp/restore"
python3 - "$tmp/source" "$tmp/restore$tmp/source" <<'PY'
import os, subprocess, sys
from pathlib import Path
a,b=map(Path,sys.argv[1:])
for name in ("dir","dir/data","alias","hardlink"):
    x,y=a/name,b/name
    xs,ys=x.lstat(),y.lstat()
    assert xs.st_flags==ys.st_flags,(name,xs.st_flags,ys.st_flags)
    assert xs.st_birthtime==ys.st_birthtime,(name,xs.st_birthtime,ys.st_birthtime)
    assert xs.st_mtime_ns==ys.st_mtime_ns,(name,xs.st_mtime_ns,ys.st_mtime_ns)
    def acl(p):
        return subprocess.check_output(["/bin/ls","-led",p],text=True).splitlines()[1:]
    assert acl(x)==acl(y),(name,acl(x),acl(y))
assert (b/"dir/data").read_bytes()==(a/"dir/data").read_bytes()
assert (b/"dir/data").stat().st_ino==(b/"hardlink").stat().st_ino
assert os.readlink(a/"alias")==os.readlink(b/"alias")
print("METADATA_ROUNDTRIP_OK")
PY
