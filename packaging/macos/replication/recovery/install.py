"""Disposable checkout only. Run after the original chain instrumentation."""
import os
from pathlib import Path
import shutil
assert os.environ["RUNNER_ENVIRONMENT"]=="github-hosted"
assert os.environ["GITHUB_REF"]=="refs/heads/test/apfs-replication-coverage-20261227"
pkg=Path("internal/archiver")
src=Path("packaging/macos/replication/recovery")
def edit(p,a,b):
    text=p.read_text()
    assert text.count(a)==1,(p,a,text.count(a))
    p.write_text(text.replace(a,b))
shutil.copy(src/"chain.go.txt",pkg/"chain_lab_darwin_test.go")
shutil.copy(src/"audit.go.txt",pkg/"audit_lab_darwin_test.go")
shadow=pkg/"shadow_lab_darwin.go"
edit(shadow,"chain bool","chain bool\n samples map[string]uint64\n omissions map[uint64][]string")
edit(shadow,"rejected bool","rejected bool\n hold bool")
arch=pkg/"archiver.go"
edit(arch,"if sid!=fi.Inode{","""if idx.samples==nil{idx.samples=map[string]uint64{}}
  idx.samples[snPath]=sid
  if sid!=fi.Inode{""")
edit(arch,"if t.required.IsNull()||", """if t.hold{
  sn.Summary=nil
  return sn,restic.ID{},arch.summary,nil
 }
 if t.required.IsNull()||""")
edit(arch,'if idx.chain && attr.Name=="com.apple.ResourceFork"', 'if idx.chain && len(current.ExtendedAttributes)==1 && attr.Name=="com.apple.ResourceFork"')
work=pkg/"apfs_workload_darwin_test.go"
edit(work,"type workloadBackend struct {","type workloadBackend struct {\n blockPublication,blocked atomic.Bool")
edit(work,"b.uploads.Add(1)",'''if h.Type==backend.SnapshotFile&&b.blockPublication.Load(){
 b.blocked.Store(true);return fmt.Errorf("injected snapshot write failure")
}
b.uploads.Add(1)''')
edit(work,"if id.IsNull() || snap == nil {","""if opt.Trial!=nil&&opt.Trial.hold{
 if !id.IsNull()||snap==nil||snap.Tree==nil{t.Fatal("invalid held proposal")}
 t.Logf("HELD mode=%s phase=%s ms=%.3f cpu_ms=%.3f opens=%d reads=%d sent=%d received=%d",mode,phase,elapsed.Seconds()*1000,float64(cpu)/1e6,counted.opens.Load(),reads.Load(),b.uploaded.Load(),b.loaded.Load())
 return snap,sum
}
if id.IsNull() || snap == nil {""")
with Path("internal/apfs/replication.go").open("a") as f:
    f.write("""
func(p *ReplicationChanges) WithoutShadowID(missing uint64)*ReplicationChanges{
 q:=*p
 q.ids=nil
 for _,id:=range p.ids{if id!=missing{q.ids=append(q.ids,id)}}
 return &q
}
""")
