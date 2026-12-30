package archiver

import (
	"context"
	"encoding/binary"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

// Summary cache is an optional backup-only repository capability. The
// implementation authenticates the payload and binds it to the tree ID.
type subtreeSummaryCache interface {
	BackupSubtreeSummaryEnabled() bool
	LoadBackupSubtreeSummary(restic.ID) []byte
	StoreBackupSubtreeSummary(restic.ID,[]byte)
}

const subtreeSummaryVersion=2
const maxSummaryRefs=200000

type subtreeRef struct {
	Handle restic.BlobHandle
	Size uint
}
type subtreeSummary struct {
	Version int
	Tree restic.ID
	Files,Dirs uint
	Bytes uint64
	Refs []subtreeRef
}

// A cached summary does not certify filesystem equality. It is used only
// after the existing dirty-path authorization. Every referenced tree and
// data blob must still exist with the expected size in the current index.
func (s *subtreeSummary) valid(ctx context.Context,repo restic.Loader,id restic.ID)bool{
	if s.Version!=subtreeSummaryVersion || s.Tree!=id || len(s.Refs)==0||len(s.Refs)>maxSummaryRefs{return false}
	root:=false
	for _,ref:=range s.Refs{
		if ctx.Err()!=nil||ref.Handle.ID.IsNull()||(ref.Handle.Type!=restic.TreeBlob&&ref.Handle.Type!=restic.DataBlob){return false}
		n,ok:=repo.LookupBlobSize(ref.Handle)
		if !ok||n!=ref.Size{return false}
		if ref.Handle.Type==restic.TreeBlob&&ref.Handle.ID==id{root=true}
	}
	return root
}

func (arch *Archiver) inspectSkippedSubtree(ctx context.Context,id restic.ID)(subtreeSummary,bool){
	cache,_:=arch.Repo.(subtreeSummaryCache)
	if cache!=nil&&!cache.BackupSubtreeSummaryEnabled(){cache=nil}
	if cache!=nil {
		var s subtreeSummary
		if s.loadCached(ctx, arch.Repo, id, cache.LoadBackupSubtreeSummary(id), arch.Options.ReferenceCache) {
			return s, true
		}
	}
	s:=subtreeSummary{Version:subtreeSummaryVersion,Tree:id}
	active:=make(map[restic.ID]bool)
	var refs map[restic.BlobHandle]uint
	if cache!=nil{refs=make(map[restic.BlobHandle]uint)}
	record:=func(h restic.BlobHandle)bool{
		size,ok:=arch.Repo.LookupBlobSize(h)
		if !ok{return false}
		if refs!=nil{
			refs[h]=size
			if len(refs)>maxSummaryRefs {refs=nil}
		}
		return true
	}
	var inspect func(restic.ID)bool
	inspect=func(tree restic.ID)bool{
		if ctx.Err()!=nil||active[tree]||!record(restic.BlobHandle{ID:tree,Type:restic.TreeBlob}){return false}
		// A large root may exceed the cache limit. Its smaller children
		// can still have authenticated summaries from an earlier backup.
		if cache != nil && tree != id {
			var child subtreeSummary
			if child.loadCached(ctx, arch.Repo, tree, cache.LoadBackupSubtreeSummary(tree), arch.Options.ReferenceCache) {
				if child.Files > ^uint(0)-s.Files || child.Dirs > ^uint(0)-s.Dirs || child.Bytes > ^uint64(0)-s.Bytes {
					return false
				}
				s.Files += child.Files
				s.Dirs += child.Dirs
				s.Bytes += child.Bytes
				if refs != nil {
					for _, ref := range child.Refs {
						refs[ref.Handle] = ref.Size
						if len(refs) > maxSummaryRefs {
							refs = nil
							break
						}
					}
				}
				return true
			}
		}
		active[tree]=true
		defer delete(active,tree)
		tr,err:=data.LoadTree(ctx,arch.Repo,tree)
		if err!=nil{return false}
		for item:=range tr{
			if item.Error!=nil||item.Node==nil||item.Node.Error!=""{return false}
			n:=item.Node
			switch n.Type{
			case data.NodeTypeDir:
				if n.Subtree==nil||!inspect(*n.Subtree)||s.Dirs==^uint(0){return false}
				s.Dirs++
			case data.NodeTypeFile:
				if n.Links != 1 {
					// Only the indexed CLI checked all aliases independently.
					// Never promote this summary into a shared cache, including
					// summaries for any ancestor of a multiply linked file.
					if arch.Options.indexed == nil || arch.Options.indexed.policy == nil { return false }
					refs = nil
				}
				if !arch.allBlobsPresent(n)||s.Files==^uint(0)||n.Size>^uint64(0)-s.Bytes{return false}
				s.Files++;s.Bytes+=n.Size
				if refs!=nil{for _,blob:=range n.Content{if !record(restic.BlobHandle{ID:blob,Type:restic.DataBlob}){return false}}}
			}
		}
		return true
	}
	if !inspect(id){return subtreeSummary{},false}
	if refs!=nil&&cache!=nil{
		s.Refs=make([]subtreeRef,0,len(refs))
		for h,size:=range refs{s.Refs=append(s.Refs,subtreeRef{h,size})}
		if raw:=s.encode();raw!=nil{cache.StoreBackupSubtreeSummary(id,raw)}
	}
	return s,true
}


// Fixed-width format avoids JSON decoding, hex IDs and per-reference
// allocations. The repository independently authenticates this payload.
// All integer widths are checked before conversion on a 32-bit host.
const summaryHeaderSize=64
const summaryRefSize=41

func (s *subtreeSummary) encode()[]byte{
	if s.Version!=subtreeSummaryVersion||len(s.Refs)==0||len(s.Refs)>maxSummaryRefs{return nil}
	raw:=make([]byte,summaryHeaderSize+summaryRefSize*len(s.Refs))
	binary.LittleEndian.PutUint32(raw[:4],uint32(s.Version))
	copy(raw[4:36],s.Tree[:])
	binary.LittleEndian.PutUint64(raw[36:44],uint64(s.Files))
	binary.LittleEndian.PutUint64(raw[44:52],uint64(s.Dirs))
	binary.LittleEndian.PutUint64(raw[52:60],s.Bytes)
	binary.LittleEndian.PutUint32(raw[60:64],uint32(len(s.Refs)))
	for i,r:=range s.Refs{
		off:=summaryHeaderSize+i*summaryRefSize
		raw[off]=byte(r.Handle.Type)
		copy(raw[off+1:off+33],r.Handle.ID[:])
		binary.LittleEndian.PutUint64(raw[off+33:off+41],uint64(r.Size))
	}
	return raw
}

func (s *subtreeSummary) decode(raw []byte)bool{
	if len(raw)<summaryHeaderSize||binary.LittleEndian.Uint32(raw[:4])!=subtreeSummaryVersion{return false}
	n:=binary.LittleEndian.Uint32(raw[60:64])
	if n==0||n>maxSummaryRefs||len(raw)!=summaryHeaderSize+int(n)*summaryRefSize{return false}
	files,dirs:=binary.LittleEndian.Uint64(raw[36:44]),binary.LittleEndian.Uint64(raw[44:52])
	if files>uint64(^uint(0))||dirs>uint64(^uint(0)){return false}
	var decoded subtreeSummary
	decoded.Version=subtreeSummaryVersion
	copy(decoded.Tree[:],raw[4:36])
	decoded.Files,decoded.Dirs=uint(files),uint(dirs)
	decoded.Bytes=binary.LittleEndian.Uint64(raw[52:60])
	decoded.Refs=make([]subtreeRef,int(n))
	for i:=range decoded.Refs{
		off:=summaryHeaderSize+i*summaryRefSize
		r:=&decoded.Refs[i]
		r.Handle.Type=restic.BlobType(raw[off])
		copy(r.Handle.ID[:],raw[off+1:off+33])
		size:=binary.LittleEndian.Uint64(raw[off+33:off+41])
		if size>uint64(^uint(0))||(r.Handle.Type!=restic.TreeBlob&&r.Handle.Type!=restic.DataBlob)||r.Handle.ID.IsNull(){return false}
		r.Size=uint(size)
	}
	*s=decoded
	return true
}
