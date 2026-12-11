package repository

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/restic"
)

type countTreePackBackend struct {
	backend.Backend
	loads int
}
func (b *countTreePackBackend) Load(ctx context.Context,h backend.Handle,length int,offset int64,fn func(io.Reader)error)error {
	if h.Type==backend.PackFile {b.loads++}
	return b.Backend.Load(ctx,h,length,offset,fn)
}

func TestBackupTreeCacheAcrossRepositoryReopen(t *testing.T) {
	r,be:=TestRepositoryWithBackend(t,nil,2,Options{})
	dir:=t.TempDir()
	r.treeBlobCacheDir=dir
	raw:=[]byte(`{"nodes":[]}`)
	id:=restic.Hash(raw)
	err:=r.WithBlobUploader(t.Context(),func(ctx context.Context,u restic.BlobSaverWithAsync)error{
		_,_,_,err:=u.SaveBlob(ctx,restic.TreeBlob,raw,id,false)
		return err
	})
	if err!=nil {t.Fatal(err)}
	b:=&countTreePackBackend{Backend:be}
	reopened:=TestOpenBackend(t,b)
	if err:=reopened.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil {t.Fatal(err)}
	reopened.treeBlobCacheDir=dir
	bh:=restic.BlobHandle{Type:restic.TreeBlob,ID:id}
	got,err:=reopened.LoadBlob(t.Context(),bh,nil)
	if err!=nil||!bytes.Equal(got,raw)||b.loads!=0 {t.Fatalf("cache hit: loads=%d data=%q err=%v",b.loads,got,err)}
	// Local metadata must not be stored as plaintext.
	path:=reopened.cachedTreePath(id)
	cipher,err:=os.ReadFile(path)
	if err!=nil||bytes.Contains(cipher,raw){t.Fatal("missing or plaintext cache")}
	cipher[len(cipher)-1]^=1
	if err:=os.WriteFile(path,cipher,0600);err!=nil{t.Fatal(err)}
	got,err=reopened.LoadBlob(t.Context(),bh,nil)
	if err!=nil||!bytes.Equal(got,raw)||b.loads==0{t.Fatal("corrupt cache did not fall back")}
	loads:=b.loads
	if _,err:=reopened.LoadBlob(t.Context(),bh,nil);err!=nil||b.loads!=loads {t.Fatal("cache did not repair")}
	reopened.clearIndex()
	if _,err:=reopened.LoadBlob(t.Context(),bh,nil);err==nil{t.Fatal("cache authorized a blob absent from current index")}
}
