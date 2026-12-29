"""Bind only the hosted fixture to the experimental independent publisher."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
which=os.environ["INDEX_CASE"]
assert which in ("mutation","pressure","damage","absent","missing","policy","boundary","continuity","retired")
lab=Path("candidate/packaging/macos/replication")
os.environ["INDEX_CASE"]=which if which in ("mutation","continuity") else "pressure"
if which=="boundary":
    (lab/"indexed/pressure.py").write_text((lab/"standalone/boundary.py").read_text())
if which=="continuity":
    os.environ["INDEX_LONG_CHAIN"]="yes"
exec((lab/"indexed/setup.py").read_text())
change("shadow.sh","cp packaging/macos/replication/indexed/run.go.txt","cp packaging/macos/replication/standalone/run.go.txt")
change("shadow.sh","sudo -n env ROLLING_UUID=", 'sudo -n env STANDALONE_CASE="$INDEX_CASE" ROLLING_UUID=')
change("shadow.sh","^PENDING .*fallback=false","^INDEPENDENT phase=")
change("verify.py",'unicodedata.normalize("NFC",str(p.relative_to(root)))','str(p.relative_to(root))')

if which=="retired":
    change("rolling.py",'deliver("B",b)\nretire(a)', '''retire(a)
assert a["SnapshotUUID"] not in inventory()
assert b["SnapshotUUID"] in inventory() and d["SnapshotUUID"] in inventory()
print("SOURCE_RETIRED A absent=true BC=present",flush=True)
deliver("B",b)''')
    # There is deliberately no native-diff result for A->B after losing A.
    s=lab/"shadow.sh"
    assert s.read_text().count("expected * 4")==2
    s.write_text(s.read_text().replace("expected * 4","expected * 4 - 1"))
    change("rolling.sh","steps=2 restores=8","steps=2 restores=7")
