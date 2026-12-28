from pathlib import Path
import os
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
base=Path("candidate/packaging/macos/replication")
def edit(name,old,new):
    p=base/name
    text=p.read_text()
    assert text.count(old)==1,(name,old)
    p.write_text(text.replace(old,new))
edit("rolling.py",'labels = "ABCDE"','labels = "AB"')
edit("rolling.py","retire(prev)\ndb.close()", "retire(retained)\nretire(prev)\ndb.close()")
edit("rolling.sh","LAB_CHAIN_STEPS=4","LAB_CHAIN_STEPS=1")
edit("rolling.sh",'-eq 5','-eq 2')
edit("rolling.sh","""'^RESTORE forced ' "$log")" -eq 4""","""'^RESTORE forced ' "$log")" -eq 1""")
edit("rolling.sh","steps=4 restores=8","steps=1 restores=5")
for line in ("^DARWIN_METADATA_OK ", "^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 "):
    old=f"""  test "$(grep -c '{line}' "$out/result.log")" -eq "$((expected * 2 + 1))" """
    edit("shadow.sh",old.rstrip(),old.rstrip().replace("expected * 2 + 1","expected * 2 + 3"))
edit("recovery/chain.go.txt",'labels!="BCDE"','labels!="B"')
edit("recovery/chain.go.txt",'  forced,fb:=growthFork(t,storage)','  _,crashSeed:=growthFork(t,storage)\n  forced,fb:=growthFork(t,storage)')
edit("recovery/chain.go.txt",'  a,parent=b,next',"""  // The Python fixture keeps the immutable mounts pinned. Transfer exclusive
  // handle ownership after the parent has verified and sealed its own result.
  workloadOK(t,a.Cleanup())
  workloadOK(t,b.Cleanup())
  crashMatrix(t,a,b,store,crashSeed,parent,oracle)
  a,parent=b,next""")
edit("shadow.sh","  python3 packaging/macos/replication/recovery/install.py","""  python3 packaging/macos/replication/recovery/install.py
  cp packaging/macos/replication/death/child.go.txt internal/archiver/death_lab_darwin_test.go
  gofmt -w internal/archiver/death_lab_darwin_test.go""")
edit("workload.go.txt","type workloadBackend struct {","type workloadBackend struct {\n interruptPack atomic.Bool")
edit("workload.go.txt","return b.Backend.Save(ctx, h, r)","""if h.Type==backend.PackFile && b.interruptPack.CompareAndSwap(true,false){
 return b.Backend.Save(ctx,h,&interruptReader{RewindReader:r})
}
return b.Backend.Save(ctx, h, r)""")
with (base/"workload.go.txt").open("a") as f:
    f.write(r"""
type interruptReader struct{
 backend.RewindReader
 started bool
}
func (i *interruptReader) Read(buf []byte)(int,error){
 if i.started{stopIndexedChild("pack")}
 if len(buf)>16{buf=buf[:16]}
 n,e:=i.RewindReader.Read(buf)
 i.started=n>0
 return n,e
}
func stopIndexedChild(stage string){
 if os.Getenv("INDEXED_DEATH_CHILD")!="yes"||os.Getenv("GITHUB_ACTIONS")!="true"||os.Getenv("RESTIC_EPHEMERAL_MAC")!="1"{panic("not disposable child")}
 fmt.Fprintln(os.Stderr,"DEATH_POINT",stage)
 if e:=syscall.Kill(os.Getpid(),syscall.SIGKILL);e!=nil{panic(e)}
 select{}
}
""")
