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

# Preserve all four comparisons, but retire each successful restore's
# private t.TempDir immediately. A failed comparator never reaches cleanup.
change("strategy.go.txt", "workloadOK(t, cmp.Run())", r'''workloadOK(t, cmp.Run())
	fmt.Println("VERIFIED_RESTORE", mode, s.ID().String())
	workloadOK(t, os.RemoveAll(dir))
	fmt.Println("RELEASED_RESTORE", mode, s.ID().String())''')
change("checkpoint.sh", "  sleep 3", '''  if (( SECONDS >= ${next_report:-0} )); then
    echo "Awaiting checkpoint $1, elapsed ${SECONDS}s"
    tail -4 "$log"
    df -k "$RUNNER_TEMP"
    next_report=$((SECONDS+30))
  fi
  sleep 3''')
