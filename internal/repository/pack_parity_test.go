package repository

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/restic"
)

func saveParityFixture(t *testing.T,r *Repository,raw []byte)error{
	t.Helper()
	return r.WithBlobUploader(t.Context(),func(ctx context.Context,u restic.BlobSaverWithAsync)error{
		_,_,_,err:=u.SaveBlob(ctx,restic.DataBlob,raw,restic.ID{},false)
		return err
	})
}
func getParityPack(t *testing.T,r *Repository,raw []byte)backend.Handle{
	t.Helper()
	p:=r.idx.Lookup(restic.BlobHandle{Type:restic.DataBlob,ID:restic.Hash(raw)})
	if len(p)!=1{t.Fatalf("expected one pack: %d",len(p))}
	return backend.Handle{Type:backend.PackFile,Name:p[0].PackID().String()}
}
func readParityObject(t *testing.T,b backend.Backend,h backend.Handle)[]byte{
	t.Helper()
	var raw []byte
	if err:=b.Load(t.Context(),h,0,0,func(rd io.Reader)error{var err error;raw,err=io.ReadAll(rd);return err});err!=nil{t.Fatal(err)}
	return raw
}
func replaceParityObject(t *testing.T,b backend.Backend,h backend.Handle,raw []byte){
	t.Helper()
	if err:=b.Remove(t.Context(),h);err!=nil{t.Fatal(err)}
	if err:=b.Save(t.Context(),h,backend.NewByteReader(raw,b.Hasher()));err!=nil{t.Fatal(err)}
}
func TestEncryptedPackParityRecovery(t *testing.T){
	raw:=bytes.Repeat([]byte("encrypted repository fixture "),4096)
	r,b:=TestRepositoryWithBackend(t,nil,2,Options{PackParity:true,Compression:CompressionOff})
	if err:=saveParityFixture(t,r,raw);err!=nil{t.Fatal(err)}
	h:=getParityPack(t,r,raw)
	id,err:=restic.ParseID(h.Name);if err!=nil{t.Fatal(err)}
	side:=readParityObject(t,b,parityHandle(id))
	cipher:=readParityObject(t,b,h)
	if bytes.Contains(side,[]byte("encrypted repository fixture"))||bytes.Contains(cipher,[]byte("encrypted repository fixture")){t.Fatal("plaintext leaked")}
	if restic.Hash(cipher)!=id{t.Fatal("ordinary pack identity changed")}
	broken:=append([]byte(nil),cipher...);broken[17]^=1
	replaceParityObject(t,b,h,broken)
	reopened:=TestOpenBackend(t,b)
	if err:=reopened.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil{t.Fatal(err)}
	bh:=restic.BlobHandle{Type:restic.DataBlob,ID:restic.Hash(raw)}
	if _,err:=reopened.LoadBlob(t.Context(),bh,nil);err==nil{t.Fatal("corrupt pack accepted without FEC")}
	reopened.opts.PackParity=true
	got,err:=reopened.LoadBlob(t.Context(),bh,nil)
	if err!=nil||!bytes.Equal(got,raw){t.Fatalf("FEC recovery: %v",err)}
	if !bytes.Equal(readParityObject(t,b,h),broken){t.Fatal("read recovery rewrote backend")}
	// Actual truncation within two data shards must also be reconstructable.
	replaceParityObject(t,b,h,cipher[:len(cipher)-len(cipher)/10])
	reconstructed,err:=reopened.reconstructPack(t.Context(),id,false)
	if err!=nil||!bytes.Equal(reconstructed,cipher){t.Fatalf("truncation repair: %v",err)}
	// A tampered sidecar may not authorize reconstruction.
	side[len(side)-1]^=1
	replaceParityObject(t,b,parityHandle(id),side)
	replaceParityObject(t,b,h,broken)
	if _,err:=reopened.LoadBlob(t.Context(),bh,nil);err==nil{t.Fatal("tampered parity accepted")}
}

type parityFailBackend struct{backend.Backend; mode string}
func (b *parityFailBackend) SupportsPackParity()bool{return true}
func (b *parityFailBackend) Save(ctx context.Context,h backend.Handle,rd backend.RewindReader)error{
	if h.Type==backend.ParityFile{
		switch b.mode{
		case "partial":
			return b.Backend.Save(ctx,h,backend.NewByteReader([]byte("partial"),b.Hasher()))
		case "same-size":
			raw,err:=io.ReadAll(rd);if err!=nil{return err}
			raw[len(raw)/2]^=1
			return b.Backend.Save(ctx,h,backend.NewByteReader(raw,b.Hasher()))
		case "lost-ack":
			if err:=b.Backend.Save(ctx,h,rd);err!=nil{return err}
		}
		return fmt.Errorf("injected parity upload failure")
	}
	return b.Backend.Save(ctx,h,rd)
}
func TestParityFailurePreventsIndexPublication(t *testing.T){
	for _,mode:=range []string{"fail","partial","same-size","lost-ack"}{
		t.Run(mode,func(t *testing.T){
			b:=&parityFailBackend{Backend:TestBackend(t),mode:mode}
			r,_:=TestRepositoryWithBackend(t,b,2,Options{PackParity:true})
			raw:=[]byte("must not publish")
			if err:=saveParityFixture(t,r,raw);err==nil{t.Fatal("failed parity upload reported success")}
			reopened:=TestOpenBackend(t,b)
			if err:=reopened.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil{t.Fatal(err)}
			if len(reopened.idx.Lookup(restic.BlobHandle{Type:restic.DataBlob,ID:restic.Hash(raw)}))!=0{t.Fatal("published index without committed parity")}
		})
	}
}
