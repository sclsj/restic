"""Worker-side fixture adjustments for the isolated continuity investigation."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["INDEX_CASE"]=="continuity"
lab=Path("candidate/packaging/macos/replication")
exec((lab/"standalone/setup.py").read_text())
change("rolling.py","if False:",'if letter in "ABCDEFGHIJKLMNOPQRSTUVWXY":')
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
    tail -9 "$log"
    df -k "$RUNNER_TEMP"
    next_report=$((SECONDS+30))
  fi
  sleep 3''')

# Each growthFork registers its repository close and TempDir on the
# supplied testing.T. A child owns just this transition. The real chain,
# its mounts and seal store stay on the outer test for the entire run.
go="standalone/run.go.txt"
change(go,'  b:=mount(label)', '''  b:=mount(label)
  var roots []string
  if !t.Run("generation-"+label,func(t *testing.T){
  fmt.Println("BEGIN_COMPARISON",label)''')
change(go,'  native,nb:=growthFork(t,storage)', '''  native,nb:=growthFork(t,storage)
  roots=[]string{fb.root,wb.root,nb.root}
  fmt.Println("FORKED",label)''')
change(go,'  fmt.Println("ADVANCED",label)', '''  }) { t.FailNow() }
  if len(roots)!=3{t.Fatal("missing forks")}
  for _,root:=range roots{
   if _,err:=os.Lstat(root);!os.IsNotExist(err){t.Fatal("control fork survived",root,err)}
  }
  fmt.Println("GENERATION_RELEASED",label)
  fmt.Println("ADVANCED",label)''')
change(go,'finish:=func(label','finish:=func(t *testing.T,label')
change(go,'finish("A",','finish(t,"A",')
change(go,'finish(label,','finish(t,label,')
change(go,'open:=func(file','open:=func(t *testing.T,file')
change(go,':=open(filepath.',':=open(t,filepath.')
change(go,'tx=open(filepath.','tx=open(t,filepath.')
change(go,':=open(oldPath)',':=open(t,oldPath)')
change("rolling.py","    after=inventory()",'''    print("CAPTURE_RETURNED",round(time.monotonic()-start,3),flush=True)
    after=inventory()''')
change("checkpoint.sh",'    df -k "$RUNNER_TEMP"', '''    ps -axo pid=,ppid=,stat=,rss=,etime=,comm= | grep -Ei 'archiver|tmutil|backupd|diskutil|mount_apfs|native.test|fsck_apfs|python3|Runner.Worker' || true
    df -k "$RUNNER_TEMP"''')

# Vary capture cadence without changing the mutation order, snapshot
# lifetime, number of live mappings or the sequence of four verifiers.
# Enforce the gap BEFORE the next mutation, not during a live write.
gap=int(os.environ.get("CAPTURE_GAP","0"))
assert gap in (0,60)
if gap:
    change("rolling.py","def snapshot():",f"""last_capture=None
def snapshot():
    global last_capture
    last_capture=time.monotonic()
    print("CAPTURE_BEGIN",round(last_capture,3),flush=True)""")
    change("rolling.py","    cycle, stage = divmod(step - 1, 6)",f"""    assert last_capture is not None
    wait=max(0,{gap}-(time.monotonic()-last_capture))
    print("CAPTURE_PAUSE",label,round(wait,3),flush=True)
    time.sleep(wait)
    cycle, stage = divmod(step - 1, 6)""")
    change("checkpoint.sh","next_report=$((SECONDS+30))",'''/usr/bin/vm_stat | grep -E 'Pages (free|active|wired|occupied)|Pageouts|Swapouts' || true
    /usr/sbin/sysctl vm.swapusage || true
    next_report=$((SECONDS+10))''')
