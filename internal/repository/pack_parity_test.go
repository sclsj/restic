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
	// A new session must not recover from a tampered sidecar. The original
	// session may legitimately retain the already verified ciphertext.
	fresh:=TestOpenBackend(t,b)
	fresh.opts.PackParity=true
	if err:=fresh.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil{t.Fatal(err)}
	if _,err:=fresh.LoadBlob(t.Context(),bh,nil);err==nil{t.Fatal("tampered parity accepted")}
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


func TestParityInventoryBackfillAndFailClosed(t *testing.T){
	r,b:=TestRepositoryWithBackend(t,nil,2,Options{})
	raw:=[]byte("old deduplicated pack without parity")
	if err:=saveParityFixture(t,r,raw);err!=nil{t.Fatal(err)}
	h:=getParityPack(t,r,raw)
	id,err:=restic.ParseID(h.Name);if err!=nil{t.Fatal(err)}
	cipher:=readParityObject(t,b,h)
	r.opts.PackParity=true
	if stats,err:=r.AuditPackParity(t.Context(),false,nil);err==nil||stats.Missing!=1||stats.Protected!=0{t.Fatalf("missing sidecar audit: %+v %v",stats,err)}
	if stats,err:=r.AuditPackParity(t.Context(),true,nil);err!=nil||stats.Added!=1||stats.Protected!=1{t.Fatalf("backfill: %+v %v",stats,err)}
	side:=readParityObject(t,b,parityHandle(id))
	if stats,err:=r.AuditPackParity(t.Context(),true,nil);err!=nil||stats.Added!=0||stats.Protected!=1{t.Fatalf("idempotent backfill: %+v %v",stats,err)}
	if !bytes.Equal(side,readParityObject(t,b,parityHandle(id)))||!bytes.Equal(cipher,readParityObject(t,b,h)){t.Fatal("backfill modified existing object")}
	side[len(side)-1]^=1
	replaceParityObject(t,b,parityHandle(id),side)
	if stats,err:=r.AuditPackParity(t.Context(),true,nil);err==nil||stats.Invalid!=1{t.Fatalf("tampered sidecar: %+v %v",stats,err)}
	if !bytes.Equal(side,readParityObject(t,b,parityHandle(id))){t.Fatal("overwrote invalid sidecar")}
	if err:=b.Remove(t.Context(),parityHandle(id));err!=nil{t.Fatal(err)}
	broken:=append([]byte(nil),cipher...);broken[17]^=1
	replaceParityObject(t,b,h,broken)
	if stats,err:=r.AuditPackParity(t.Context(),true,nil);err==nil||stats.Invalid!=1{t.Fatalf("corrupt original: %+v %v",stats,err)}
	if _,err:=b.Stat(t.Context(),parityHandle(id));!b.IsNotExist(err){t.Fatal("generated parity for corrupt pack")}
	replaceParityObject(t,b,h,cipher)
	if _,err:=r.AuditPackParity(t.Context(),true,nil);err!=nil{t.Fatal(err)}
	if err:=b.Remove(t.Context(),h);err!=nil{t.Fatal(err)}
	if stats,err:=r.AuditPackParity(t.Context(),false,nil);err==nil||stats.MissingPack!=1||stats.Orphan!=1{t.Fatalf("missing pack: %+v %v",stats,err)}
	if _,err:=b.Stat(t.Context(),parityHandle(id));err!=nil{t.Fatal("deleted orphan sidecar")}
}


func TestPersistentParityPolicyAcrossReopen(t *testing.T){
	r,b:=TestRepositoryWithBackend(t,nil,2,Options{PackParity:true})
	raw:=[]byte("first protected pack")
	if err:=saveParityFixture(t,r,raw);err!=nil{t.Fatal(err)}
	if _,err:=r.AuditPackParity(t.Context(),false,nil);err!=nil{t.Fatal(err)}
	if err:=r.EnablePackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	marker:=readParityObject(t,b,parityPolicyHandle())
	reopened:=TestOpenBackend(t,b)
	if reopened.opts.PackParity{t.Fatal("fixture unexpectedly enabled parity before refresh")}
	if err:=reopened.RefreshPackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	if !reopened.opts.PackParity||!reopened.parityPolicyRequired{t.Fatal("persistent policy not loaded")}
	if err:=reopened.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil{t.Fatal(err)}
	if err:=saveParityFixture(t,reopened,[]byte("new blob without explicit flag"));err!=nil{t.Fatal(err)}
	if stats,err:=reopened.AuditPackParity(t.Context(),false,nil);err!=nil||stats.Protected!=2{t.Fatalf("persistent coverage: %+v %v",stats,err)}
	if err:=reopened.EnablePackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	if !bytes.Equal(marker,readParityObject(t,b,parityPolicyHandle())){t.Fatal("policy rewritten")}
	broken:=append([]byte(nil),marker...);broken[len(broken)-1]^=1
	replaceParityObject(t,b,parityPolicyHandle(),broken)
	if err:=TestOpenBackend(t,b).RefreshPackParityPolicy(t.Context());err==nil{t.Fatal("corrupt policy accepted")}
	replaceParityObject(t,b,parityPolicyHandle(),marker)
	if err:=b.Remove(t.Context(),parityPolicyHandle());err!=nil{t.Fatal(err)}
	if err:=reopened.RefreshPackParityPolicy(t.Context());err==nil{t.Fatal("known policy disappearance accepted")}
}


type parityProbeBackend struct{
	backend.Backend
	policyLoads int
	sidecarLoads int
	failPolicyLoad bool
}
func (*parityProbeBackend) SupportsPackParity()bool{return true}
func (b *parityProbeBackend) Load(ctx context.Context,h backend.Handle,length int,offset int64,fn func(io.Reader)error)error{
	if h==parityPolicyHandle(){
		b.policyLoads++
		if b.failPolicyLoad{return fmt.Errorf("injected policy read failure")}
	}else if h.Type==backend.ParityFile{b.sidecarLoads++}
	return b.Backend.Load(ctx,h,length,offset,fn)
}
func TestAbsentParityPolicyDoesNotLoad(t *testing.T){
	b:=&parityProbeBackend{Backend:TestBackend(t)}
	r,_:=TestRepositoryWithBackend(t,b,2,Options{})
	if err:=r.RefreshPackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	if b.policyLoads!=0||r.opts.PackParity{t.Fatal("missing policy triggered Load or changed mode")}
	if err:=r.EnablePackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	b.failPolicyLoad=true
	fresh:=TestOpenBackend(t,b)
	if err:=fresh.RefreshPackParityPolicy(t.Context());err==nil{t.Fatal("observed policy read failure treated as absence")}
}

func TestParityRecoveredCiphertextCacheIsImmutable(t *testing.T){
	b:=&parityProbeBackend{Backend:TestBackend(t)}
	r,_:=TestRepositoryWithBackend(t,b,2,Options{PackParity:true,Compression:CompressionOff})
	raw:=bytes.Repeat([]byte("immutable recovery"),4096)
	if err:=saveParityFixture(t,r,raw);err!=nil{t.Fatal(err)}
	h:=getParityPack(t,r,raw)
	cipher:=readParityObject(t,b,h)
	broken:=bytes.Clone(cipher);broken[17]^=1
	replaceParityObject(t,b,h,broken)
	fresh:=TestOpenBackend(t,b)
	fresh.opts.PackParity=true
	if err:=fresh.LoadIndex(t.Context(),restic.NoopTerminalCounterFactory);err!=nil{t.Fatal(err)}
	bh:=restic.BlobHandle{Type:restic.DataBlob,ID:restic.Hash(raw)}
	before:=b.sidecarLoads
	for i:=0;i<3;i++{
		got,err:=fresh.LoadBlob(t.Context(),bh,nil)
		if err!=nil||!bytes.Equal(got,raw){t.Fatalf("recovery %d: %v",i,err)}
		// Caller and decryptor must never alias retained ciphertext.
		got[0]^=0xff
	}
	if b.sidecarLoads-before!=1{t.Fatalf("sidecar loads = %d, want 1",b.sidecarLoads-before)}
	if !bytes.Equal(fresh.parityRecoveredBytes,cipher){t.Fatal("cached ciphertext mutated")}
	if !bytes.Equal(readParityObject(t,b,h),broken){t.Fatal("cache rewrote remote")}
}


func TestParityGCRejectsMissingIndexedPackAndRetainsPolicy(t *testing.T){
	r,b:=TestRepositoryWithBackend(t,nil,2,Options{PackParity:true})
	raw:=[]byte("live indexed pack")
	if err:=saveParityFixture(t,r,raw);err!=nil{t.Fatal(err)}
	h:=getParityPack(t,r,raw)
	id,err:=restic.ParseID(h.Name);if err!=nil{t.Fatal(err)}
	if err:=r.EnablePackParityPolicy(t.Context());err!=nil{t.Fatal(err)}
	policy:=readParityObject(t,b,parityPolicyHandle())
	// A genuine orphan has neither an indexed nor a physical pack.
	oldCipher:=[]byte("old ciphertext fixture")
	oldID:=restic.Hash(oldCipher)
	if err:=r.publishPackParity(t.Context(),oldID,oldCipher);err!=nil{t.Fatal(err)}
	if n,err:=r.CollectOrphanParity(t.Context(),false,nil);err!=nil||n!=1{t.Fatalf("preview %d %v",n,err)}
	if _,err:=b.Stat(t.Context(),parityHandle(oldID));err!=nil{t.Fatal("preview removed orphan")}
	cipher:=readParityObject(t,b,h)
	if err:=b.Remove(t.Context(),h);err!=nil{t.Fatal(err)}
	if n,err:=r.CollectOrphanParity(t.Context(),true,nil);err==nil||n!=0{t.Fatalf("cleanup accepted missing indexed pack: %d %v",n,err)}
	for _,i:=range []restic.ID{id,oldID}{if _,err:=b.Stat(t.Context(),parityHandle(i));err!=nil{t.Fatal("removed parity after failed audit")}}
	if err:=b.Save(t.Context(),h,backend.NewByteReader(cipher,b.Hasher()));err!=nil{t.Fatal(err)}
	if n,err:=r.CollectOrphanParity(t.Context(),true,nil);err!=nil||n!=1{t.Fatalf("cleanup %d %v",n,err)}
	if _,err:=b.Stat(t.Context(),parityHandle(oldID));!b.IsNotExist(err){t.Fatal("orphan not removed")}
	if _,err:=b.Stat(t.Context(),parityHandle(id));err!=nil{t.Fatal("removed live parity")}
	if !bytes.Equal(policy,readParityObject(t,b,parityPolicyHandle())){t.Fatal("changed policy")}
	if n,err:=r.CollectOrphanParity(t.Context(),true,nil);err!=nil||n!=0{t.Fatalf("cleanup not idempotent %d %v",n,err)}
	if _,err:=r.RecoverIndexedPack(t.Context(),oldID);err==nil{t.Fatal("exported unindexed pack")}
}
