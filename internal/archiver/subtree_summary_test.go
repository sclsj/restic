package archiver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

type summaryTestRepo struct {
	*repository.Repository
	cache map[restic.ID][]byte
	treeLoads int
	absent restic.BlobHandle
}
func (r *summaryTestRepo) LoadBackupSubtreeSummary(id restic.ID)[]byte{return r.cache[id]}
func (r *summaryTestRepo) StoreBackupSubtreeSummary(id restic.ID,b []byte){r.cache[id]=append([]byte(nil),b...)}
func (r *summaryTestRepo) LoadBlob(ctx context.Context,h restic.BlobHandle,b []byte)([]byte,error){
	if h.Type==restic.TreeBlob{r.treeLoads++}
	return r.Repository.LoadBlob(ctx,h,b)
}
func (r *summaryTestRepo) LookupBlobSize(h restic.BlobHandle)(uint,bool){
	if h==r.absent{return 0,false}
	return r.Repository.LookupBlobSize(h)
}

func TestSkippedSubtreeSummaryRechecksEveryReference(t *testing.T){
	root:=t.TempDir()
	if err:=os.Mkdir(filepath.Join(root,"nested"),0700);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile(filepath.Join(root,"nested","file"),[]byte("payload"),0600);err!=nil{t.Fatal(err)}
	repo:=repository.TestRepository(t)
	sn,_,_,err:=New(repo,fs.NewLocal(),Options{}).Snapshot(t.Context(),[]string{root},SnapshotOptions{Time:time.Now()})
	if err!=nil{t.Fatal(err)}
	r:=&summaryTestRepo{Repository:repo,cache:map[restic.ID][]byte{}}
	a:=New(r,fs.NewLocal(),Options{})
	first,ok:=a.inspectSkippedSubtree(t.Context(),*sn.Tree)
	if !ok||first.Files!=1||first.Bytes!=7||r.treeLoads==0{t.Fatalf("cold summary failed: %+v",first)}
	r.treeLoads=0
	second,ok:=a.inspectSkippedSubtree(t.Context(),*sn.Tree)
	if !ok||second.Files!=first.Files||second.Bytes!=first.Bytes||second.Dirs!=first.Dirs||r.treeLoads!=0{t.Fatal("warm summary walked repository trees")}
	for _,ref:=range first.Refs{
		r.absent=ref.Handle
		if _,ok:=a.inspectSkippedSubtree(t.Context(),*sn.Tree);ok{t.Fatalf("missing reference accepted: %v",ref.Handle)}
	}
	r.absent=restic.BlobHandle{}
	r.cache[*sn.Tree]=[]byte("corrupt")
	r.treeLoads=0
	if _,ok:=a.inspectSkippedSubtree(t.Context(),*sn.Tree);!ok||r.treeLoads==0{t.Fatal("corrupt cache did not revalidate")}
}
