package archiver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Model two mounts of the same source volume. Stat/ToNode expose matching raw
// mount metadata; only the separate archive identity is stable.
type remountedFixtureFS struct{fs.FS;mount,source uint64}
type remountedFixtureFile struct{fs.File;mount,source uint64}
func (s remountedFixtureFS) OpenFile(p string,flags int,metadataOnly bool)(fs.File,error){
	f,err:=s.FS.OpenFile(p,flags,metadataOnly)
	if err!=nil{return nil,err}
	return remountedFixtureFile{f,s.mount,s.source},nil
}
func (f remountedFixtureFile) Stat()(*fs.ExtendedFileInfo,error){
	fi,err:=f.File.Stat()
	if err!=nil{return nil,err}
	c:=*fi;c.DeviceID=f.mount
	return &c,nil
}
func (f remountedFixtureFile) ToNode(ignore bool,warn func(string,...any))(*data.Node,error){
	n,err:=f.File.ToNode(ignore,warn)
	if n!=nil{n.DeviceID=f.mount}
	return n,err
}
func (f remountedFixtureFile) ArchiveDeviceID()uint64{return f.source}

func TestAPFSRemountDoesNotChangeArchiveTree(t *testing.T){
	root:=t.TempDir()
	if err:=os.Mkdir(filepath.Join(root,"src"),0700);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile(filepath.Join(root,"src","file"),[]byte("unchanged"),0600);err!=nil{t.Fatal(err)}
	// A real APFS snapshot freezes ancestors too, but the fixture uses the
	// live filesystem. Exclude unrelated temporary-directory ancestors from
	// the archived tree, matching the real CLI test’s relative src target.
	t.Chdir(root)
	repo:=repository.TestRepository(t)
	a:=remountedFixtureFS{fs.NewLocal(),100,42}
	b:=remountedFixtureFS{fs.NewLocal(),101,42}
	ctx:=t.Context()
	first,id,_,err:=New(repo,a,Options{}).Snapshot(ctx,[]string{"src"},SnapshotOptions{Time:time.Now()})
	if err!=nil||id.IsNull(){t.Fatalf("first backup: %v",err)}
	// The clean index skips descendants but regenerates the directory node.
	// This is exactly the path exercised by the Monterey Stage D failure.
	for i,opts:=range []Options{{FSEventsDirtyIndex:fsevents.NewDirtyPathIndex(nil)},{ForceReadFiles:true}}{
		got,next,_,err:=New(repo,b,opts).Snapshot(ctx,[]string{"src"},SnapshotOptions{Time:time.Now(),ParentSnapshot:first,SkipIfUnchanged:true})
		if err!=nil{t.Fatalf("mode %d: %v",i,err)}
		if !next.IsNull(){
			dumpRemountTree(t,repo,*first.Tree,"parent")
			if got!=nil&&got.Tree!=nil{dumpRemountTree(t,repo,*got.Tree,"current")}
			t.Fatalf("mode %d: unchanged remount published new backup: %v",i,next)
		}
	}
}


func dumpRemountTree(t *testing.T,repo restic.Loader,id restic.ID,label string){
	t.Helper()
	raw,err:=repo.LoadBlob(t.Context(),restic.BlobHandle{ID:id,Type:restic.TreeBlob},nil)
	t.Logf("%s tree %s: %s (%v)",label,id,raw,err)
	tr,err:=data.LoadTree(t.Context(),repo,id)
	if err!=nil{return}
	for item:=range tr{
		if item.Error==nil&&item.Node!=nil&&item.Node.Subtree!=nil{dumpRemountTree(t,repo,*item.Node.Subtree,label+"/"+item.Node.Name)}
	}
}

func TestAPFSRemountHardlinkArchiveIdentity(t *testing.T){
	root:=t.TempDir()
	t.Chdir(root)
	if err:=os.Mkdir("src",0700);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile("src/a",[]byte("linked"),0600);err!=nil{t.Fatal(err)}
	if err:=os.Link("src/a","src/b");err!=nil{t.Skipf("hardlinks unavailable: %v",err)}
	repo:=repository.TestRepository(t)
	a:=remountedFixtureFS{fs.NewLocal(),100,42}
	b:=remountedFixtureFS{fs.NewLocal(),101,42}
	first,_,_,err:=New(repo,a,Options{}).Snapshot(t.Context(),[]string{"src"},SnapshotOptions{Time:time.Now()})
	if err!=nil{t.Fatal(err)}
	got,id,_,err:=New(repo,b,Options{ForceReadFiles:true}).Snapshot(t.Context(),[]string{"src"},SnapshotOptions{Time:time.Now(),ParentSnapshot:first,SkipIfUnchanged:true})
	if err!=nil{t.Fatal(err)}
	if !id.IsNull(){
		dumpRemountTree(t,repo,*first.Tree,"parent")
		if got!=nil&&got.Tree!=nil{dumpRemountTree(t,repo,*got.Tree,"current")}
		t.Fatal("hardlink remount changed archived tree")
	}
	tr,err:=data.LoadTree(t.Context(),repo,*first.Tree)
	if err!=nil{t.Fatal(err)}
	var sub *restic.ID
	for item:=range tr{if item.Error!=nil{t.Fatal(item.Error)};if item.Node.Name=="src"{sub=item.Node.Subtree}}
	if sub==nil{t.Fatal("missing src")}
	children,err:=data.LoadTree(t.Context(),repo,*sub)
	if err!=nil{t.Fatal(err)}
	var inode uint64
	count:=0
	for item:=range children{
		if item.Error!=nil{t.Fatal(item.Error)}
		n:=item.Node
		if n.DeviceID!=42||n.Links!=2{t.Fatalf("wrong hardlink metadata: %+v",n)}
		if count>0&&inode!=n.Inode{t.Fatal("hardlink group lost")}
		inode=n.Inode;count++
	}
	if count!=2{t.Fatal("missing hardlink entries")}
}
