package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/parity"
	"github.com/restic/restic/internal/repository/crypto"
	"github.com/restic/restic/internal/repository/pack"
	"github.com/restic/restic/internal/restic"
)

func parityHandle(id restic.ID)backend.Handle{return backend.Handle{Type:backend.ParityFile,Name:id.String()}}
func (r *Repository) parityDomain()[]byte{return []byte("restic-pack-parity-v1:"+r.cfg.ID.String()+":")}

func boundedRead(rd io.Reader,max int)([]byte,error){
	raw,err:=io.ReadAll(io.LimitReader(rd,int64(max)+1))
	if err!=nil{return nil,err}
	if len(raw)>max{return nil,fmt.Errorf("parity: object exceeds maximum size")}
	return raw,nil
}

func (r *Repository) savePackParity(ctx context.Context,id restic.ID,f *os.File)error{
	r.parityMu.Lock()
	defer r.parityMu.Unlock()
	if err:=ctx.Err();err!=nil{return err}
	st,err:=f.Stat();if err!=nil{return err}
	if st.Size()<=0||st.Size()>parity.MaxRepositoryPackSize{return fmt.Errorf("parity: unsupported pack size %d",st.Size())}
	raw,err:=boundedRead(io.NewSectionReader(f,0,st.Size()),parity.MaxRepositoryPackSize)
	if err!=nil{return err}
	if int64(len(raw))!=st.Size(){return io.ErrUnexpectedEOF}
	return r.publishPackParity(ctx,id,raw)
}

// Caller serializes full-pack allocations and guarantees exclusive ownership
// of the new sidecar (new pack or locked backfill of an absent sidecar).
func (r *Repository) publishPackParity(ctx context.Context,id restic.ID,raw []byte)error{
	payload,err:=parity.EncodeRepositorySidecar(id.String(),raw);if err!=nil{return err}
	domain:=r.parityDomain()
	plaintext:=append(domain,payload...)
	nonce:=crypto.NewRandomNonce()
	sealed:=r.key.Seal(append([]byte(nil),nonce...),nonce,plaintext,nil)
	h:=parityHandle(id)
	if err:=r.be.Save(ctx,h,backend.NewByteReader(sealed,r.be.Hasher()));err!=nil{return fmt.Errorf("parity upload for %v: %w",id,err)}
	// Verify the actual uploaded object, not merely its size. Parity is
	// never auto-cached by the repository cache. Bound reads to the expected
	// length plus one, and recompute the digest on every retry.
	want:=sha256.Sum256(sealed)
	err=r.be.Load(ctx,h,0,0,func(rd io.Reader)error{
		hash:=sha256.New()
		n,e:=io.Copy(hash,io.LimitReader(rd,int64(len(sealed))+1))
		if e!=nil{return e}
		if n!=int64(len(sealed))||!bytes.Equal(hash.Sum(nil),want[:]){
			return fmt.Errorf("parity: uploaded object differs from original")
		}
		return nil
	})
	if err!=nil{return fmt.Errorf("parity readback for %v: %w",id,err)}
	return nil
}

func (r *Repository) loadPackParity(ctx context.Context,id restic.ID)(*parity.PackParitySidecar,error){
	domain:=r.parityDomain()
	var raw []byte
	err:=r.be.Load(ctx,parityHandle(id),0,0,func(rd io.Reader)error{
		var e error
		raw,e=boundedRead(rd,parity.MaxRepositorySidecarSize+len(domain)+crypto.Extension)
		return e
	})
	if err!=nil{return nil,err}
	if len(raw)<crypto.Extension{return nil,fmt.Errorf("parity: truncated authentication envelope")}
	n:=r.key.NonceSize()
	plain,err:=r.key.Open(nil,raw[:n],raw[n:],nil)
	if err!=nil{return nil,err}
	if !bytes.HasPrefix(plain,domain){return nil,fmt.Errorf("parity: wrong repository or format")}
	return parity.DecodeRepositorySidecar(plain[len(domain):],id.String())
}

// Recover a full pack without modifying the backend. Normal blob decoding
// must still authenticate and hash the plaintext; only the exact original
// ciphertext identified by the pack ID can be returned by this helper.
func (r *Repository) reconstructPack(ctx context.Context,id restic.ID,metadata bool)([]byte,error){
	r.parityMu.Lock()
	defer r.parityMu.Unlock()
	return r.reconstructPackLocked(ctx,id,metadata)
}

func (r *Repository) reconstructPackLocked(ctx context.Context,id restic.ID,metadata bool)([]byte,error){
	if err:=ctx.Err();err!=nil{return nil,err}
	sc,err:=r.loadPackParity(ctx,id)
	if err!=nil{return nil,err}
	h:=backend.Handle{Type:backend.PackFile,Name:id.String(),IsMetadata:metadata}
	if r.cache!=nil{_ = r.cache.Forget(h)}
	var raw []byte
	err=r.be.Load(ctx,h,0,0,func(rd io.Reader)error{
		var e error
		raw,e=boundedRead(rd,parity.MaxRepositoryPackSize)
		return e
	})
	// A missing complete pack is outside 10+2 intra-pack redundancy.
	// Never use bytes from an unsuccessful transfer as a valid object.
	if err!=nil{return nil,err}
	res,err:=parity.VerifyAndRepairPackDetailed(raw,sc)
	if err!=nil{return nil,err}
	if restic.Hash(res.Repaired)!=id{return nil,fmt.Errorf("parity: reconstructed pack identity mismatch")}
	return res.Repaired,nil
}

// Keep at most one 64 MiB recovered pack in memory. The stored bytes are
// immutable and are never passed directly to the in-place decryptor.
// Raw maintenance reads must not use this cache: they must see corruption.
const parityRecoveryCacheLimit = 64 * 1024 * 1024

func (r *Repository) recoveredBlobCiphertext(ctx context.Context,blob *pack.PackedBlob)([]byte,error){
	r.parityMu.Lock()
	defer r.parityMu.Unlock()
	if err:=ctx.Err();err!=nil{return nil,err}
	id:=blob.PackID()
	raw:=r.parityRecoveredBytes
	if len(raw)==0||r.parityRecoveredID!=id{
		// Drop the previous entry before allocating another full pack.
		r.parityRecoveredBytes=nil
		r.parityRecoveredID=restic.ID{}
		raw=nil
		var err error
		raw,err=r.reconstructPackLocked(ctx,id,blob.Blob.Type.IsMetadata())
		if err!=nil{return nil,err}
		if len(raw)<=parityRecoveryCacheLimit{
			r.parityRecoveredID=id
			r.parityRecoveredBytes=raw
		}
	}
	start,end:=uint64(blob.Blob.Offset),uint64(blob.Blob.Offset)+uint64(blob.Blob.Length)
	if end>uint64(len(raw)){return nil,fmt.Errorf("parity: blob range outside verified pack")}
	return bytes.Clone(raw[start:end]),nil
}

func (r *Repository) recoverBlobFromParity(ctx context.Context,blobs []*pack.PackedBlob,original error)([]byte,error){
	for _,blob:=range blobs{
		if err:=ctx.Err();err!=nil{return nil,err}
		ciphertext,err:=r.recoveredBlobCiphertext(ctx,blob)
		if err!=nil{continue}
		it:=newPackBlobIterator(blob.PackID(),newByteReader(ciphertext),blob.Blob.Offset,pack.Blobs{blob.Blob},r.key,r.getZstdDecoder())
		val,err:=it.Next()
		if err==nil&&val.Err==nil{return val.Plaintext,nil}
	}
	return nil,fmt.Errorf("original blob read failed; parity recovery unavailable: %w",original)
}
