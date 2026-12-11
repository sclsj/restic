package archiver

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
)

type countingFS struct {
	fs.FS
	opens atomic.Uint64
	stats atomic.Uint64
}

func (s *countingFS) OpenFile(name string,flag int,metadataOnly bool)(fs.File,error) {
	s.opens.Add(1)
	return s.FS.OpenFile(name,flag,metadataOnly)
}

func (s *countingFS) Lstat(name string)(*fs.ExtendedFileInfo,error) {
	s.stats.Add(1)
	return s.FS.Lstat(name)
}

func BenchmarkCertifiedBackupTraversal(b *testing.B) {
	root:=b.TempDir()
	repo:=repository.TestRepository(b)
	payload:=make([]byte,4096)
	for i:=range payload {payload[i]=byte(i%251)}
	for i:=0;i<32;i++ {
		dir:=filepath.Join(root,fmt.Sprintf("dir%02d",i),"nested")
		if err:=os.MkdirAll(dir,0700);err!=nil {b.Fatal(err)}
		for j:=0;j<32;j++ {
			if err:=os.WriteFile(filepath.Join(dir,fmt.Sprintf("file%02d",j)),payload,0600);err!=nil {b.Fatal(err)}
		}
	}
	ctx:=b.Context()
	_,id,_,err:=New(repo,fs.NewLocal(),Options{}).Snapshot(ctx,[]string{root},SnapshotOptions{Time:time.Now()})
	if err!=nil {b.Fatal(err)}
	parent,err:=data.LoadSnapshot(ctx,repo,id)
	if err!=nil {b.Fatal(err)}
	for _,tc:=range []struct{name string;options Options}{
		{"stat-traversal",Options{}},
		{"full-content-read",Options{ForceReadFiles:true}},
		{"certified-clean",Options{FSEventsDirtyIndex:fsevents.NewDirtyPathIndex(nil)}},
		{"certified-one-dirty-dir",Options{FSEventsDirtyIndex:fsevents.NewDirtyPathIndex([]fsevents.DirtyEntry{{Path:filepath.Join(root,"dir00"),MustScanSubDirs:true}})}},
	} {
		b.Run(tc.name,func(b *testing.B){
			counted:=&countingFS{FS:fs.NewLocal()}
			b.ReportAllocs()
			for b.Loop() {
				sn,id,_,err:=New(repo,counted,tc.options).Snapshot(ctx,[]string{root},SnapshotOptions{ParentSnapshot:parent,Time:time.Now(),SkipIfUnchanged:true})
				if err!=nil {b.Fatal(err)}
				if sn!=nil||!id.IsNull(){b.Fatal("unchanged fixture unexpectedly produced a different tree")}
			}
			b.ReportMetric(float64(counted.opens.Load())/float64(b.N),"opens/op")
			b.ReportMetric(float64(counted.stats.Load())/float64(b.N),"lstats/op")
		})
	}
}
