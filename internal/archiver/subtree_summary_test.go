package archiver

import (
	"context"
	"fmt"
	"reflect"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend/cache"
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
func (r *summaryTestRepo) BackupSubtreeSummaryEnabled()bool{return true}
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


// Measure tree parsing versus cached reference checking on the same fixture.
func BenchmarkSkippedSubtreeSummary(b *testing.B){
	root:=b.TempDir()
	for i:=0;i<64;i++{
		dir:=filepath.Join(root,fmt.Sprintf("d%03d",i))
		if err:=os.Mkdir(dir,0700);err!=nil{b.Fatal(err)}
		for j:=0;j<32;j++{
			if err:=os.WriteFile(filepath.Join(dir,fmt.Sprintf("f%03d",j)),[]byte(fmt.Sprintf("content %d %d",i,j)),0600);err!=nil{b.Fatal(err)}
		}
	}
	repo:=repository.TestRepository(b)
	sn,_,_,err:=New(repo,fs.NewLocal(),Options{}).Snapshot(b.Context(),[]string{root},SnapshotOptions{Time:time.Now()})
	if err!=nil{b.Fatal(err)}
	r:=&summaryTestRepo{Repository:repo,cache:map[restic.ID][]byte{}}
	a:=New(r,fs.NewLocal(),Options{})
	if _,ok:=a.inspectSkippedSubtree(b.Context(),*sn.Tree);!ok{b.Fatal("seed summary")}
	b.Run("warm",func(b *testing.B){
		r.treeLoads=0
		b.ReportAllocs()
		for b.Loop(){if _,ok:=a.inspectSkippedSubtree(b.Context(),*sn.Tree);!ok{b.Fatal("warm validation")}}
		b.ReportMetric(float64(r.treeLoads)/float64(b.N),"tree-loads/op")
	})
	b.Run("cold",func(b *testing.B){
		r.treeLoads=0
		b.ReportAllocs()
		for b.Loop(){delete(r.cache,*sn.Tree);if _,ok:=a.inspectSkippedSubtree(b.Context(),*sn.Tree);!ok{b.Fatal("cold validation")}}
		b.ReportMetric(float64(r.treeLoads)/float64(b.N),"tree-loads/op")
	})
	// Exercise the production encrypted local file cache, not the map stub.
	localCache,err:=cache.New(repo.Config().ID.String(),b.TempDir())
	if err!=nil{b.Fatal(err)}
	repo.UseCache(localCache,b.Logf)
	if err:=repo.EnableBackupTreeCache();err!=nil{b.Fatal(err)}
	defer repo.CloseBackupTreeCache()
	disk:=&summaryDiskRepo{Repository:repo}
	da:=New(disk,fs.NewLocal(),Options{})
	if _,ok:=da.inspectSkippedSubtree(b.Context(),*sn.Tree);!ok{b.Fatal("seed encrypted disk summary")}
	b.Run("warm-encrypted-disk",func(b *testing.B){
		disk.treeLoads=0
		b.ReportAllocs()
		for b.Loop(){if _,ok:=da.inspectSkippedSubtree(b.Context(),*sn.Tree);!ok{b.Fatal("disk validation")}}
		if disk.treeLoads!=0{b.Fatal("encrypted summary missed")}
		b.ReportMetric(float64(disk.treeLoads)/float64(b.N),"tree-loads/op")
	})
}

type summaryDiskRepo struct{*repository.Repository;treeLoads int}
func (r *summaryDiskRepo) LoadBlob(ctx context.Context,h restic.BlobHandle,b []byte)([]byte,error){
	if h.Type==restic.TreeBlob{r.treeLoads++}
	return r.Repository.LoadBlob(ctx,h,b)
}


func TestSubtreeSummaryBinaryEncoding(t *testing.T){
	id:=restic.Hash([]byte("root"))
	s:=subtreeSummary{Version:subtreeSummaryVersion,Tree:id,Files:3,Dirs:2,Bytes:123,Refs:[]subtreeRef{
		{restic.BlobHandle{Type:restic.TreeBlob,ID:id},100},
		{restic.BlobHandle{Type:restic.DataBlob,ID:restic.Hash([]byte("data"))},123},
	}}
	raw:=s.encode()
	if len(raw)!=146{t.Fatalf("unexpected encoded size %d",len(raw))}
	var got subtreeSummary
	if !got.decode(raw)||!reflect.DeepEqual(s,got){t.Fatal("round trip")}
	for i:=0;i<len(raw);i++{
		if got.decode(raw[:i]){t.Fatalf("accepted truncated summary at %d",i)}
	}
	for _,off:=range []int{0,60,64}{
		wrong:=append([]byte(nil),raw...);wrong[off]=255
		if got.decode(wrong){t.Fatalf("accepted invalid field at %d",off)}
	}
	if got.decode(append(raw,0)){t.Fatal("accepted trailing bytes")}
}
