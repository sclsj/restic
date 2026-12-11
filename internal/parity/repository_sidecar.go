package parity

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// The repository format is deliberately fixed and bounded. It stores raw
// parity bytes, not base64 JSON, and is authenticated by the repository layer.
// Pack IDs are SHA-256 of the unchanged original encrypted restic pack.
const MaxRepositoryPackSize = 256 * 1024 * 1024
const repositoryMagic = "RSPFEC01"
const repositoryHeaderSize = 8+8+32+(DefaultDataShards+DefaultParityShards)*32
const MaxRepositorySidecarSize = repositoryHeaderSize+DefaultParityShards*((MaxRepositoryPackSize+DefaultDataShards-1)/DefaultDataShards)

func EncodeRepositorySidecar(id string, raw []byte)([]byte,error){
	if len(raw)==0||len(raw)>MaxRepositoryPackSize{return nil,fmt.Errorf("parity: unsupported pack size %d",len(raw))}
	if sha256Hex(raw)!=id{return nil,fmt.Errorf("parity: pack ID does not match encrypted bytes")}
	sc,err:=GeneratePackSidecar(id,raw,DefaultDataShards,DefaultParityShards)
	if err!=nil{return nil,err}
	out:=make([]byte,repositoryHeaderSize+DefaultParityShards*sc.ShardSize)
	copy(out,repositoryMagic)
	binary.LittleEndian.PutUint64(out[8:16],uint64(sc.OriginalSize))
	if _,err:=hex.Decode(out[16:48],[]byte(id));err!=nil{return nil,err}
	for i,h:=range sc.ShardSHA256{if _,err:=hex.Decode(out[48+i*32:48+(i+1)*32],[]byte(h));err!=nil{return nil,err}}
	for i,p:=range sc.ParityData{copy(out[repositoryHeaderSize+i*sc.ShardSize:],p)}
	return out,nil
}

// DecodeRepositorySidecar accepts only the exact version, expected pack
// identity and canonical length. No attacker-supplied shard count or size is
// ever used to allocate memory. Caller must authenticate the record first.
func DecodeRepositorySidecar(raw []byte,id string)(*PackParitySidecar,error){
	if len(raw)<repositoryHeaderSize||len(raw)>MaxRepositorySidecarSize||string(raw[:8])!=repositoryMagic{return nil,fmt.Errorf("parity: invalid repository sidecar header")}
	n:=binary.LittleEndian.Uint64(raw[8:16])
	if n==0||n>MaxRepositoryPackSize||hex.EncodeToString(raw[16:48])!=id{return nil,fmt.Errorf("parity: invalid size or pack identity")}
	size:=(int(n)+DefaultDataShards-1)/DefaultDataShards
	if len(raw)!=repositoryHeaderSize+DefaultParityShards*size{return nil,fmt.Errorf("parity: invalid repository sidecar length")}
	sc:=&PackParitySidecar{Version:SidecarFormatVersion,PackID:id,PackSHA256:id,OriginalSize:int(n),DataShards:DefaultDataShards,ParityShards:DefaultParityShards,ShardSize:size}
	for i:=0;i<DefaultDataShards+DefaultParityShards;i++{sc.ShardSHA256=append(sc.ShardSHA256,hex.EncodeToString(raw[48+i*32:48+(i+1)*32]))}
	for i:=0;i<DefaultParityShards;i++{sc.ParityData=append(sc.ParityData,raw[repositoryHeaderSize+i*size:repositoryHeaderSize+(i+1)*size])}
	// Existing standalone verifier expects its legacy checksum. Here it
	// is reconstructed only after the repository MAC and identity checks.
	sc.HeaderCRC32C=sc.computeHeaderCRC32C()
	return sc,nil
}
