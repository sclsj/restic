//go:build darwin && arm64 && cgo

package archiver

import (
 "fmt"
 "strings"
 "github.com/restic/restic/internal/data"
 "os"
 "path/filepath"
 "testing"
 "time"

 "github.com/restic/restic/internal/apfs"
 "github.com/restic/restic/internal/fs"
 "github.com/restic/restic/internal/fsevents"
 "github.com/restic/restic/internal/repository"
 "github.com/restic/restic/internal/restic"
)

func TestNativeWriterPair(t *testing.T){
 nativeCIOnly(t)
 ctx:=t.Context()
 phase:=os.Getenv("NATIVE_PHASE")
 mount:=func(label string)*apfs.SnapshotHandle{
  name,id:=os.Getenv(label+"_NAME"),os.Getenv(label+"_UUID")
  if name==""||id==""{t.Fatal("missing immutable endpoint")}
  h,err:=apfs.CreateOrResumeSnapshot(ctx,apfs.SnapshotConfig{ExistingName:name,ExistingUUID:id,PreserveExistingMount:true})
  workloadOK(t,err)
  t.Cleanup(func(){workloadOK(t,h.Cleanup())})
  return h
 }
 start:=time.Now()
 old,newer:=mount("OLD"),mount("NEW")
 a,err:=apfs.NativeXID(ctx,old);workloadOK(t,err)
 b,err:=apfs.NativeXID(ctx,newer);workloadOK(t,err)
 fmt.Printf("MOUNTS phase=%s ms=%.3f\n",phase,float64(time.Since(start))/1e6)
 start=time.Now()
 cpu:=workloadCPU(t)
 plan,err:=apfs.CompareNative(ctx,old,newer,a,b,false)
 var opts Options
 selected:="prune"
 if err!=nil{
  fmt.Printf("DECLINED phase=%s reason=%v\n",phase,err)
  opts.ForceReadFiles=true
  selected="full-read"
 }else{
  if plan.WalkIDs!=nil{opts.NativeWalkIDs=plan.WalkIDs;selected="id-walk"}else{opts.FSEventsDirtyIndex=fsevents.NewDirtyPathIndex(plan.Entries)}
  fmt.Printf("PLAN phase=%s paths=%d unresolved=%d extra_links=%d digest=%s\n",phase,plan.Stats.Paths,plan.Stats.Unresolved,plan.Stats.ExtraLinks,plan.Stats.Digest)
 }
 fmt.Printf("ACQUIRE phase=%s selected=%s ms=%.3f cpu_ms=%.3f\n",phase,selected,float64(time.Since(start))/1e6,float64(workloadCPU(t)-cpu)/1e6)
 
 r,backend:=workloadRepo(t)
 parent,_:=measuredRun(t,r,backend,nil,Options{ForceReadFiles:true,APFSSparse:true},"seed",phase,apfs.NewSnapshotFS(fs.NewLocal(),old))

 if err!=nil { t.Errorf("native comparison declined, fallback cannot prove coverage") }
 var expected restic.ID
 for _,mode:=range []string{"forced","native","walk"} {
  fork,storage:=growthFork(t,backend)
  o:=Options{ForceReadFiles:mode=="forced"}
  if mode=="native"{o=opts}
  o.APFSSparse=true
  snap,_:=measuredRun(t,fork,storage,parent,o,mode,phase,apfs.NewSnapshotFS(fs.NewLocal(),newer))
  nodes:=map[string]*data.Node{}
  collectTreeFiles(t,fork,*snap.Tree,"",nodes)
  for path,n:=range nodes{
   if n.Type!=data.NodeTypeFile{continue}
   if !strings.HasPrefix(path,"/src/") || filepath.Clean(path)!=path {t.Fatal(path)}
   dst:=filepath.Join(mode,path)
   workloadOK(t,os.MkdirAll(filepath.Dir(dst),0700))
   f,e:=os.Create(dst);workloadOK(t,e)
   for _,id:=range n.Content {
    buf,e:=fork.LoadBlob(ctx,restic.BlobHandle{Type:restic.DataBlob,ID:id},nil)
    workloadOK(t,e)
    if restic.Hash(buf)!=id{t.Fatal("wrong blob")}
    _,e=f.Write(buf);workloadOK(t,e)
   }
   workloadOK(t,f.Close())
  }
  fmt.Printf("TREE mode=%s id=%s\n",mode,snap.Tree.String())
  if mode=="forced"{expected=*snap.Tree}
  if mode=="native" && expected!=*snap.Tree{t.Error("native tree differs from forced")}
  if mode=="native"{repository.TestCheckRepo(t,fork)}
 }
}
