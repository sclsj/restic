package apfs

import (
	"bytes"
	"io"
	"math/rand"
	"testing"
)

type countedReaderAt struct{io.ReaderAt; n int}
func (r *countedReaderAt) ReadAt(p []byte,off int64)(int,error){n,err:=r.ReaderAt.ReadAt(p,off);r.n+=n;return n,err}

func TestSparseSnapshotComparison(t *testing.T){
	rng:=rand.New(rand.NewSource(917))
	for round:=0;round<500;round++{
		a,b:=make([]byte,256),make([]byte,256)
		am,bm:=&ExtentMap{LogicalSize:256},&ExtentMap{LogicalSize:256}
		for i:=0;i<256;{
			n:=min(1+rng.Intn(16),256-i)
			ah,bh:=rng.Intn(3)!=0,rng.Intn(3)!=0
			for j:=i;j<i+n;j++{
				if !ah{a[j]=byte(rng.Intn(4))}
				if !bh{b[j]=a[j];if round%3==0&&rng.Intn(9)==0{b[j]^=1}}
				// Most rounds compare exactly equal logical data even
				// when a zero region is allocated on one side only.
				if round%3!=0{if ah||bh{a[j]=0;b[j]=0}else{b[j]=a[j]}}
			}
			for _,x:=range []struct{m *ExtentMap;hole bool}{{am,ah},{bm,bh}}{
				x.m.Extents=append(x.m.Extents,Extent{LogicalOffset:int64(i),Length:int64(n),IsHole:x.hole})
				if x.hole{x.m.HoleBytes+=int64(n)}else{x.m.AllocatedBytes+=int64(n)}
			}
			i+=n
		}
		ab,bb:=make([]byte,7),make([]byte,11)
		got,err:=equalSparseSnapshotBytes(t.Context(),bytes.NewReader(a),bytes.NewReader(b),am,bm,ab,bb)
		if err!=nil||got!=bytes.Equal(a,b){t.Fatalf("round %d: got %v err %v",round,got,err)}
	}
	m:=&ExtentMap{LogicalSize:4096,AllocatedBytes:4,HoleBytes:4092,Extents:[]Extent{{Length:4},{LogicalOffset:4,Length:4092,IsHole:true}}}
	a:=&countedReaderAt{ReaderAt:bytes.NewReader(make([]byte,4096))}
	b:=&countedReaderAt{ReaderAt:bytes.NewReader(make([]byte,4096))}
	if ok,err:=equalSparseSnapshotBytes(t.Context(),a,b,m,m,make([]byte,32),make([]byte,32));!ok||err!=nil||a.n!=4||b.n!=4{t.Fatalf("common hole not skipped: %v %v %d %d",ok,err,a.n,b.n)}
	if _,err:=equalSparseSnapshotBytes(t.Context(),bytes.NewReader([]byte{1}),b,m,m,make([]byte,32),make([]byte,32));err==nil{t.Fatal("short read accepted")}
}


func TestSparseSnapshotDifferentBoundaries(t *testing.T){
	// Hole overlap begins and ends at different offsets in both maps.
	a:=[]byte{1,2,0,0,0,0,0,0,3,4}
	b:=append([]byte(nil),a...)
	am:=&ExtentMap{LogicalSize:10,AllocatedBytes:4,HoleBytes:6,Extents:[]Extent{{Length:2},{LogicalOffset:2,Length:6,IsHole:true},{LogicalOffset:8,Length:2}}}
	bm:=&ExtentMap{LogicalSize:10,AllocatedBytes:6,HoleBytes:4,Extents:[]Extent{{Length:3},{LogicalOffset:3,Length:4,IsHole:true},{LogicalOffset:7,Length:3}}}
	ra:=&countedReaderAt{ReaderAt:bytes.NewReader(a)}
	rb:=&countedReaderAt{ReaderAt:bytes.NewReader(b)}
	ab,bb:=make([]byte,3),make([]byte,4)
	if ok,err:=equalSparseSnapshotBytes(t.Context(),ra,rb,am,bm,ab,bb);err!=nil||!ok||ra.n!=6||rb.n!=6{t.Fatalf("overlap comparison: %v %v %d %d",ok,err,ra.n,rb.n)}
	b[7]=9 // allocated on B, a hole on A; must not be skipped
	if ok,err:=equalSparseSnapshotBytes(t.Context(),bytes.NewReader(a),bytes.NewReader(b),am,bm,ab,bb);err!=nil||ok{t.Fatalf("one-sided hole modification missed: %v %v",ok,err)}
}
