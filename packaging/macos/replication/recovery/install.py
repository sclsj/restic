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

# Reproject the identifiers from framed record bytes just before CRC update,
# independently of the decoder's p.add(), compaction and index join.
api=Path("internal/apfs/replication.go")
edit(api,"ShadowWritten map[uint64]bool","ShadowWritten map[uint64]bool\n Receipts map[uint64]struct{}")
edit(api,"p.ShadowWritten=make(map[uint64]bool)","p.ShadowWritten=make(map[uint64]bool)\np.Receipts=make(map[uint64]struct{})")
edit(api,"crc = crc32.Update(crc, table, buf[:n])", """if e:=p.receipt(buf[:n]);e!=nil{return nil,e}
  crc = crc32.Update(crc, table, buf[:n])""")
with api.open("a") as f:
    f.write("""
func(p *ReplicationChanges) receipt(record []byte)error{
 le:=binary.LittleEndian
 add:=func(id uint64){if id!=0{p.Receipts[id]=struct{}{}}}
 switch record[0]{
 case 9,10,12:
  add(le.Uint64(record[1:]))
 case 7,8:
  base:=3
  if record[0]==7{base=5}
  key:=le.Uint64(record[base:])
  add(key&0x0fffffffffffffff)
  if base==5{
   value:=record[base+int(le.Uint16(record[1:])):]
   switch key>>60{
   case 3:add(le.Uint64(value[8:]))
   case 9:add(le.Uint64(value))
   }
  }
 }
 if len(p.Receipts)>1<<20{return errors.New("receipt budget")}
 return nil
}
""")
edit(Path("packaging/macos/replication/verify.py"),'"replication","indexed","neighborhood",','"replication","indexed","neighborhood","rebase",')

# Omitted entries used to be written with a leaf tag, even for directories.
# Keep a distinct dependency-only tag until a selected entry supplies its type.
edit(shadow,'if bucket.Get(k)!=nil{if idx.chain{return nil};', '''if old:=bucket.Get(k);old!=nil{if idx.chain{
 if len(old)!=1{return errors.New("bad posting")}
 if old[0]==3{return bucket.Put(k,[]byte{tag})}
 if old[0]!=tag{return errors.New("conflicting posting types")}
 return nil
};''')
