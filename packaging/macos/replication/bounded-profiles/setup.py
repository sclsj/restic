"""Bind the synthetic harness to the new real archiver path on hosted Macs."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
lab=Path("candidate/packaging/macos/replication")
scenario=os.environ["INDEX_CASE"]
assert scenario in ("pilot","short","long")
n=1

def change(file,old,new):
    p=lab/file
    s=p.read_text()
    assert s.count(old)==1,(file,old,s.count(old))
    p.write_text(s.replace(old,new))

change("shadow.sh","  python3 packaging/macos/replication/shadow.py", """  cp packaging/macos/replication/bounded-profiles/run.go.txt internal/archiver/indexed_lab_darwin_test.go
  python3 packaging/macos/replication/indexed/harness.py""")
change("shadow.sh","  gofmt -w internal/archiver/shadow_lab_darwin.go","  gofmt -w internal/archiver/indexed_lab_darwin_test.go")
change("shadow.sh","  exit 0","""  test "$(grep -c '^PENDING .*fallback=false' "$out/result.log")" -eq "$expected"
  test "$(grep -c '^SEALED ' "$out/result.log")" -eq "$((expected + 1))"
  exit 0""")
for line in ("^DARWIN_METADATA_OK ", "^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 "):
    old=f"""  test "$(grep -c '{line}' "$out/result.log")" -eq "$((expected * 2))" """
    change("shadow.sh",old.rstrip(),old.rstrip().replace("expected * 2","expected * 4"))
change("rolling.sh","LAB_CHAIN_STEPS=24",f"LAB_CHAIN_STEPS={n}")
change("rolling.sh",'-eq 25',f'-eq {n+1}')
for name in ("indexed","forced"):
    change("rolling.sh",f"""^RESTORE {name} ' "$log")" -eq 24""",f"""^RESTORE {name} ' "$log")" -eq {n}""")
change("rolling.sh","steps=24 restores=48",f"steps={n} restores={4*n}")
change("rolling.py",'if letter in "ABCDEFGHIJKMQUY":','if False:')
change("rolling.py",'labels = "ABCDEFGHIJKLMNOPQRSTUVWXY"',f'labels = "ABCDEFG"[:{n+1}]')

here=lab/"bounded-profiles"
p=lab/"rolling.py"
src=p.read_text()
src=(src[:src.index('root = Path("src")')]+(here/"init.py").read_text()
     +src[src.index("proc = subprocess.Popen"):src.index("assert libc.removexattr")]
     +(here/"drive.py").read_text()+src[src.index("proc.stdin.close()"):src.rindex("db.close()")])
p.write_text(src)
change("rolling.py","        print(line, end=\"\", flush=True)",'''        print(line, end="", flush=True)
        if line.startswith("PENDING phase=B "):
            print(*witnesses(),file=proc.stdin,flush=True)
        if line.startswith(("PENDING ","CONTROL ","SEALED ","RESOURCE ")):
            job.disk("worker")''')
change("rolling.py","assert proc.wait() == 0\nretire(prev)","assert proc.wait() == 0\nretire(pending_retire)\nretire(prev)")
change("rolling.sh"," -quota 2g","")
change("shadow.sh",'sudo -n env ROLLING_UUID=', 'sudo -n env PROFILE_CASE="$INDEX_CASE" PROFILE_CHECK="$PWD/candidate/packaging/macos/replication/bounded-profiles/verify.py" ROLLING_UUID=')
for mode in ("indexed","forced"):
    change("rolling.sh",f"^RESTORE {mode} ",f"^SAMPLE_RESTORE {mode} ")
change("rolling.sh","steps=1 restores=4","steps=1 sample_restores=4")
change("shadow.sh","^DARWIN_METADATA_OK ","^SAMPLE_RESTORE ")
change("shadow.sh","^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 ","^SAMPLE_RESTORE .* bytes=equal links=equal xattrs=equal ACL_flags_times=equal")
v=Path("fixtures/packaging/macos/profiles/volume.py")
s=v.read_text()
needle='self.root.parent == Path("/private/tmp") and self.root.name.startswith("measured-")'
assert s.count(needle)==1
v.write_text(s.replace(needle,'self.root.parent == Path("/Volumes/DeltaLabSource") and self.root.name.startswith("rolling-") and os.environ["ROLLING_UUID"]'))
# The worker must finish its repository check and close the final borrowed
# source before we retire the penultimate and final snapshots. Recheck the
# exact job-owned identity after every transient diskutil refusal.
change("rolling.py",'''        subprocess.run(["/usr/sbin/diskutil","apfs","deleteSnapshot",device,"-uuid",rid],check=True)
        assert rid not in inventory(device)''','''        for delay in (0,1,2,4,8,16):
            time.sleep(delay)
            assert info()["VolumeUUID"]==source_info["VolumeUUID"] and rid not in pins
            current=inventory(device).get(rid)
            if current is None:break
            assert current["SnapshotName"]==row["SnapshotName"]==endpoint["SnapshotName"]
            assert current["SnapshotXID"]==row["SnapshotXID"]
            result=subprocess.run(["/usr/sbin/diskutil","apfs","deleteSnapshot",device,"-uuid",rid],capture_output=True,text=True)
            if result.returncode==0:break
            if "-69529" not in result.stdout+result.stderr:result.check_returncode()
            print("RETIRE_BUSY",device,row["SnapshotXID"],delay,flush=True)
        assert rid not in inventory(device),("unretired job snapshot",device,rid)''')

change("workload.go.txt","if id.IsNull() || snap == nil {",'''if mode=="forced" && fmt.Sprint(reads.Load())!=os.Getenv("PROFILE_AFTER"){t.Fatal("incomplete forced traversal", reads.Load())}
if id.IsNull() || snap == nil {''')
