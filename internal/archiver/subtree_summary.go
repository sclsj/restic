package archiver

import (
	"context"
	"encoding/json"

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

const subtreeSummaryVersion=1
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
		if raw:=cache.LoadBackupSubtreeSummary(id);len(raw)>0&&json.Unmarshal(raw,&s)==nil&&s.valid(ctx,arch.Repo,id){return s,true}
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
				if n.Links!=1||!arch.allBlobsPresent(n)||s.Files==^uint(0)||n.Size>^uint64(0)-s.Bytes{return false}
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
		if raw,err:=json.Marshal(s);err==nil{cache.StoreBackupSubtreeSummary(id,raw)}
	}
	return s,true
}
