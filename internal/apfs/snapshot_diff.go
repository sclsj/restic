package apfs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
)

// CompareSnapshotViews compares two verified immutable sources without using
// repository data. Metadata differences are dirty; equal metadata alone is
// never evidence of equal file content. Any unreadable node aborts the proof.
// Callers must separately bind the older view to the exact complete parent.
func CompareSnapshotViews(ctx context.Context,older,newer fs.FS,targets []string,withAtime bool,selectByName ...func(string)bool)([]fsevents.DirtyEntry,error) {
	var dirty []fsevents.DirtyEntry
	// Only concrete, verified snapshot overlays may authorize sparse-hole
	// skipping. Generic filesystems used in tests always compare logical bytes.
	oldView,oldOK:=older.(*SnapshotFS)
	newView,newOK:=newer.(*SnapshotFS)
	immutable:=oldOK&&newOK&&oldView.Handle.DeviceID()!=0&&newView.Handle.DeviceID()!=0
	// Reuse bounded buffers for exact logical byte comparisons.
	aBuf,bBuf:=make([]byte,256*1024),make([]byte,256*1024)
	mark:=func(p string,recursive bool){dirty=append(dirty,fsevents.DirtyEntry{Path:p,MustScanSubDirs:recursive})}
	var walk func(string,bool)error
	walk=func(p string,explicit bool)error{
		if err:=ctx.Err();err!=nil{return err}
		// Identical path-only selection is bound by the baseline fingerprint.
		// Explicit targets bypass exclusions just as in the archiver.
		if !explicit&&len(selectByName)>0&&selectByName[0]!=nil&&!selectByName[0](p){return nil}
		a,ae:=older.OpenFile(p,fs.O_NOFOLLOW,true)
		b,be:=newer.OpenFile(p,fs.O_NOFOLLOW,true)
		if a!=nil {defer a.Close()}
		if b!=nil {defer b.Close()}
		if ae!=nil||be!=nil {
			if (ae==nil||os.IsNotExist(ae))&&(be==nil||os.IsNotExist(be)){
				mark(p,true);return nil
			}
			return fmt.Errorf("snapshot comparison %q: older=%v newer=%v",p,ae,be)
		}
		an,err:=snapshotDiffNode(a,withAtime)
		if err!=nil{return err}
		bn,err:=snapshotDiffNode(b,withAtime)
		if err!=nil{return err}
		if an.Type!=bn.Type {mark(p,true);return nil}
		equal:=reflect.DeepEqual(an,bn)
		switch bn.Type {
		case data.NodeTypeDir:
			if !equal {mark(p,false)}
			if err:=a.MakeReadable();err!=nil{return err}
			if err:=b.MakeReadable();err!=nil{return err}
			oldNames,err:=a.Readdirnames(-1)
			if err!=nil{return err}
			newNames,err:=b.Readdirnames(-1)
			if err!=nil{return err}
			sort.Strings(oldNames);sort.Strings(newNames)
			i,j:=0,0
			for i<len(oldNames)||j<len(newNames){
				if err:=ctx.Err();err!=nil{return err}
				if j==len(newNames)||(i<len(oldNames)&&oldNames[i]<newNames[j]){
					mark(newer.Join(p,oldNames[i]),true);i++
				}else if i==len(oldNames)||newNames[j]<oldNames[i]{
					mark(newer.Join(p,newNames[j]),true);j++
				}else{
					if err:=walk(newer.Join(p,newNames[j]),false);err!=nil{return err};i++;j++
				}
			}
		case data.NodeTypeFile:
			if !equal||an.Links!=1||bn.Links!=1 {mark(p,false);return nil}
			if err:=a.MakeReadable();err!=nil{return err}
			if err:=b.MakeReadable();err!=nil{return err}
			var same bool
			if immutable {
				same,err=compareImmutableFileBytes(ctx,a,b,bn.Size,aBuf,bBuf,oldView.Handle.DeviceID(),newView.Handle.DeviceID())
			}else{same,err=equalSnapshotBytes(ctx,a,b,bn.Size,aBuf,bBuf)}
			if err!=nil{return err}
			if !same{mark(p,false)}
		case data.NodeTypeSymlink:
			if !equal {mark(p,false)}
		default:
			// Special files do not provide a portable content-equality contract.
			mark(p,true)
		}
		return nil
	}
	for _,target:=range targets{
		abs,err:=newer.Abs(target)
		if err!=nil{return nil,err}
		if err:=walk(abs,true);err!=nil{return nil,err}
	}
	return dirty,nil
}

func snapshotDiffNode(f fs.File,withAtime bool)(*data.Node,error){
	var warning error
	n,err:=f.ToNode(false,func(format string,args ...any){warning=fmt.Errorf(format,args...)})
	if err!=nil{return nil,err}
	if warning!=nil{return nil,warning}
	if n==nil||n.Error!=""{return nil,fmt.Errorf("snapshot comparison: incomplete metadata")}
	n.DeviceID=0 // snapshot mount device numbers differ
	n.Path=""
	if !withAtime{n.AccessTime=n.ModTime}
	return n,nil
}

func equalSnapshotBytes(ctx context.Context,a,b io.Reader,size uint64,ab,bb []byte)(bool,error){
	for left:=size;left>0;{
		if err:=ctx.Err();err!=nil{return false,err}
		n:=int(min(left,uint64(len(ab))))
		if _,err:=io.ReadFull(a,ab[:n]);err!=nil{return false,err}
		if _,err:=io.ReadFull(b,bb[:n]);err!=nil{return false,err}
		if !bytes.Equal(ab[:n],bb[:n]){return false,nil}
		left-=uint64(n)
	}
	for _,r:=range []io.Reader{a,b}{
		var one [1]byte
		if n,err:=r.Read(one[:]);n!=0||err!=io.EOF{return false,fmt.Errorf("snapshot file size changed or read failed")}
	}
	return true,nil
}


// compareImmutableFileBytes uses the existing APFS logical sparse-hole
// contract only on both verified devices. A hole on just one side is not
// proof of equality. Physical extent addresses are not consulted.
func compareImmutableFileBytes(ctx context.Context,a,b fs.File,size uint64,ab,bb []byte,oldDev,newDev uint64)(bool,error){
	type osFileProvider interface{OSFile() *os.File}
	ap,aok:=a.(osFileProvider);bp,bok:=b.(osFileProvider)
	if aok&&bok{
		af,bf:=ap.OSFile(),bp.OSFile()
		if af!=nil&&bf!=nil{
			am,ae:=QueryLogicalExtents(af);bm,be:=QueryLogicalExtents(bf)
			if ae==nil&&be==nil&&am!=nil&&bm!=nil&&am.Validate()==nil&&bm.Validate()==nil&&
				am.DeviceID==oldDev&&bm.DeviceID==newDev&&uint64(am.LogicalSize)==size&&uint64(bm.LogicalSize)==size&&am.HoleBytes>0&&bm.HoleBytes>0{
				return equalSparseSnapshotBytes(ctx,af,bf,am,bm,ab,bb)
			}
		}
	}
	return equalSnapshotBytes(ctx,a,b,size,ab,bb)
}

// Walk the union of both extent boundaries; skip only the intersection of
// confirmed holes. Compare all other logical bytes with ReaderAt.
func equalSparseSnapshotBytes(ctx context.Context,a,b io.ReaderAt,am,bm *ExtentMap,ab,bb []byte)(bool,error){
	if am.Validate()!=nil||bm.Validate()!=nil||am.LogicalSize!=bm.LogicalSize||len(ab)==0||len(bb)==0{return false,fmt.Errorf("invalid sparse comparison")}
	i,j:=0,0
	for pos:=int64(0);pos<am.LogicalSize;{
		if err:=ctx.Err();err!=nil{return false,err}
		x,y:=am.Extents[i],bm.Extents[j]
		xe,ye:=x.LogicalOffset+x.Length,y.LogicalOffset+y.Length
		end:=min(xe,ye)
		if !(x.IsHole&&y.IsHole){
			for off:=pos;off<end;{
				if err:=ctx.Err();err!=nil{return false,err}
				n:=int(min(end-off,int64(min(len(ab),len(bb)))))
				an,ae:=a.ReadAt(ab[:n],off);bn,be:=b.ReadAt(bb[:n],off)
				if ae!=nil||be!=nil||an!=n||bn!=n{return false,fmt.Errorf("sparse comparison short read at %d: %v / %v",off,ae,be)}
				if !bytes.Equal(ab[:n],bb[:n]){return false,nil}
				off+=int64(n)
			}
		}
		pos=end
		if pos==xe{i++};if pos==ye{j++}
	}
	return true,nil
}
