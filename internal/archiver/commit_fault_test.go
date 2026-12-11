package archiver

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/backend/mem"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// commitFaultBackend models both a failure before persistence and a lost
// acknowledgement after persistence. An error does not prove an object is absent.
type commitFaultBackend struct {
	backend.Backend
	kind backend.FileType
	after bool
	partial bool
	armed atomic.Bool
	hits atomic.Uint64
}

func (b *commitFaultBackend) Save(ctx context.Context,h backend.Handle,r backend.RewindReader) error {
	if !b.armed.Load() || h.Type!=b.kind {
		return b.Backend.Save(ctx,h,r)
	}
	b.hits.Add(1)
	if b.partial {
		// Simulate a killed remote writer leaving a truncated object but
		// returning failure. No index or snapshot may authorize this pack.
		buf:=make([]byte,min(int64(17),r.Length()))
		if _,err:=io.ReadFull(r,buf);err!=nil{return err}
		if err:=b.Backend.Save(ctx,h,backend.NewByteReader(buf,b.Backend.Hasher()));err!=nil{return err}
	}
	if b.after {
		if err:=b.Backend.Save(ctx,h,r);err!=nil {return err}
	}
	return fmt.Errorf("injected storage failure for %v (after=%v)",h.Type,b.after)
}

func TestRepositoryCommitBoundaryFailures(t *testing.T) {
	for _,kind:=range []backend.FileType{backend.PackFile,backend.IndexFile,backend.SnapshotFile} {
		modes:=[]string{"before","after"}
		if kind==backend.PackFile{modes=append(modes,"partial")}
		for _,mode:=range modes {
			after:=mode=="after"
			t.Run(fmt.Sprintf("%v/%s",kind,mode),func(t *testing.T){
				ctx,cancel:=context.WithTimeout(t.Context(),45*time.Second)
				defer cancel()
				b:=&commitFaultBackend{Backend:mem.New(),kind:kind,after:after,partial:mode=="partial"}
				repo,_:=repository.TestRepositoryWithBackend(t,b,2,repository.Options{})
				dir:=t.TempDir()
				source:=filepath.Join(dir,"file")
				old:=[]byte("old successfully committed contents")
				next:=[]byte("new content that must survive retry")
				if err:=os.WriteFile(source,old,0600);err!=nil {t.Fatal(err)}
				_,oldID,_,err:=New(repo,fs.NewLocal(),Options{}).Snapshot(ctx,[]string{dir},SnapshotOptions{Time:time.Now()})
				if err!=nil {t.Fatal(err)}
				if err:=os.WriteFile(source,next,0600);err!=nil {t.Fatal(err)}
				parent,err:=data.LoadSnapshot(ctx,repo,oldID)
				if err!=nil {t.Fatal(err)}

				b.armed.Store(true)
				_,failedID,_,err:=New(repo,fs.NewLocal(),Options{ForceReadFiles:true}).Snapshot(ctx,[]string{dir},SnapshotOptions{ParentSnapshot:parent,Time:time.Now()})
				b.armed.Store(false)
				if b.hits.Load()==0 {t.Fatal("injection point was not reached")}
				if err==nil || !failedID.IsNull() {t.Fatalf("failed operation certified a snapshot: id=%v err=%v",failedID,err)}

				// Discard all volatile index/uploader state. Only backend-persisted
				// data may influence recovery, just like restarting restic.
				reopened:=repository.TestOpenBackend(t,b)
				if err:=reopened.LoadIndex(ctx,restic.NoopTerminalCounterFactory);err!=nil {t.Fatal(err)}
				visible:=make(map[restic.ID]bool)
				if err:=b.List(ctx,backend.SnapshotFile,func(fi backend.FileInfo)error{
					id,err:=restic.ParseID(fi.Name)
					if err!=nil {return err}
					visible[id]=true
					return nil
				});err!=nil {t.Fatal(err)}
				if !visible[oldID] {t.Fatal("previous snapshot disappeared after failed upload")}
				for id:=range visible {
					sn,err:=data.LoadSnapshot(ctx,reopened,id)
					if err!=nil {t.Fatal(err)}
					got:=readArchivedFileBytes(t,ctx,reopened,*sn.Tree,source)
					want:=next
					if id==oldID {want=old}
					if !bytes.Equal(got,want) {t.Fatalf("visible snapshot %s has incorrect logical bytes",id)}
				}
				// No publication is allowed before pack/index persistence succeeds.
				// A lost snapshot acknowledgement may leave a complete snapshot visible.
				if !(kind==backend.SnapshotFile && after) && len(visible)!=1 {
					t.Fatalf("snapshot published after a pre-publication failure: %v",visible)
				}
				// Retry from the verified old parent. A failed transaction must not
				// make us skip the changed source or reference absent remote blobs.
				parent,err=data.LoadSnapshot(ctx,reopened,oldID)
				if err!=nil {t.Fatal(err)}
				sn,id,_,err:=New(reopened,fs.NewLocal(),Options{ForceReadFiles:true}).Snapshot(ctx,[]string{dir},SnapshotOptions{ParentSnapshot:parent,Time:time.Now()})
				if err!=nil || id.IsNull() {t.Fatalf("retry: %v",err)}
				// Verify again using a fresh reader rather than uploader state.
				reader:=repository.TestOpenBackend(t,b)
				if err:=reader.LoadIndex(ctx,restic.NoopTerminalCounterFactory);err!=nil {t.Fatal(err)}
				sn,err=data.LoadSnapshot(ctx,reader,id)
				if err!=nil {t.Fatal(err)}
				if got:=readArchivedFileBytes(t,ctx,reader,*sn.Tree,source);!bytes.Equal(got,next) {t.Fatalf("retry lost source content: %q",got)}
				previous,err:=data.LoadSnapshot(ctx,reader,oldID)
				if err!=nil {t.Fatal(err)}
				if got:=readArchivedFileBytes(t,ctx,reader,*previous.Tree,source);!bytes.Equal(got,old) {t.Fatal("retry altered previous snapshot")}
			})
		}
	}
}
