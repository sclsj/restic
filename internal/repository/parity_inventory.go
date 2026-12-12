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
