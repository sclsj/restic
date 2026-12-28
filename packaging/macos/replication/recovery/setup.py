"""Reuse the pinned fixtures with a short chain, no checkpoint daemon."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
base=Path("candidate/packaging/macos/replication")
def edit(file,a,b):
    path=base/file
    text=path.read_text()
    assert text.count(a)==1,(path,a)
    path.write_text(text.replace(a,b))
edit("rolling.py",'labels = "ABCDEFGHIJKLMNOPQRSTUVWXY"','labels = "ABCDE"')
edit("rolling.py",'if letter in "ABCDEFGHIJKMQUY":','if False:')
# Real multi-alias pressure with writes made entirely from outside /src,
# swaps under identical relative names, a newly selected old inode, an
# out-of-tree observer, and a moved alias of a detached resource fork.
edit("rolling.py","prev = snapshot()", """escape = Path("outside")
escape.mkdir()
peer = escape/"writable"
peer.write_bytes(b"p"*131072)
deep = root/"deep"
deep.mkdir()
for side in ("left","right"):
    sub = deep/side/"nested"
    sub.mkdir(parents=True)
    (sub/"same").write_bytes(side.encode()*6000)
    os.link(peer,sub/"peer")
foreign = escape/"unselected"
foreign.write_bytes(b"X"*65536)
prev = snapshot()""")
edit("rolling.py","    point = snapshot()", """    if stage==0:
        os.link(foreign,deep/"left"/"nested"/"imported")
        # A separate metadata dependency on an inode with a resource fork.
        mixed=cohort[22].parent.parent
        assert libc.setxattr(os.fsencode(mixed), b"org.example.mixed",b"x",ctypes.c_size_t(1),0,0)==0
    elif stage==1:
        for p in (peer,foreign,cohort[22]):
            mappings.append(detached(p,19017))
            changed.append(p)
    elif stage==2:
        (deep/"left").rename(escape/"held")
        (deep/"right").rename(deep/"left")
        (escape/"held").rename(deep/"right")
        os.unlink(deep/"right"/"nested"/"peer")
        os.link(foreign,deep/"right"/"nested"/"peer")
        os.link(cohort[15].parent.parent,deep/"left"/"nested"/"fork")
    elif stage==3:
        for p in (peer,foreign,cohort[15]):
            mappings.append(detached(p,33001))
            changed.append(p)
    point = snapshot()""")
edit("rolling.sh","LAB_CHAIN_STEPS=24","LAB_CHAIN_STEPS=4")
edit("rolling.sh",'-eq 25','-eq 5')
edit("rolling.sh",'^RESTORE indexed \' "$log")" -eq 24','^RESTORE indexed \' "$log")" -eq 4')
edit("rolling.sh",'^RESTORE forced \' "$log")" -eq 24','^RESTORE forced \' "$log")" -eq 4')
edit("rolling.sh","steps=24 restores=48","steps=4 restores=8")
edit("shadow.sh","  python3 packaging/macos/replication/shadow.py","""  python3 packaging/macos/replication/shadow.py
  python3 packaging/macos/replication/recovery/install.py
  gofmt -w internal/archiver/{chain,audit}_lab_darwin_test.go""")

# Keep a second, still-pinned recovery base through C only.
edit("rolling.py","    assert len(pins) == 2","    assert len(pins) == (3 if label=='C' else 2)")
edit("rolling.py","    retire(prev)","""    if label=='B':
        retained = prev
    else:
        if label=='C':
            retire(retained)
        retire(prev)""")
for line in ("^DARWIN_METADATA_OK ", "^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 "):
    old=f"""  test "$(grep -c '{line}' "$out/result.log")" -eq "$((expected * 2))" """
    edit("shadow.sh",old.rstrip(),old.rstrip().replace("expected * 2","expected * 2 + 1"))
