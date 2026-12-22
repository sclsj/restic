//go:build darwin && arm64 && cgo

package archiver

import (
 "fmt"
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

func nativeCIOnly(t *testing.T) {
 t.Helper()
 if os.Getenv("GITHUB_ACTIONS")!="true"||os.Getenv("RESTIC_EPHEMERAL_MAC")!="1"||os.Getuid()!=0||os.Getenv("NATIVE_PHASE")==""{t.Skip("disposable hosted synthetic source only")}
 root,err:=os.Getwd()
 workloadOK(t,err)
 if filepath.Dir(root)!="/private/tmp"||!filepath.IsAbs(root){t.Fatalf("invalid test directory %s",root)}
}

// TestNativeTimedPair never creates a source snapshot. The fixture driver
// supplies two existing, immutable source IDs and owns all synthetic data.
func TestNativeTimedPair(t *testing.T){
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
 if os.Getenv("NATIVE_CALIBRATE")!="1" { return }
 r,backend:=workloadRepo(t)
 parent,_:=measuredRun(t,r,backend,nil,Options{ForceReadFiles:true,APFSSparse:true},"seed",phase,apfs.NewSnapshotFS(fs.NewLocal(),old))
 var tree restic.ID
 modes:=[]string{"native","walk","forced"}
 if os.Getenv("NATIVE_WALK_FIRST")=="1"{modes[0],modes[1]=modes[1],modes[0]}
 for _,mode:=range modes {
  fork,storage:=growthFork(t,backend)
  o:=Options{}
  if mode=="native"{o=opts}
  if mode=="forced"{o.ForceReadFiles=true}
  o.APFSSparse=true
  snap,sum:=measuredRun(t,fork,storage,parent,o,mode,phase,apfs.NewSnapshotFS(fs.NewLocal(),newer))
  if !tree.IsNull() && tree!=*snap.Tree{t.Fatalf("tree mismatch %s phase %s: %s != %s", mode,phase,tree.String(),snap.Tree.String())}
  tree=*snap.Tree
  if mode=="forced" && os.Getenv("NATIVE_SPARSE")!="1"{verifyWorkload(t,fork,snap,sum)}
  if mode=="native"{repository.TestCheckRepo(t,fork)}
 }
 fmt.Printf("MATCH phase=%s tree=%s\n",phase,tree.String())
}

func TestNativeMixedStep(t *testing.T) {
 nativeCIOnly(t)
 phase:=os.Getenv("NATIVE_PHASE")
 if phase=="initial" {mixedSource(t);return}
 editWorkload(t,phase)
}
