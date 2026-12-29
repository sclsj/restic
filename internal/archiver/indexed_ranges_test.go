package archiver

import (
	"math"
	"testing"

	"github.com/restic/restic/internal/apfs"
)

func TestPairedRangeCoverage(t *testing.T) {
	m:=func(ext ...apfs.Extent)*apfs.ExtentMap{return &apfs.ExtentMap{LogicalSize:16384,Extents:ext}}
	a:=m(apfs.Extent{Length:16384,PhysicalOffset:8192})
	b:=m(apfs.Extent{Length:4096,PhysicalOffset:8192},
		apfs.Extent{LogicalOffset:4096,Length:8192,PhysicalOffset:12288},
		apfs.Extent{LogicalOffset:12288,Length:4096,PhysicalOffset:20480})
	if !pairedRange(a,b,512,15000)||!pairedRange(b,a,0,16384){t.Fatal("same mapping split differently")}
	for _,offset:=range []int64{0,12289,math.MaxInt64-4096}{
		b.Extents[1].PhysicalOffset=offset
		if pairedRange(a,b,0,16384)||pairedRange(a,b,4096,1){t.Fatal("missing middle mismatch",offset)}
		if !pairedRange(a,b,0,4096)||!pairedRange(a,b,12288,4096){t.Fatal("lost disjoint evidence")}
	}
	b.Extents[1].PhysicalOffset=12288
	b.Extents[1].IsHole=true
	if pairedRange(a,b,0,16384)||pairedRange(a,a,-1,1)||pairedRange(a,a,0,0)||pairedRange(a,a,16383,2){t.Fatal("accepted hole or invalid bounds")}
}
