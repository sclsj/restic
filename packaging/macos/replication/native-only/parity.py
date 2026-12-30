"""Disposable, branch-scoped test overlay. No changes to release sources or CLI options."""
from pathlib import Path
import os, runpy, shutil
assert __debug__ and os.environ["RUNNER_ENVIRONMENT"] == "github-hosted"
assert os.environ["GITHUB_REPOSITORY"] == "sclsj/restic"
branch="test/native-index-only-20261229"
assert os.environ["GITHUB_REF"] == "refs/heads/"+branch
kind=os.environ["INDEX_CASE"]
assert kind in ("continuity","pressure")
root=Path("candidate")
lab=root/"packaging/macos/replication"
part=lab/"indexed"
def change(p,old,new):
    data=p.read_text()
    assert data.count(old)==1,(p,old,data.count(old))
    p.write_text(data.replace(old,new))

for path in [part/"setup.py",lab/"rolling.sh"]:
    change(path,"test/apfs-replication-coverage-20261227",branch)
store=root/"internal/indexseal"
store.mkdir()
shutil.copyfile(lab/"recovery/seal.go.txt",store/"seal.go")
if kind=="pressure":
    change(part/"pressure.py",'a=take("A")',(lab/"native-only/swaps.py").read_text()+'\na=take("A")')
    change(part/"pressure.py","    for (name,i),region in held.items():","    shuffle(step)\n    for (name,i),region in held.items():")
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
watch="if len(n.ExtendedAttributes) > 0 || *md.Flags&0x20 != 0 {"
assert code.count(watch)==1
code=code.replace(watch, "if (n.Type == data.NodeTypeFile && n.Links > 1) || len(n.ExtendedAttributes) > 0 || *md.Flags&0x20 != 0 {")
start=code.index("func prepareIndexed(")
stop=code.index("err = tx.Bucket(watchesBucket).ForEach",start)
assert code[start:stop].count("delta.VisitIndexedIDs(")==1
plan=code[start:stop].replace("prepareIndexed(","prepareNativeLab(").replace("*apfs.ReplicationChanges","*apfs.NativeChanges").replace("delta.VisitIndexedIDs(","delta.VisitLabIDs(")
tail=code[stop:code.index("func (p *indexedPass) begin",stop)]
p.write_text(code+"\n"+plan+"return p, nil\n}\n"+plan.replace("prepareNativeLab(","prepareWatchedNative(")+tail)
''')


worker=part/"run.go.txt"
change(worker, '  before:=countPublished(t,r)', '''  watched,watchedB:=growthFork(t,storage)
  raw,rawB:=growthFork(t,storage)
  legacy,legacyB:=growthFork(t,storage)
  before:=countPublished(t,r)''')
change(worker,'  pending,_:=measuredRun',r'''  nativeIDs,err:=apfs.CompareNative(ctx,a,b);workloadOK(t,err)
  scratch,err:=store.Recover(bindingFor(t,r,a,parent));workloadOK(t,err)
  copyDB,txn:=open(scratch)
  unguarded,err:=prepareNativeLab(ctx,txn,"/src",parent,nativeIDs);workloadOK(t,err)
  rawView:=apfs.NewSnapshotFS(fs.NewLocal(),b)
  rawView.CollectOwners=true
  proposal,_:=measuredRun(t,raw,rawB,parent,Options{ForceReadFiles:true,APFSSparse:true,indexed:unguarded},"raw",label,matrixSource{rawView,false})
  if proposal.ID()!=nil||proposal.Tree==nil||countPublished(t,raw)!=before||unguarded.reusedDirs==0{t.Fatal("invalid raw proposal")}
  workloadOK(t,unguarded.tx.Rollback());workloadOK(t,copyDB.Close());workloadOK(t,os.Remove(scratch))
  wfile,err:=store.Recover(bindingFor(t,r,a,parent));workloadOK(t,err)
  wdb,wtx:=open(wfile)
  guarded,err:=prepareWatchedNative(ctx,wtx,"/src",parent,nativeIDs);workloadOK(t,err)
  watchedView:=apfs.NewSnapshotFS(fs.NewLocal(),b)
  watchedView.CollectOwners=true
  protected,_:=measuredRun(t,watched,watchedB,parent,Options{ForceReadFiles:true,APFSSparse:true,indexed:guarded},"watched",label,matrixSource{watchedView,false})
  if protected.ID()!=nil||protected.Tree==nil||countPublished(t,watched)!=before||guarded.reusedDirs==0{t.Fatal("invalid watched proposal")}
  workloadOK(t,guarded.tx.Rollback());workloadOK(t,wdb.Close());workloadOK(t,os.Remove(wfile))
  pending,_:=measuredRun''')
change(worker,'  if *pending.Tree!=*oracle.Tree{',r'''  stock,_:=measuredRun(t,legacy,legacyB,parent,Options{APFSSparse:true},"legacy-stat",label,matrixSource{apfs.NewSnapshotFS(fs.NewLocal(),b),true})
  bad,n,_:=compareMatrixTrees(t,forced,raw,*oracle.Tree,*proposal.Tree)
  plain,m,_:=compareMatrixTrees(t,forced,legacy,*oracle.Tree,*stock.Tree)
  fixed,k,_:=compareMatrixTrees(t,forced,watched,*oracle.Tree,*protected.Tree)
  if len(bad)!=n||len(plain)!=m||len(fixed)!=k{t.Fatal("diagnostics truncated")}
  fmt.Printf("DIFF phase=%s raw=%d watched=%d legacy=%d raw_dirs_reused=%d watched_dirs_reused=%d watched_files=%d ids=%d\n",label,n,k,m,unguarded.reusedDirs,guarded.reusedDirs,guarded.watches,nativeIDs.Count())
  ref:=matrixNodes(t,forced,oracle)
  rawNodes:=matrixNodes(t,raw,proposal)
  earlier:=matrixNodes(t,r,parent)
  for _,name:=range bad{
    old,x,y:=earlier[name],rawNodes[name],ref[name]
    if old==nil||x==nil||y==nil{fmt.Printf("NAMESPACE phase=%s path=%s\n",label,name);continue}
    legacyMiss:=false
    for _,p:=range plain{if name==p{legacyMiss=true}}
    fork:=func(node *data.Node)string{
     for _,attr:=range node.ExtendedAttributes{if attr.Name=="com.apple.ResourceFork"{return fmt.Sprintf("%x",sha256.Sum256(attr.Value))}}
     return "-"
    }
    fmt.Printf("GAP phase=%s path=%s inode_hit=%t marked=%t watched_mark=%t legacy_miss=%t unchanged_stat=%t old_fork=%s raw_fork=%s expected_fork=%s data_same=%t\n",label,name,nativeIDs.Contains(y.Inode),unguarded.marked[name],guarded.marked[name],legacyMiss,old.Inode==y.Inode&&old.Size==y.Size&&old.ModTime.Equal(y.ModTime)&&old.ChangeTime.Equal(y.ChangeTime),fork(old),fork(x),fork(y),x.Type==data.NodeTypeFile&&y.Type==x.Type&&matrixDigest(t,raw,x)==matrixDigest(t,forced,y))
  }
  fmt.Printf("LINK_POLICY phase=%s attr_compression_and_hardlinks=true watched=%d legacy=%d reused=%d\n",label,k,m,guarded.reusedDirs)
  for _,name:=range fixed{
    shared:=false
    for _,other:=range plain{if name==other{shared=true;break}}
    if !shared{t.Fatalf("watch policy missed path legacy got %q",name)}
  }
  for _,name:=range fixed{fmt.Printf("WATCHED_GAP phase=%s path=%s\n",label,name)}
  for _,name:=range plain{fmt.Printf("LEGACY_GAP phase=%s path=%s\n",label,name)}
  if countPublished(t,raw)!=before{t.Fatal("raw escaped")}
  if *pending.Tree!=*oracle.Tree{''')

# Verify the released upstream program against both endpoints using relative
# targets and an explicit parent. No candidate receives any oracle output.
driver=lab/"rolling.py"
change(driver,'deliver("A", prev)', '''deliver("A", prev)
exec(Path(os.environ["STOCK_CHECK"]).read_text())
stock_backup("A",prev)''')
if kind=="continuity":
    change(driver,'    deliver(label, point)', '''    deliver(label, point)
    stock_backup(label,point)''')
else:
    for label,ep in (("B","b"),("C","d")):
        call=f'deliver("{label}",{ep})'
        change(driver,call,call+f'\nstock_backup("{label}",{ep})')
change(lab/"shadow.sh",'sudo -n env ROLLING_UUID=', 'sudo -n env STOCK_CHECK="$PWD/candidate/packaging/macos/replication/native-only/stock.py" ROLLING_UUID=')

if kind=="continuity":
    src=driver.read_text()
    start=src.index("def retire(endpoint):")
    stop=src.index("labels = ",start)
    driver.write_text(src[:start]+'''def retire(endpoint):
    uid=endpoint["SnapshotUUID"]
    assert uid in pins and uid in created
    release(uid)
    assert uid not in pins
    print("RELEASE_ONLY",endpoint["SnapshotXID"],flush=True)
'''+src[stop:])
