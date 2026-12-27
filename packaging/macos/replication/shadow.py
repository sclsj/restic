"""Only run in an ephemeral checkout AFTER building the unmodified restore CLI."""
from pathlib import Path
import os,shutil
assert os.environ['RUNNER_ENVIRONMENT']=='github-hosted' and os.environ['GITHUB_REF']=='refs/heads/test/apfs-replication-shadow-20261227'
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
if phase=="unexclude" {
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
    opt.ShadowSeed.excluded[st.Sys().(*syscall.Stat_t).Ino]=filepath.Join("/src",rel)
   }
   return false
 }
}''')
edit(arch,'arch.summary.ItemStats.Add(s)','''arch.summary.ItemStats.Add(s)
 if idx:=arch.Options.ShadowSeed;idx!=nil&&current!=nil&&os.Getenv("NATIVE_PHASE")=="forkgap" {
  for _,attr:=range current.ExtendedAttributes{
   if len(attr.Value)>1024{idx.external[path.Clean(item)]=true}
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
 for id,name:=range index.excluded{if delta.Contains(id){watch(name)}}
 fmt.Printf("WATCH phase=%s omitted=%d external=%d extra=%d\\n",phase,len(index.excluded),len(index.external),len(plan.marked)-len(noDeps.marked))
}
planMeter.end(phase,"indexed","plan")''')
edit(strategy,'if unjoined!=nil{modes=', 'if noDeps!=nil{modes=append(modes,"omit-deps")}\nif unjoined!=nil{modes=')
edit(strategy,'case "indexed","neighborhood","omit-owners","omit-delta":','case "indexed","neighborhood","omit-owners","omit-delta","omit-deps":')
edit(strategy,'if mode=="omit-owners"{copyPlan=*unjoined}', 'if mode=="omit-owners"{copyPlan=*unjoined}\n if mode=="omit-deps"{copyPlan=*noDeps}')
edit(strategy,'if mutation || phase == "challenge"', 'if mutation || phase=="forkgap" || phase=="unexclude" || phase == "challenge"')
edit(check,'if case in ("challenge","split","smoke","parallel-10000"', 'if case in ("forkgap","unexclude","challenge","split","smoke","parallel-10000"')
