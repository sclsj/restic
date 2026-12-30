"""Apply one controlled change to the hosted six-transition experiment."""
import os, runpy
from pathlib import Path

lab=Path("candidate/packaging/macos/replication")
case=os.environ["ISOLATE"]
assert case in ("late","extra","less","early","release","prefreeze","repin")
def patch(path,before,after):
    data=path.read_text()
    assert data.count(before)==1,(path,before,data.count(before))
    path.write_text(data.replace(before,after))
if case=="early":
    patch(lab/"indexed/setup.py",'else 6\n','else 2\n')
runpy.run_path(str(lab/"native-only/parity.py"))
driver=lab/"rolling.py"
if case=="late":
    # Leave F quiet. Move the entire old F operation block to G.
    patch(driver,"    mappings = []","    if stage in (4,5): stage=9-stage\n    mappings = []")
elif case=="extra":
    # Keep four additional genuine snapshots, with no additional archive or
    # restore work. The sixth capture now corresponds to B, not F.
    patch(driver,"prev = snapshot()",'''for i in range(4):
    pad=snapshot()
    retire(pad)
    print("PADDING",i+1,flush=True)
prev = snapshot()''')
elif case=="less":
    # Vary only the untouched population. Keep every mutated path.
    patch(driver,"for i in range(128):\n    quiet=", "for i in range(4):\n    quiet=")
elif case=="early":
    # Prepare the prerequisites of F before seeding. No intermediate
    # snapshots or backups. The original F operations now happen at B.
    data=driver.read_text()
    a=data.index("def detached(")
    b=data.index("for step, label in enumerate")
    c=data.index("    mappings = []",b)
    d=data.index("    # Stage 5 is intentionally quiet.",c)
    prep=data[a:b]+"for stage in range(4):\n    cycle=0\n"+data[c:d]+"    for region in mappings:region.close()\n"
    patch(driver,"prev = snapshot()",prep+"prev = snapshot()")
    patch(driver,"    cycle, stage = divmod(step - 1, 6)","    cycle, stage = 0, (4 if step==1 else 5)")
elif case=="release":
    # Only release this job's just-verified disposable restore directories.
    patch(lab/"strategy.go.txt","dir := t.TempDir()",'''dir := t.TempDir()
    defer func(){workloadOK(t,os.RemoveAll(dir))}()''')
    patch(lab/"native-only/stock.py","    stock_forks=forks","    stock_forks=forks\n    assert target.parent==stock_dir and label in labels\n    shutil.rmtree(target)")
patch(driver,"    point = snapshot()",'''    print("BEFORE_FREEZE", label, "stage",stage,"vol_snapshots",len(inventory()),"data_snapshots",len(inventory(data_root)),flush=True)
    point = snapshot()''')
patch(driver,"    stock_backup(label,point)",'''    stock_backup(label,point)
    print("BARRIER",label,"checked",flush=True)''')
patch(lab/"strategy.go.txt","dir := t.TempDir()",'''fmt.Println("RESTORE_BEGIN",mode)
    dir := t.TempDir()''')
patch(lab/"strategy.go.txt","src, err := filepath.Abs(\"src\")\n\tworkloadOK(t, err)\n\tcmp :=",'''fmt.Println("RESTORE_COPIED",mode)
    src, err := filepath.Abs("src")
    workloadOK(t, err)
    cmp :=''')
patch(lab/"indexed/run.go.txt",'  matrixRestore(t,fb.root,oracle,b,"forced")','''  fmt.Println("CHECK_REFERENCE",label)
  matrixRestore(t,fb.root,oracle,b,"forced")''')
print("CASE",case,flush=True)

if case in ("prefreeze","repin"):
    # Capture all endpoints before starting the worker. Restores and
    # repository writes can no longer be interleaved with Data snapshots.
    src=driver.read_text()
    a=src.index("proc = subprocess.Popen")
    b=src.index("assert libc.removexattr(os.fsencode(hidden)")
    c=src.index("    assert len(pins) == 2")
    d=src.index("    deliver(label, point)",c)
    driver.write_text(src[:a]+'''endpoints=[prev]
'''+src[b:c]+'''    endpoints.append(point)
    prev=point
assert len(pins)==len(endpoints)==len(labels)
print("PREFROZEN",len(pins),flush=True)
prev=endpoints[0]
'''+src[a:b]+'''for label,point in zip(labels[1:],endpoints[1:],strict=True):
'''+src[d:])

if case=="repin":
    # Same seven captures up front. Release each previous source after its
    # frozen transition checks, then remount only the pair being processed.
    patch(driver, "    endpoints.append(point)", '''    retire(prev)
    endpoints.append(point)''')
    patch(driver, "assert len(pins)==len(endpoints)==len(labels)",'''retire(prev)
assert not pins and len(endpoints)==len(labels)
def repin(row):
    uid=row["SnapshotUUID"]
    assert uid in created and uid not in pins
    assert info()["VolumeUUID"]==source_info["VolumeUUID"]
    assert inventory()[uid]["SnapshotXID"]==row["SnapshotXID"]
    assert inventory()[uid]["SnapshotName"]==row["SnapshotName"]
    stamp=row["SnapshotName"].removeprefix("com.apple.TimeMachine.").removesuffix(".local")
    assert re.fullmatch(r"[0-9-]+",stamp)
    mount=mounts/("snap-"+stamp+"-"+uid.upper())
    mount.mkdir(mode=0o700)
    subprocess.run(["/sbin/mount_apfs","-s",row["SnapshotName"],"-o","ro,nobrowse",volume,mount],check=True)
    pins[uid]=(os.open(mount,os.O_RDONLY|os.O_DIRECTORY|os.O_NOFOLLOW),mount)
    assert os.statvfs(mount).f_flag & os.ST_RDONLY and mount.is_mount()
    assert inventory()[uid]["SnapshotXID"]==row["SnapshotXID"]
    print("REPIN",row["SnapshotXID"],"active",len(pins),flush=True)
repin(endpoints[0])''')
    patch(driver,'print("PREFROZEN",len(pins)', 'print("PREFROZEN",len(endpoints)')
    patch(driver,"    deliver(label, point)","    repin(point)\n    assert len(pins)==2\n    deliver(label, point)")
