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
	repo:=repository.TestRepository(t)
	a:=remountedFixtureFS{fs.NewLocal(),100,42}
	b:=remountedFixtureFS{fs.NewLocal(),101,42}
	ctx:=t.Context()
	first,id,_,err:=New(repo,a,Options{}).Snapshot(ctx,[]string{root},SnapshotOptions{Time:time.Now()})
	if err!=nil||id.IsNull(){t.Fatalf("first backup: %v",err)}
	// The clean index skips descendants but regenerates the directory node.
	// This is exactly the path exercised by the Monterey Stage D failure.
	for _,opts:=range []Options{{FSEventsDirtyIndex:fsevents.NewDirtyPathIndex(nil)},{ForceReadFiles:true}}{
		_,next,_,err:=New(repo,b,opts).Snapshot(ctx,[]string{root},SnapshotOptions{Time:time.Now(),ParentSnapshot:first,SkipIfUnchanged:true})
		if err!=nil||!next.IsNull(){t.Fatalf("unchanged remount published new backup: %v %v",next,err)}
	}
}
