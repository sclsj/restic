package parity

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestRepositorySidecarRoundTrip(t *testing.T){
	for _,n:=range []int{1,9,10,11,1001,65537}{
		raw:=bytes.Repeat([]byte{0x59},n)
		id:=sha256Hex(raw)
		wire,err:=EncodeRepositorySidecar(id,raw);if err!=nil{t.Fatal(err)}
		sc,err:=DecodeRepositorySidecar(wire,id);if err!=nil{t.Fatal(err)}
		if len(wire)!=repositoryHeaderSize+2*((n+9)/10){t.Fatal("wrong wire size")}
		broken:=append([]byte(nil),raw...);broken[0]^=1
		if n>10{broken[(n+9)/10]^=2}
		got,_,err:=VerifyAndRepairPack(broken,sc)
		if err!=nil||!bytes.Equal(got,raw){t.Fatalf("repair %d: %v",n,err)}
		if _,err:=DecodeRepositorySidecar(wire,sha256Hex([]byte("wrong")));err==nil{t.Fatal("wrong identity accepted")}
		if _,err:=DecodeRepositorySidecar(wire[:len(wire)-1],id);err==nil{t.Fatal("truncated record accepted")}
		if _,err:=DecodeRepositorySidecar(append(wire,0),id);err==nil{t.Fatal("trailing bytes accepted")}
		binary.LittleEndian.PutUint64(wire[8:16],^uint64(0))
		if _,err:=DecodeRepositorySidecar(wire,id);err==nil{t.Fatal("oversized record accepted")}
	}
}
