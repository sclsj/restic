package repository

import (
	"bytes"
	"context"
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
	payload,err:=parity.EncodeRepositorySidecar(id.String(),raw);if err!=nil{return err}
	domain:=r.parityDomain()
	plaintext:=append(domain,payload...)
	nonce:=crypto.NewRandomNonce()
	sealed:=r.key.Seal(append([]byte(nil),nonce...),nonce,plaintext,nil)
	h:=parityHandle(id)
	if err:=r.be.Save(ctx,h,backend.NewByteReader(sealed,r.be.Hasher()));err!=nil{return fmt.Errorf("parity upload for %v: %w",id,err)}
	// The backend's successful Save is the publication acknowledgement.
	// A size check also catches a provider returning success for truncation.
	fi,err:=r.be.Stat(ctx,h)
	if err!=nil{return fmt.Errorf("parity stat for %v: %w",id,err)}
	if fi.Size!=int64(len(sealed)){return fmt.Errorf("parity upload for %v: unexpected size",id)}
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

func (r *Repository) recoverBlobFromParity(ctx context.Context,blobs []*pack.PackedBlob,original error)([]byte,error){
	for _,blob:=range blobs{
		if err:=ctx.Err();err!=nil{return nil,err}
		raw,err:=r.reconstructPack(ctx,blob.PackID(),blob.Blob.Type.IsMetadata())
		if err!=nil{continue}
		start,end:=uint64(blob.Blob.Offset),uint64(blob.Blob.Offset)+uint64(blob.Blob.Length)
		if end>uint64(len(raw)){continue}
		it:=newPackBlobIterator(blob.PackID(),newByteReader(raw[start:end]),blob.Blob.Offset,pack.Blobs{blob.Blob},r.key,r.getZstdDecoder())
		val,err:=it.Next()
		if err==nil&&val.Err==nil{return val.Plaintext,nil}
	}
	return nil,fmt.Errorf("original blob read failed; parity recovery unavailable: %w",original)
}
