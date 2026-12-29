"""Bind the synthetic harness to the new real archiver path on hosted Macs."""
from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted" and os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
lab=Path("candidate/packaging/macos/replication")
scenario=os.environ["INDEX_CASE"]
assert scenario in ("mutation","continuity","pressure","sparse","growth")
n=1 if scenario=="mutation" else 2 if scenario in ("pressure","sparse") else 3 if scenario=="growth" else 6

def change(file,old,new):
    p=lab/file
    s=p.read_text()
    assert s.count(old)==1,(file,old,s.count(old))
    p.write_text(s.replace(old,new))

change("shadow.sh","  python3 packaging/macos/replication/shadow.py", """  cp packaging/macos/replication/indexed/run.go.txt internal/archiver/indexed_lab_darwin_test.go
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
if scenario=="mutation":
    change("verify.py",'if os.getenv("NATIVE_PHASE")=="mutation-fuzz-9127":','if os.getenv("NATIVE_PHASE")=="chain":')
    p=lab/"rolling.py"
    src=p.read_text()
    src=src[:src.index('root = Path("src")')]+'''import mutations
class NoSampling:
    def region_query(self,*args):return 0
    use_maximum=writable_fds=regions=region_query
pairs=[]
mutations.run("mutation-fuzz-9127",snapshot,lambda *args:pairs.append(args),NoSampling(),runner)
_,prev,point=pairs[0]
assert len(created)==len(pins)==2
os.environ["FROZEN_OLD"]=str(pins[prev["SnapshotUUID"]][1]/Path("src").absolute().relative_to(volume))
os.environ.pop("OBSERVED_PATHS",None)
'''+src[src.index("proc = subprocess.Popen"):src.index("assert libc.removexattr")]+'''deliver("B",point)
retire(prev)
prev=point
'''+src[src.index("proc.stdin.close()"):src.rindex("db.close()")]
    p.write_text(src)
    # No post-mutation inventory of the live source. The verifier alone
    # examines witness names, after the held tree has been constructed.
    f=Path("fixtures/packaging/macos/profiles/mutations.py")
    s=f.read_text()
    f.write_text(s[:s.index("    selected=[str(p.absolute()")]+ "    selected=[]\n"+s[s.index('    os.environ["OBSERVED_PATHS"]'):])
elif scenario in ("growth","sparse"):
    p=lab/"rolling.py"
    src=p.read_text()
    init='''os.environ["INDEX_LARGE"]="'''+scenario+'''"
def generate(phase):
    if os.environ["INDEX_LARGE"]=="sparse":
        invoke("TestNativeSparseStep",phase)
    else:
        invoke("TestNativeGrowthStep",phase,NATIVE_GROWTH="long")
generate("initial")
prev=snapshot()
'''
    drive='''for label,phase in zip(labels[1:],("rewrite","warm") if os.environ["INDEX_LARGE"]=="sparse" else ("extend","rewrite-grow","warm"),strict=True):
    if phase!="warm":
        generate(phase)
    point=snapshot()
    assert len(pins)==2
    deliver(label,point)
    retire(prev)
    prev=point
'''
    src=src[:src.index('root = Path("src")')]+init+src[src.index("proc = subprocess.Popen"):src.index("assert libc.removexattr")]+drive+src[src.index("proc.stdin.close()"):src.rindex("db.close()")]
    p.write_text(src)
    change("shadow.sh","^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 ","^SPARSE_VERIFIED ")
    change("rolling.sh","^RESTORE indexed ","^SPARSE_VERIFIED indexed ")
    change("rolling.sh","^RESTORE forced ","^SPARSE_VERIFIED forced ")
    change("sparse.py",'if os.environ["NATIVE_PHASE"].startswith("2tib-"):', 'if os.environ.get("INDEX_LARGE")=="sparse":')
    change("sparse.py",'print("SPARSE_VERIFIED",','''if os.environ.get("INDEX_LARGE")=="growth":
    assert files==10 and logical>35<<30
print("SPARSE_VERIFIED",''')
elif scenario=="pressure":
    p=lab/"rolling.py"
    src=p.read_text()
    pressure=(lab/"indexed/pressure.py").read_text()
    src=src[:src.index('root = Path("src")')]+pressure+src[src.index("proc = subprocess.Popen"):src.index("assert libc.removexattr")]+'''deliver("B",b)
retire(a)
deliver("C",d)
retire(b)
prev=d
'''+src[src.index("proc.stdin.close()"):src.rindex("db.close()")]
    p.write_text(src)
else:
    change("rolling.py","prev = snapshot()", """for i in range(128):
    quiet=root/f"untouched-{i}"
    quiet.mkdir()
    for j in range(32):
        (quiet/str(j)).write_bytes(bytes([i,j]))
prev = snapshot()""")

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
if scenario in ("growth","sparse","continuity"):
    change("rolling.py","    retire(prev)\n    prev",'''    if label==labels[-1]:
        pending_retire=prev
    else:
        retire(prev)
    prev''')
    change("rolling.py","assert proc.wait() == 0\nretire(prev)","assert proc.wait() == 0\nretire(pending_retire)\nretire(prev)")
