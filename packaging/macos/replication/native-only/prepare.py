"""Disposable, branch-scoped test overlay. No changes to release sources or CLI options."""
from pathlib import Path
import os, runpy, shutil
assert __debug__ and os.environ["RUNNER_ENVIRONMENT"] == "github-hosted"
assert os.environ["GITHUB_REPOSITORY"] == "sclsj/restic"
branch="test/native-index-only-20261229"
assert os.environ["GITHUB_REF"] == "refs/heads/"+branch
kind=os.environ["INDEX_CASE"]
assert kind in ("mutation","pilot","short","long")
root=Path("candidate")
lab=root/"packaging/macos/replication"
part=lab/("indexed" if kind=="mutation" else "bounded-profiles")
def change(p,old,new):
    data=p.read_text()
    assert data.count(old)==1,(p,old,data.count(old))
    p.write_text(data.replace(old,new))

for path in [part/"setup.py",lab/"rolling.sh"]:
    change(path,"test/apfs-replication-coverage-20261227",branch)
store=root/"internal/indexseal"
store.mkdir()
shutil.copyfile(lab/"recovery/seal.go.txt",store/"seal.go")
runpy.run_path(str(part/"setup.py"))

# Inject only after the production CLI build. Visit the full native pages
# without reinterpreting them as replication records. This test copies the
# existing planner, omitting the watch loop to isolate native ID coverage.
h=lab/"indexed/harness.py"
with h.open("a") as out:
    out.write(r'''
Path("internal/apfs/native_lab_darwin.go").write_text("""package apfs
func (n *NativeChanges) VisitLabIDs(visit func(uint64) error) error {
    for _,page:=range n.blocks {
        for _,id:=range page {
            if err:=visit(id);err!=nil{return err}
        }
    }
    return nil
}
""")
p=Path("internal/archiver/indexed_replication.go")
code=p.read_text()
start=code.index("func prepareIndexed(")
stop=code.index("err = tx.Bucket(watchesBucket).ForEach",start)
assert code[start:stop].count("delta.VisitIndexedIDs(")==1
plan=code[start:stop].replace("prepareIndexed(","prepareNativeLab(").replace("*apfs.ReplicationChanges","*apfs.NativeChanges").replace("delta.VisitIndexedIDs(","delta.VisitLabIDs(")
p.write_text(code+"\n"+plan+"return p, nil\n}\n")
''')

worker=part/"run.go.txt"
if kind=="mutation":
    # Include a clearly measurable quiet background in addition to the
    # standard 722 operations. The selector receives no witness paths.
    source=Path("fixtures/packaging/macos/profiles/mutations.py")
    change(source,"    src.mkdir()",'''    src.mkdir()
    for i in range(128):
        q=src/("cold-%d"%i)
        q.mkdir()
        for j in range(64):(q/str(j)).write_bytes(bytes([i,j]))''')
    change(worker,"  before:=countPublished(t,r)",r'''  nr,nback:=growthFork(t,storage)
  legacy,lback:=growthFork(t,storage)
  original:=countPublished(t,nr)
  meter=repStart()
  scratch,e:=store.Recover(bindingFor(t,r,a,parent));workloadOK(t,e)
  ndb,ntx:=open(scratch)
  meter.end(label,"native-only","recover")
  meter=repStart()
  rawIDs,e:=apfs.CompareNative(ctx,a,b);workloadOK(t,e)
  meter.end(label,"native-only","discovery")
  meter=repStart()
  testPlan,e:=prepareNativeLab(ctx,ntx,"/src",parent,rawIDs);workloadOK(t,e)
  meter.end(label,"native-only","plan")
  sourceB:=apfs.NewSnapshotFS(fs.NewLocal(),b)
  sourceB.CollectOwners=true
  proposal,_:=measuredRun(t,nr,nback,parent,Options{ForceReadFiles:true,APFSSparse:true,indexed:testPlan},"native-only",label,matrixSource{sourceB,false})
  if proposal.ID()!=nil||proposal.Tree==nil||countPublished(t,nr)!=original||testPlan.reusedDirs==0{t.Fatal("invalid native experiment")}
  fmt.Printf("NATIVE_HELD ids=%d marked=%d visited_dirs=%d files=%d reused_dirs=%d reused_leaves=%d tree=%s\n",rawIDs.Count(),len(testPlan.marked),testPlan.directories,testPlan.files,testPlan.reusedDirs,testPlan.reusedFiles,proposal.Tree.String())
  workloadOK(t,testPlan.tx.Rollback());workloadOK(t,ndb.Close());workloadOK(t,os.Remove(scratch))
  before:=countPublished(t,r)''')
    change(worker,'  if *pending.Tree!=*oracle.Tree{',r'''  stock,_:=measuredRun(t,legacy,lback,parent,Options{APFSSparse:true},"legacy-stat",label,matrixSource{apfs.NewSnapshotFS(fs.NewLocal(),b),true})
  misses,n,_:=compareMatrixTrees(t,forced,nr,*oracle.Tree,*proposal.Tree)
  plain,m,_:=compareMatrixTrees(t,forced,legacy,*oracle.Tree,*stock.Tree)
  if len(misses)!=n||len(plain)!=m{t.Fatal("incomplete mismatch list")}
  fmt.Printf("NATIVE_COMPARE misses=%d legacy_misses=%d same_tree_as_legacy=%t published=false fallback=false\n",n,m,*proposal.Tree==*stock.Tree)
  for _,path:=range misses{fmt.Printf("NATIVE_MISS %q\n",path)}
  for _,path:=range plain{fmt.Printf("LEGACY_MISS %q\n",path)}
  if countPublished(t,nr)!=original{t.Fatal("native candidate published")}
  if *pending.Tree!=*oracle.Tree{''')
else:
    # Profile template retains the forced gate, published-tree validation,
    # backend checks and restore samples. Reuse the acquired native pages
    # for the guarded control and replace the walk control with legacy stat.
    change(worker,'apfs.CompareReplication(apfs.WithIndexedReceipts(ctx),a,b)','apfs.CompareNative(ctx,a,b)')
    change(worker,'prepareIndexed(ctx,tx,"/src",parent,delta)','prepareNativeLab(ctx,tx,"/src",parent,delta)')
    change(worker,'stream_B=%d','pages=%d')
    change(worker,'delta.Bytes','delta.Pages')
    change(worker,'view:=matrixSource{apfs.NewSnapshotFS(fs.NewLocal(),b),false}','view:=matrixSource{apfs.NewSnapshotFS(fs.NewLocal(),b),mode=="legacy-stat"}')
    change(worker,'control("walk",Options{APFSSparse:true})','control("legacy-stat",Options{APFSSparse:true})')
    change(worker,''' meter=repStart()
 native,e:=apfs.CompareNative(ctx,a,b);workloadOK(t,e)
 meter.end(label,"native","discovery")''',' native:=delta')
    change(worker,'t.Fatalf("counterexample withheld %d %.600s",diff,fmt.Sprint(bad))',r'''fmt.Printf("NATIVE_WITHHELD differences=%d samples=%q\n",diff,bad)
     if countPublished(t,r)!=before{t.Fatal("mismatch escaped")}
     t.Fatalf("native-only tree differs from forced")''')
    change(worker,' label:="B"',r''' fmt.Println("MODE indexed=native-only; native=guarded-reusing-same-page-set; no replication stream")
 label:="B"''')
    assert "CompareReplication(" not in worker.read_text()
