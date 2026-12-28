"""Only run in an ephemeral checkout AFTER building the unmodified restore CLI."""
from pathlib import Path
import os,shutil
assert os.environ['RUNNER_ENVIRONMENT']=='github-hosted' and os.environ['GITHUB_REF']=='refs/heads/test/apfs-replication-coverage-20261227'
src=Path("packaging/macos/replication")
pkg=Path("internal/archiver")
shutil.copy(src/"shadow.go.txt",pkg/"shadow_lab_darwin.go")
def edit(file,old,new):
    s=file.read_text()
    assert s.count(old)==1,(file,old,s.count(old))
    file.write_text(s.replace(old,new))
arch=pkg/"archiver.go"
api=Path("internal/apfs/replication.go")
with api.open("a") as f:
    f.write("\nfunc (p *ReplicationChanges) ShadowIDs() []uint64 {return p.ids}\n")
edit(arch,"type Options struct {","""type Options struct {
 ShadowSeed *shadowIndex
 Trial *shadowTrial""")
edit(arch,"meta, err := arch.FS.OpenFile(target, fs.O_NOFOLLOW, true)","""if trial:=arch.Options.Trial;trial!=nil && !explicit && trial.plan.reuse(snPath,previous){
 return newFutureNodeWithResult(futureNodeResult{snPath:snPath,target:target,node:previous}),false,nil
}
meta, err := arch.FS.OpenFile(target, fs.O_NOFOLLOW, true)""")
edit(arch,"switch {\n\tcase fi.Mode.IsRegular():","""if idx:=arch.Options.ShadowSeed;idx!=nil{
 if err:=idx.record(fi.Inode,snPath,fi.Mode.IsDir());err!=nil{return futureNode{},false,err}
 if idx.chain && fi.Mode.IsRegular(){
  sid:=meta.(interface{ReplicationStream(uint64)uint64}).ReplicationStream(fi.Inode)
  if sid==0{return futureNode{},false,fmt.Errorf("missing file stream")}
  if sid!=fi.Inode{if err:=idx.record(sid,snPath,false);err!=nil{return futureNode{},false,err}}
 }
}
if trial:=arch.Options.Trial;trial!=nil && fi.Mode.IsDir() && previous!=nil && previous.Inode!=fi.Inode{
 // A different directory at the same name cannot inherit old children.
 previous=nil
}
switch {
 case fi.Mode.IsRegular():""")
edit(arch,"nodes := make([]futureNode, 0, len(names))","""if t:=arch.Options.Trial;t!=nil{t.plan.visitedDirs++;t.plan.listed+=uint64(len(names))}
nodes := make([]futureNode, 0, len(names))""")
edit(arch,"id, err := data.SaveSnapshot(ctx, arch.Repo, sn)","""if t:=arch.Options.Trial;t!=nil {
 if t.required.IsNull()||*sn.Tree!=t.required {
  t.rejected=true
  return sn,restic.ID{},arch.summary,nil
 }
 // Partial traversal summaries have no authority to claim full counts.
 sn.Summary=nil
}
id, err := data.SaveSnapshot(ctx, arch.Repo, sn)""")
work=pkg/"apfs_workload_darwin_test.go"
edit(work,"if id.IsNull() || snap == nil {","""if opt.Trial!=nil && opt.Trial.rejected {
 if !id.IsNull()||snap==nil {t.Fatal("inconsistent rejection")}
 return snap,sum
}
if id.IsNull() || snap == nil {""")
strategy=pkg/"strategy_matrix_darwin_test.go"
edit(strategy,"old.CollectOwners = true","""index,e:=openShadow(filepath.Join(t.TempDir(),"paths.db"))
workloadOK(t,e)
old.CollectOwners = true""")
edit(strategy,"ReplicationOwners: seedOwners","ReplicationOwners: seedOwners, ShadowSeed:index")
edit(strategy,'sm.end(phase, "seed", "commit")','''workloadOK(t,index.seal(phase))
defer index.db.Close()
sm.end(phase, "seed", "commit")''')
edit(strategy,'if re == nil {\n\t\tbefore := delta.Count()', '''workloadOK(t,re)
var unjoined *shadowPlan
if phase=="split" {
 unjoined,e=index.plan(delta,phase,"unjoined")
 workloadOK(t,e)
}
if re == nil {
 before := delta.Count()''')
edit(strategy,'modes := []string{"forced"}','''workloadOK(t,re)
planMeter:=repStart()
plan,e:=index.plan(delta,phase,"indexed")
workloadOK(t,e)
planMeter.end(phase,"indexed","plan")
modes := []string{"forced"}''')
edit(strategy,'fault := phase == "mutation-fuzz-9127" || phase == "split"','fault := false')
edit(strategy,'planned := len(modes)','''planned := len(modes)
if unjoined!=nil{modes=append(modes,"omit-owners")}
if phase=="smoke" || phase=="split" || phase=="mutation-fuzz-9127"{modes=append(modes,"omit-delta")}''')
edit(strategy,'case "walk", "clone":','''case "indexed","neighborhood","omit-owners","omit-delta":
 if oracle.IsNull(){t.Fatal("no publication oracle")}
 copyPlan:=*plan
 if mode=="neighborhood"{copyPlan.coarse=true}
 if mode=="omit-owners"{copyPlan=*unjoined}
 if mode=="omit-delta"{copyPlan.marked=map[string]bool{"/src":true}}
 o.Trial=&shadowTrial{plan:&copyPlan,required:oracle}
 o.ForceReadFiles=true
case "walk", "clone":''')
edit(strategy,'equal := diff == 0',r'''equal := diff == 0
if trial:=o.Trial;trial!=nil{
 p:=trial.plan
 fmt.Printf("SHADOW phase=%s mode=%s visited_dirs=%d listed=%d reused_dirs=%d reused_leaves=%d rejected=%t differences=%d sample=%.240s\n",phase,mode,p.visitedDirs,p.listed,p.dirs,p.files,trial.rejected,diff,fmt.Sprint(bad))
 if strings.HasPrefix(mode,"omit-"){
  if mode=="omit-delta" && (!trial.rejected||diff==0){t.Error("failed negative control")}
  return
 }
 if trial.rejected||!equal{t.Error("shadow differs, publication withheld");return}
}''')
edit(src/"verify.py",'if mode in ("forced","native","walk","replication",','if mode in ("forced","native","walk","replication","indexed","neighborhood",')
check=src/"matrix.py"
edit(check,'MODES = ("forced", "walk", "native", "replication")','MODES = ("forced", "walk", "indexed", "neighborhood")')
edit(check,'(forced|walk|native|replication)','(forced|walk|indexed|neighborhood)')
edit(check,'if case in ("split","mutation-fuzz-9127") and not re.search','if False and not re.search')
edit(check,'!=2*len(expected)','!=len(expected)')
edit(check,'r"^MAPPING .* mode=(seed|replication)','r"^MAPPING .* mode=(seed)')
edit(check,'resources[phase,mode,"discovery"]["ms"]) if mode in ("replication","native") else 0','resources[phase,"replication","discovery"]["ms"]) + float(resources[phase,"replication","join"]["ms"]) + float(resources[phase,"indexed","plan"]["ms"]) if mode in ("indexed","neighborhood") else 0')
edit(check,'report = []','''for phase in expected:
        for mode in ("indexed","neighborhood"):
            assert len([line for line in log.splitlines() if line.startswith(f"SHADOW phase={phase} mode={mode} ") and "rejected=false differences=0 " in line])==1
    report = []''')
edit(strategy,'if mutation || phase == "split"','if mutation || phase == "challenge" || phase == "split"')
edit(check,'if case in ("split","smoke","parallel-10000"','if case in ("challenge","split","smoke","parallel-10000"')
# Additional dependency experiments. They run only for two tiny fixtures.
edit(work,'"github.com/restic/restic/internal/apfs"','"github.com/restic/restic/internal/apfs"\n "github.com/restic/restic/internal/macos"')
edit(work,'arch.SelectByName = matrixSelection(t)', '''arch.SelectByName = matrixSelection(t)
if phase=="unexclude" || os.Getenv("NATIVE_PHASE")=="chain" {
 view:=source.(matrixSource)
 root,e:=filepath.Abs("src")
 workloadOK(t,e)
 arch.SelectByName=func(item string)bool{
   p,e:=view.MetadataPath(item)
   if e!=nil{panic(e)}
   if !macos.IsTimeMachineExcludedAt(item,p){return true}
   if opt.ShadowSeed!=nil{
    st,e:=os.Lstat(p)
    if e!=nil{panic(e)}
    rel,e:=filepath.Rel(root,item)
    if e!=nil{panic(e)}
    oid:=st.Sys().(*syscall.Stat_t).Ino
    opt.ShadowSeed.excluded[oid]=append(opt.ShadowSeed.excluded[oid],filepath.Join("/src",rel))
   }
   return false
 }
}''')
edit(arch,'arch.summary.ItemStats.Add(s)','''arch.summary.ItemStats.Add(s)
 if idx:=arch.Options.ShadowSeed;idx!=nil&&current!=nil&&(idx.chain||os.Getenv("NATIVE_PHASE")=="forkgap"||os.Getenv("NATIVE_PHASE")=="forkids") {
  for _,attr:=range current.ExtendedAttributes{
   if idx.chain||len(attr.Value)>1024{
    idx.external[path.Clean(item)]=true
    if idx.chain && attr.Name=="com.apple.ResourceFork"{idx.forkOwners[path.Clean(item)]=current.Inode}
   }
  }
 }''')
edit(strategy,'planMeter.end(phase,"indexed","plan")','''var noDeps *shadowPlan
if phase=="forkgap"||phase=="unexclude"{
 noDeps,e=index.plan(delta,phase,"omit-deps")
 workloadOK(t,e)
 watch:=func(name string){
  plan.parents[filepath.Dir(name)]=true
  for ;name!="/";name=filepath.Dir(name){plan.marked[name]=true}
 }
 for name:=range index.external{watch(name)}
 for id,names:=range index.excluded{if delta.Contains(id){for _,name:=range names{watch(name)}}}
 fmt.Printf("WATCH phase=%s omitted=%d external=%d extra=%d\\n",phase,len(index.excluded),len(index.external),len(plan.marked)-len(noDeps.marked))
}
planMeter.end(phase,"indexed","plan")''')
edit(strategy,'if unjoined!=nil{modes=', 'if noDeps!=nil{modes=append(modes,"omit-deps")}\nif unjoined!=nil{modes=')
edit(strategy,'case "indexed","neighborhood","omit-owners","omit-delta":','case "indexed","neighborhood","omit-owners","omit-delta","omit-deps":')
edit(strategy,'if mode=="omit-owners"{copyPlan=*unjoined}', 'if mode=="omit-owners"{copyPlan=*unjoined}\n if mode=="omit-deps"{copyPlan=*noDeps}')
edit(strategy,'if mutation || phase == "challenge"', 'if mutation || phase=="forkids" || phase=="forkgap" || phase=="unexclude" || phase == "challenge"')
edit(check,'if case in ("challenge","split","smoke","parallel-10000"', 'if case in ("forkids","forkgap","unexclude","challenge","split","smoke","parallel-10000"')

# Read only the xattr stream links. Keep neither names from other files nor payloads.
edit(api,"ids                    []uint64","""ids []uint64
 ShadowForks map[uint64][]uint64
 ShadowWritten map[uint64]bool""")
edit(api,"p := new(ReplicationChanges)","""p := new(ReplicationChanges)
p.ShadowForks=make(map[uint64][]uint64)
p.ShadowWritten=make(map[uint64]bool)""")
edit(api,"case 4, 5, 6, 7, 8, 10, 11, 12, 13:",'''case 4:
 if op==7 && k>10 && string(buf[n+10:n+k])=="com.apple.ResourceFork\\x00" && v>=12 && le.Uint16(buf[n+k:])&1!=0 {
   sid:=le.Uint64(buf[n+k+4:])
   if sid==0||len(p.ShadowForks)>100000{return nil,errors.New("resource fork budget or identity")}
   p.ShadowForks[id]=append(p.ShadowForks[id],sid)
 }
case 5, 6, 7, 8, 10, 11, 12, 13:''')
edit(api,"p.Payload += length","""if len(p.ShadowWritten)>1000000{return nil,errors.New("write diagnostic budget")}
p.ShadowWritten[sid]=true
p.Payload += length""")
with api.open("a") as f:
    f.write("""
func ShadowSample(path string)uint64{_,sid:=sampleOwner(path);return sid}
func(p *ReplicationChanges) ShadowAddOwner(id uint64)error{
 if err:=p.add(id);err!=nil{return err}
 p.compact()
 return nil
}
""")
shutil.copy(src/"forkprobe.go.txt",Path("internal/apfs/shadow_probe_darwin.go"))
edit(strategy,'planMeter:=repStart()',r'''var ordinary *shadowPlan
if phase=="forkids"{
 ordinary,e=index.plan(delta,phase,"omit-deps")
 workloadOK(t,e)
 z:=mount("ZERO")
 pre:=repStart()
 prior,err:=apfs.CompareReplication(ctx,z,a)
 workloadOK(t,err)
 pre.end(phase,"prior","discovery")
 found,matched,written,repeated,attr,ordinaryIDs,available:=0,0,0,0,0,0,0
 var readings [5][4]int
 for name:=range index.external{
  p:=a.ResolveSnapshotPath(filepath.Join(src,strings.TrimPrefix(name,"/src/")))
  info,err:=os.Lstat(p)
  workloadOK(t,err)
  id:=info.Sys().(*syscall.Stat_t).Ino
  for _,sid:=range prior.ShadowForks[id]{
   found++
   for i:=0;i<5;i++{
    var id2 uint64
    if i==4{id2=apfs.ShadowForkProbe(p,0)}else{id2=apfs.ShadowForkProbe(p+"/..namedfork/rsrc",i)}
    if id2!=0{readings[i][0]++}
    if id2==sid{readings[i][1]++}
    if id2==id{readings[i][2]++}
    if id2!=0&&delta.Contains(id2){readings[i][3]++}
   }
   got:=apfs.ShadowSample(p+"/..namedfork/rsrc")
   if got!=0{available++}
   if got==sid{attr++}
   if got==id{ordinaryIDs++}
   if delta.ShadowWritten[sid]{written++}
   if len(delta.ShadowForks[id])>0{repeated++}
   if delta.Contains(sid){
    matched++
    workloadOK(t,delta.ShadowAddOwner(id))
   }
  }
 }
 for i,method:=range []string{"fork-path","fork-no-follow","fork-fd","fork-fstat","ordinary-path"}{
  v:=readings[i]
  fmt.Printf("FD_ATTR method=%s readable=%d matches_sid=%d matches_inode=%d changed_hits=%d\n",method,v[0],v[1],v[2],v[3])
 }
 fmt.Printf("FORK_IDS baseline=%d matched=%d writes=%d repeated=%d getattr_ok=%d exact_sid=%d inode_only=%d prior_bytes=%d\n",found,matched,written,repeated,available,attr,ordinaryIDs,prior.Bytes)
 if found!=65 || matched!=1 || written!=1{t.Fatal("fork ID hypothesis did not hold")}
}
planMeter:=repStart()''')
edit(strategy,'"github.com/restic/restic/internal/apfs"','"syscall"\n "github.com/restic/restic/internal/apfs"')
edit(strategy,'var noDeps *shadowPlan','noDeps:=ordinary')

shutil.copy(src/"chain.go.txt",pkg/"chain_lab_darwin_test.go")

# Test-only volume binding. Preserve the production Data-volume validator and
# instantiate a separate copy of its checks for the dedicated lab device.
assert os.environ["SCENARIO"]=="chain" and os.environ["ROLLING_UUID"]
native=Path("internal/apfs/native_diff_darwin.go")
pair=native.read_text().split("func nativePair(",1)[1].split("// CompareNative",1)[0]
assert pair.count("DefaultDataVolume")==2
pair=pair.replace("DefaultDataVolume", '"/Volumes/DeltaLabSource"')
with native.open("a") as f:
    f.write("\nfunc rollingPair("+pair+"\n")
rep=Path("internal/apfs/replication_darwin.go")
assert rep.read_text().count("nativePair(ctx, old, current)")==2
rep.write_text(rep.read_text().replace("nativePair(ctx, old, current)","rollingPair(ctx, old, current)"))
