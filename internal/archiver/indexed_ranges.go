package archiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math"
	"os"
	"sort"
	"sync/atomic"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/restic"
)

// Only for held proposals. Matching physical offsets are an experiment,
// not an APFS data-integrity API. Verified mode additionally hashes B.
type indexedRanges struct {
	old fs.FS
	verify bool
	considered, unsupported, skipped, reused, hashed, rechunked atomic.Uint64
}

type indexedDenseFile struct {
	fs.File
	source *os.File
	device uint64
	a, b *apfs.ExtentMap
	prior []restic.ID
	repo archiverRepo
	stats *indexedRanges
	cursor int
	offset int64
}

func (f *indexedDenseFile) OSFile() *os.File { return f.source }
func (f *indexedDenseFile) ArchiveDeviceID() uint64 { return f.device }

func mappedOffset(m *apfs.ExtentMap, off int64) (int64, int64) {
	i := sort.Search(len(m.Extents), func(i int) bool {
		e := m.Extents[i]
		return e.LogicalOffset+e.Length > off
	})
	if i == len(m.Extents) { return 0,0 }
	e := m.Extents[i]
	d := off-e.LogicalOffset
	if d < 0 || e.IsHole || e.PhysicalOffset <= 0 || e.PhysicalOffset > math.MaxInt64-e.Length {
		return 0,0
	}
	return e.PhysicalOffset+d, e.Length-d
}

// Check every segment of a whole prior blob at the same logical position.
// Equal first block, equal inode or an absent write alone never qualifies.
func pairedRange(a,b *apfs.ExtentMap, off,n int64) bool {
	if off<0 || n<=0 || off>a.LogicalSize-n || off>b.LogicalSize-n {return false}
	for n>0 {
		x,left:=mappedOffset(a,off)
		y,right:=mappedOffset(b,off)
		if x==0 || x!=y {return false}
		step:=min(n,left,right)
		if step<=0{return false}
		off+=step
		n-=step
	}
	return true
}

func (p *indexedRanges) wrap(arch *Archiver, target string, current fs.File, prev *data.Node, fi *fs.ExtendedFileInfo) fs.File {
	if prev==nil || prev.Type!=data.NodeTypeFile || len(prev.Content)<2 || fi.Size<1<<20 {
		p.skipped.Add(1)
		return current
	}
	p.considered.Add(1)
	fallback:=func()fs.File{p.unsupported.Add(1);return current}
	if p.old==nil || prev.Inode==0 || prev.Inode!=fi.Inode || !arch.allBlobsPresent(prev) ||
		prev.GenericAttributes[data.TypeDarwinSparse]!=nil || prev.GenericAttributes[data.TypeDarwinSparseExtents]!=nil {
		return fallback()
	}
	left,err:=p.old.OpenFile(target,fs.O_NOFOLLOW,true)
	if err!=nil{return fallback()}
	defer left.Close()
	if err:=left.MakeReadable();err!=nil{return fallback()}
	type snap interface {
		osFileProvider
		ArchiveDeviceID() uint64
	}
	x,ok:=left.(snap); if !ok{return fallback()}
	y,ok:=current.(snap); if !ok{return fallback()}
	if x.ArchiveDeviceID()==0 || x.ArchiveDeviceID()!=y.ArchiveDeviceID() || x.OSFile()==nil || y.OSFile()==nil{return fallback()}
	a,err:=apfs.QueryExtents(x.OSFile())
	if err!=nil || a.Validate()!=nil || a.HoleBytes!=0 || a.Inode!=fi.Inode || uint64(a.LogicalSize)!=prev.Size{return fallback()}
	b,err:=apfs.QueryExtents(y.OSFile())
	if err!=nil || b.Validate()!=nil || b.HoleBytes!=0 || b.Inode!=fi.Inode || b.LogicalSize!=fi.Size || b.DeviceID!=fi.DeviceID || a.DeviceID==b.DeviceID{return fallback()}
	return &indexedDenseFile{File:current,source:y.OSFile(),device:y.ArchiveDeviceID(),a:a,b:b,prior:prev.Content,repo:arch.Repo,stats:p}
}

// Only enter the next chunk at a known boundary. After a rewrite, resume
// reuse only when normal chunking has independently reached an old boundary.
// Never inherit the old EOF tail: it may only have been cut because of EOF.
func (f *indexedDenseFile) take(ctx context.Context, pos int64) (restic.ID,int64,error) {
	for f.cursor<len(f.prior)-1 {
		if err:=ctx.Err();err!=nil{return restic.ID{},0,err}
		id:=f.prior[f.cursor]
		length,ok:=f.repo.LookupBlobSize(restic.BlobHandle{Type:restic.DataBlob,ID:id})
		if !ok || length<=0 || id.IsNull(){return restic.ID{},0,errors.New("invalid prior blob")}
		n:=int64(length)
		if f.offset>pos {break}
		at:=f.offset
		f.offset+=n
		f.cursor++
		if at!=pos {continue}
		if !pairedRange(f.a,f.b,at,n){break}
		if f.stats.verify {
			h:=sha256.New()
			got,err:=io.Copy(h,io.NewSectionReader(f.source,at,n))
			if err!=nil || got!=n || restic.ID(h.Sum(nil))!=id {return restic.ID{},0,errors.New("shared extent byte mismatch")}
			f.stats.hashed.Add(uint64(n))
		}
		f.stats.reused.Add(uint64(n))
		return id,n,nil
	}
	return restic.ID{},0,nil
}
