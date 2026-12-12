package repository

import (
	"context"
	"fmt"
	"io"
	"sort"

	"github.com/restic/restic/internal/backend"
	"github.com/restic/restic/internal/parity"
	"github.com/restic/restic/internal/restic"
)

// ParityInventory summarizes indexed packs, not just the sidecars visible in
// a listing. "Protected" means a structurally valid authenticated sidecar
// with matching repository/pack identity and listed pack length. It does
// not certify current pack bytes; check --read-data remains necessary.
type ParityInventory struct {
	Indexed, Protected, Added, Missing, Invalid, MissingPack, Orphan, Unindexed int
}

// AuditPackParity requires a loaded index, an exclusive repository lock and
// no concurrent repository modifications. It never removes or overwrites
// existing objects. Backfill creates only missing sidecars from packs whose
// complete bytes match the trusted indexed SHA-256.
func (r *Repository) AuditPackParity(ctx context.Context, backfill bool, report func(string,...any))(ParityInventory,error){
	var stats ParityInventory
	if !r.opts.PackParity{return stats,fmt.Errorf("parity mode not enabled")}
	if report==nil{report=func(string,...any){}}
	indexed:=map[restic.ID]bool{}
	for b:=range r.ListBlobs(){
		if err:=ctx.Err();err!=nil{return stats,err}
		indexed[b.PackID()]=true
	}
	stats.Indexed=len(indexed)
	packs:=map[restic.ID]int64{}
	if err:=r.List(ctx,restic.PackFile,func(id restic.ID,size int64)error{packs[id]=size;return nil});err!=nil{return stats,err}
	sidecars:=map[restic.ID]bool{}
	if err:=r.be.List(ctx,backend.ParityFile,func(fi backend.FileInfo)error{
		if fi.Name==parityPolicyName{return nil}
		id,err:=restic.ParseID(fi.Name)
		if err!=nil||id.String()!=fi.Name{return fmt.Errorf("unexpected parity object name %q",fi.Name)}
		if sidecars[id]{return fmt.Errorf("duplicate parity object %v",id)}
		sidecars[id]=true
		return nil
	});err!=nil{return stats,fmt.Errorf("listing parity: %w",err)}
	for id:=range packs{if !indexed[id]{stats.Unindexed++;report("UNINDEXED PACK %v",id)}}
	for id:=range sidecars{if _,ok:=packs[id];!ok{stats.Orphan++;report("ORPHAN SIDECAR %v (retained)",id)}}
	ids:=make([]restic.ID,0,len(indexed))
	for id:=range indexed{ids=append(ids,id)}
	sort.Slice(ids,func(i,j int)bool{return ids[i].String()<ids[j].String()})
	for _,id:=range ids{
		if err:=ctx.Err();err!=nil{return stats,err}
		size,exists:=packs[id]
		if !exists{stats.MissingPack++;report("MISSING INDEXED PACK %v",id);continue}
		if size<=0||size>parity.MaxRepositoryPackSize{stats.Invalid++;report("UNSUPPORTED PACK SIZE %v: %d",id,size);continue}
		if sidecars[id]{
			sc,err:=r.loadPackParity(ctx,id)
			if err!=nil{stats.Invalid++;report("INVALID SIDECAR %v: %v",id,err);continue}
			if int64(sc.OriginalSize)!=size{stats.Invalid++;report("PACK/SIDECAR SIZE MISMATCH %v",id);continue}
			stats.Protected++
			continue
		}
		if !backfill{stats.Missing++;report("MISSING SIDECAR %v",id);continue}
		// Do not trust a potentially stale listing as permission to overwrite.
		if _,err:=r.be.Stat(ctx,parityHandle(id));err==nil{
			stats.Invalid++;report("SIDECAR APPEARED AFTER LISTING %v; rerun audit",id);continue
		}else if !r.be.IsNotExist(err){return stats,fmt.Errorf("checking absent sidecar %v: %w",id,err)}
		err:=r.backfillPackParity(ctx,id,size)
		if err!=nil{stats.Invalid++;report("BACKFILL FAILED %v: %v",id,err);continue}
		stats.Added++;stats.Protected++
		report("BACKFILLED %v",id)
	}
	if err:=ctx.Err();err!=nil{return stats,err}
	if stats.Missing+stats.Invalid+stats.MissingPack!=0{return stats,fmt.Errorf("parity coverage incomplete")}
	return stats,nil
}

func (r *Repository) backfillPackParity(ctx context.Context,id restic.ID,size int64)error{
	r.parityMu.Lock()
	defer r.parityMu.Unlock()
	h:=backend.Handle{Type:backend.PackFile,Name:id.String()}
	// The CLI disables cache for the audit/backfill. Also forget a cached
	// pack here for other callers so backfill cannot bless stale bytes.
	if r.cache!=nil{_ = r.cache.Forget(h)}
	var raw []byte
	err:=r.be.Load(ctx,h,0,0,func(rd io.Reader)error{
		var e error
		raw,e=boundedRead(rd,parity.MaxRepositoryPackSize)
		return e
	})
	if err!=nil{return err}
	if int64(len(raw))!=size||restic.Hash(raw)!=id{return fmt.Errorf("existing pack bytes do not match indexed identity")}
	if err:=ctx.Err();err!=nil{return err}
	return r.publishPackParity(ctx,id,raw)
}


// CollectOrphanParity is an explicit maintenance operation. Caller must
// hold an exclusive lock, have a fresh index and verify snapshot structure.
// Never infer deletion eligibility from a missing physical pack alone.
func (r *Repository) CollectOrphanParity(ctx context.Context,apply bool,report func(string,...any))(int,error){
	if !r.parityPolicyRequired{return 0,fmt.Errorf("orphan cleanup requires persistent parity policy")}
	if report==nil{report=func(string,...any){}}
	stats,err:=r.AuditPackParity(ctx,false,report)
	if err!=nil{return 0,err}
	if stats.Unindexed!=0{return 0,fmt.Errorf("unindexed packs present; resolve repository consistency before parity cleanup")}
	indexed:=map[restic.ID]bool{}
	for b:=range r.ListBlobs(){if err:=ctx.Err();err!=nil{return 0,err};indexed[b.PackID()]=true}
	packs:=map[restic.ID]bool{}
	if err:=r.List(ctx,restic.PackFile,func(id restic.ID,_ int64)error{packs[id]=true;return nil});err!=nil{return 0,err}
	// Recheck the second inventory as well. Do not act on a listing that
	// disagrees with the index or the preceding successful audit.
	for id:=range indexed{if !packs[id]{return 0,fmt.Errorf("indexed pack missing from second listing: %v",id)}}
	for id:=range packs{if !indexed[id]{return 0,fmt.Errorf("unindexed pack appeared: %v",id)}}
	var candidates []restic.ID
	seen:=map[restic.ID]bool{}
	if err:=r.be.List(ctx,backend.ParityFile,func(fi backend.FileInfo)error{
		if fi.Name==parityPolicyName{return nil}
		id,err:=restic.ParseID(fi.Name)
		if err!=nil||id.String()!=fi.Name{return fmt.Errorf("unexpected parity object %q",fi.Name)}
		if seen[id]{return fmt.Errorf("duplicate sidecar %v",id)}
		seen[id]=true
		if !indexed[id]&&!packs[id]{candidates=append(candidates,id)}
		return nil
	});err!=nil{return 0,err}
	for id:=range indexed{if !seen[id]{return 0,fmt.Errorf("indexed sidecar missing from second listing: %v",id)}}
	if len(candidates)!=stats.Orphan{return 0,fmt.Errorf("orphan inventory changed; rerun audit")}
	sort.Slice(candidates,func(i,j int)bool{return candidates[i].String()<candidates[j].String()})
	// Validate every candidate before any deletion. Invalid or unknown
	// objects are evidence, not garbage.
	for _,id:=range candidates{
		if err:=ctx.Err();err!=nil{return 0,err}
		if err:=r.confirmPackAbsent(ctx,id);err!=nil{return 0,err}
		if _,err:=r.loadPackParity(ctx,id);err!=nil{return 0,fmt.Errorf("invalid orphan %v (retained): %w",id,err)}
		report("ORPHAN CANDIDATE %v",id)
	}
	if !apply{return len(candidates),nil}
	removed:=0
	for _,id:=range candidates{
		if err:=ctx.Err();err!=nil{return removed,err}
		if err:=r.confirmPackAbsent(ctx,id);err!=nil{return removed,err}
		h:=parityHandle(id)
		if err:=r.be.Remove(ctx,h);err!=nil{return removed,fmt.Errorf("remove orphan %v: %w",id,err)}
		if _,err:=r.be.Stat(ctx,h);err==nil||!r.be.IsNotExist(err){return removed,fmt.Errorf("could not confirm removal of %v: %v",id,err)}
		removed++
		report("REMOVED ORPHAN %v",id)
	}
	return removed,nil
}

func (r *Repository) confirmPackAbsent(ctx context.Context,id restic.ID)error{
	if err:=ctx.Err();err!=nil{return err}
	_,err:=r.be.Stat(ctx,backend.Handle{Type:backend.PackFile,Name:id.String()})
	if err==nil{return fmt.Errorf("orphan candidate still has a physical pack: %v",id)}
	if !r.be.IsNotExist(err){return fmt.Errorf("checking candidate %v: %w",id,err)}
	return ctx.Err()
}

// RecoverIndexedPack returns only the exact original ciphertext of a pack
// in the current index. It bypasses the recovery cache and never writes to
// the backend. Caller holds an exclusive lock and disables ordinary cache.
func (r *Repository) RecoverIndexedPack(ctx context.Context,id restic.ID)([]byte,error){
	if !r.opts.PackParity{return nil,fmt.Errorf("parity mode not enabled")}
	for b:=range r.ListBlobs(){
		if err:=ctx.Err();err!=nil{return nil,err}
		if b.PackID()==id{return r.reconstructPack(ctx,id,false)}
	}
	return nil,fmt.Errorf("pack %v not present in current index",id)
}
