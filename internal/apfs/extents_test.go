package apfs

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/restic/restic/internal/restic"
)

func TestCloneExtentCacheAccountingAndConcurrency(t *testing.T) {
	cache:=NewCloneExtentCache()
	cache.SnapshotDevice=1
	payload:=bytes.Repeat([]byte{0xAB},4096)
	digest:=restic.Hash(payload)
	ids:=[]restic.ID{digest}
	lookup:=func(dev uint64,off,length int64,p []byte)(CachedExtentBlobs,bool){
		return cache.LookupVerified(t.Context(),dev,off,length,bytes.NewReader(p))
	}
	if _,ok:=lookup(1,4096,4096,payload);ok {t.Fatal("unexpected initial hit")}
	cache.RecordVerified(1,4096,4096,ids,digest)
	for _,p:=range [][]byte{payload[:4095],bytes.Repeat([]byte{0xAC},4096)} {
		if _,ok:=lookup(1,4096,4096,p);ok {t.Fatal("false physical alias accepted")}
	}
	if _,ok:=lookup(2,4096,4096,payload);ok {t.Fatal("wrong device accepted")}
	if _,ok:=lookup(1,4096,2048,payload);ok {t.Fatal("wrong length accepted")}
	got,ok:=lookup(1,4096,4096,payload)
	if !ok||len(got.BlobIDs)!=1||got.BlobIDs[0]!=digest {t.Fatal("valid cache miss")}
	got.BlobIDs[0]=restic.ID{}
	got,ok=lookup(1,4096,4096,payload)
	if !ok||got.BlobIDs[0]!=digest {t.Fatal("caller mutated cache")}
	if cache.Hits!=2||cache.Saved!=8192 {t.Fatal("incorrect hit accounting")}
	var wg sync.WaitGroup
	for g:=0;g<8;g++ {
		wg.Add(1)
		go func(g int){defer wg.Done();for i:=0;i<100;i++ {
			off:=int64((g*100+i+1)*4096)
			cache.RecordVerified(1,off,4096,ids,digest)
			if _,ok:=lookup(1,off,4096,payload);!ok {t.Error("verified concurrent cache miss")}
		}}(g)
	}
	wg.Wait()
}

func TestExtentMapValidate(t *testing.T) {
	valid:=ExtentMap{LogicalSize:8,AllocatedBytes:4,HoleBytes:4,Extents:[]Extent{{Length:4,PhysicalOffset:4096},{LogicalOffset:4,Length:4,IsHole:true}}}
	if err:=valid.Validate();err!=nil {t.Fatal(err)}
	for _,mutate:=range []func(*ExtentMap){
		func(m *ExtentMap){m.Extents[0].Length=0},
		func(m *ExtentMap){m.Extents[1].LogicalOffset=3},
		func(m *ExtentMap){m.Extents[1].LogicalOffset=5},
		func(m *ExtentMap){m.Extents[1].Length=1<<62},
		func(m *ExtentMap){m.Extents[1].PhysicalOffset=4096},
		func(m *ExtentMap){m.AllocatedBytes=3},
		func(m *ExtentMap){m.LogicalSize=9},
	} {
		m:=valid;m.Extents=append([]Extent(nil),valid.Extents...);mutate(&m)
		if err:=m.Validate();err==nil {t.Fatalf("invalid map accepted: %+v",m)}
	}
}

func TestSparseOffsetMappingAndParsing(t *testing.T) {
	extents := []Extent{
		{LogicalOffset: 0, Length: 1024, IsHole: true},             // leading hole
		{LogicalOffset: 1024, Length: 2048, PhysicalOffset: 4096},  // data [0..2048) -> logical [1024..3072)
		{LogicalOffset: 3072, Length: 4096, IsHole: true},          // middle hole
		{LogicalOffset: 7168, Length: 1024, PhysicalOffset: 12288}, // data [2048..3072) -> logical [7168..8192)
		{LogicalOffset: 8192, Length: 8192, IsHole: true},          // trailing hole
	}

	if !HasSparseHoles(extents) {
		t.Fatal("expected HasSparseHoles=true")
	}
	if HasSparseHoles([]Extent{{LogicalOffset: 0, Length: 4096}}) {
		t.Fatal("expected HasSparseHoles=false for dense extent list")
	}

	cases := []struct {
		dataOff int64
		want    int64
	}{
		{0, 1024},
		{512, 1536},
		{2047, 3071},
		{2048, 7168},
		{3071, 8191},
	}
	for _, tc := range cases {
		got, err := MapDataOffsetToLogical(extents, tc.dataOff)
		if err != nil {
			t.Fatalf("MapDataOffsetToLogical(%d) unexpected err: %v", tc.dataOff, err)
		}
		if got != tc.want {
			t.Fatalf("MapDataOffsetToLogical(%d) = %d, want %d", tc.dataOff, got, tc.want)
		}
	}

	if _, err := MapDataOffsetToLogical(extents, -1); err == nil {
		t.Fatal("expected error for negative dataOffset")
	}
	if _, err := MapDataOffsetToLogical(extents, 3072); err == nil {
		t.Fatal("expected error for out-of-range dataOffset")
	}

	raw, err := json.Marshal(extents)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	decoded, err := ParseSparseExtents(raw)
	if err != nil || len(decoded) != len(extents) {
		t.Fatalf("ParseSparseExtents failed: len=%d err=%v", len(decoded), err)
	}
	if _, err := ParseSparseExtents(json.RawMessage(`{invalid`)); err == nil {
		t.Fatal("expected error decoding malformed sparse_extents JSON")
	}
}
