package repository

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/repository/crypto"
)

// An additive object avoids replacing the essential repository config on
// transports without atomic replacement. Its absence on the first open
// means legacy/unconfigured mode: this is not an anti-rollback mechanism.
const parityPolicyName = "policy-v1"
func parityPolicyHandle()backend.Handle{return backend.Handle{Type:backend.ParityFile,Name:parityPolicyName}}
func (r *Repository) parityPolicyPlaintext()[]byte{return []byte("restic-required-pack-parity-v1:"+r.cfg.ID.String()+":10+2")}

func (r *Repository) supportsPackParity()bool{
	b:=backend.AsBackend[interface{backend.Backend; SupportsPackParity() bool}](r.be)
	return b!=nil&&b.SupportsPackParity()
}

// RefreshPackParityPolicy must run after the CLI acquires the repository
// lock. Do not treat an authentication error, malformed record or other
// transport failure as an absent optional policy.
func (r *Repository) RefreshPackParityPolicy(ctx context.Context)error{
	if !r.supportsPackParity(){return nil}
	if err:=ctx.Err();err!=nil{return err}
	want:=r.parityPolicyPlaintext()
	// Stat has the backend's optional-object existence semantics: unlike
	// Load it does not repeatedly retry and log an expected missing object.
	// Once a marker is observed, a subsequent failed read is never absence.
	fi,err:=r.be.Stat(ctx,parityPolicyHandle())
	if err!=nil{
		if ctx.Err()!=nil{return ctx.Err()}
		if r.be.IsNotExist(err)&&!r.parityPolicyRequired{return nil}
		return fmt.Errorf("checking persistent parity policy: %w",err)
	}
	if fi.Size!=int64(len(want)+crypto.Extension){return fmt.Errorf("invalid persistent parity policy size")}
	var raw []byte
	err=r.be.Load(ctx,parityPolicyHandle(),0,0,func(rd io.Reader)error{
		var e error
		raw,e=boundedRead(rd,len(want)+crypto.Extension)
		return e
	})
	if err!=nil{return fmt.Errorf("loading persistent parity policy: %w",err)}
	if len(raw)!=len(want)+crypto.Extension{return fmt.Errorf("invalid persistent parity policy length")}
	n:=r.key.NonceSize()
	plain,err:=r.key.Open(nil,raw[:n],raw[n:],nil)
	if err!=nil||!bytes.Equal(plain,want){return fmt.Errorf("invalid authenticated persistent parity policy")}
	r.opts.PackParity=true
	r.parityPolicyRequired=true
	return nil
}

// EnablePackParityPolicy requires an exclusive lock and a freshly loaded
// index. The caller must first complete AuditPackParity successfully.
// Existing markers are immutable; no overwrite or deletion is performed.
func (r *Repository) EnablePackParityPolicy(ctx context.Context)error{
	if !r.supportsPackParity(){return fmt.Errorf("persistent parity unsupported on this backend")}
	if err:=r.RefreshPackParityPolicy(ctx);err!=nil{return err}
	if r.parityPolicyRequired{return nil}
	// Recheck existence before creating the immutable policy.
	h:=parityPolicyHandle()
	if _,err:=r.be.Stat(ctx,h);err==nil{return fmt.Errorf("parity policy appeared concurrently; rerun")} else if !r.be.IsNotExist(err){return err}
	want:=r.parityPolicyPlaintext()
	nonce:=crypto.NewRandomNonce()
	sealed:=r.key.Seal(append([]byte(nil),nonce...),nonce,want,nil)
	if err:=r.be.Save(ctx,h,backend.NewByteReader(sealed,r.be.Hasher()));err!=nil{return err}
	if err:=r.RefreshPackParityPolicy(ctx);err!=nil{return err}
	if !r.parityPolicyRequired{return fmt.Errorf("parity policy missing after upload")}
	return nil
}
