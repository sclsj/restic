"""Worker-side fixture adjustments for the isolated continuity investigation."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["INDEX_CASE"]=="continuity"
lab=Path("candidate/packaging/macos/replication")
exec((lab/"standalone/setup.py").read_text())
change("rolling.py","if False:",'if letter in "ACDEFGJMSY":')
# Release only our readonly mounts. Leave old snapshots to hosted VM disposal.
# No user files or unverified paths participate in the experiment.
p=lab/"rolling.py"
s=p.read_text()
s=s[:s.index("def retire(endpoint):")]+'''def retire(endpoint):
    uid=endpoint["SnapshotUUID"]
    assert uid in pins and uid in created
    release(uid)
    assert uid not in pins
    print("UNPINNED",endpoint["SnapshotXID"],flush=True)
'''+s[s.index("labels = "):]
p.write_text(s)
change("checkpoint.sh","/evidence/rolling.log","/native-results/rolling.log")
change("checkpoint.sh","steps=24 restores=48","steps=24 restores=96")
