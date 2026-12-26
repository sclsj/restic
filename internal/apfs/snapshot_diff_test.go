//go:build !windows

package apfs

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"github.com/restic/restic/internal/data"

	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
)

// Map two ordinary, quiescent fixture directories to the same logical path.
// Real snapshot mount/UUID behavior is tested separately.
type diffFixtureFS struct {fs.FS; root string}
func (s diffFixtureFS) mapPath(p string)string{return filepath.Join(s.root,strings.TrimPrefix(p,"/fixture"))}
func (s diffFixtureFS) OpenFile(p string,flag int,metadataOnly bool)(fs.File,error){
	f,err:=s.FS.OpenFile(s.mapPath(p),flag,metadataOnly)
	if err!=nil{return nil,err}
	return normalizedDiffFile{File:f,name:filepath.Base(p)},nil
}

type normalizedDiffFile struct{fs.File;name string}
func (f normalizedDiffFile) ToNode(ignore bool,warn func(string,...any))(*data.Node,error){
	n,err:=f.File.ToNode(ignore,warn)
	if err!=nil||n==nil{return n,err}
	// Model the same logical inode and timestamps in two mounted snapshots.
	// This is deliberately stronger than normal stat equality for the mutation.
	n.Name=f.name;n.Inode=42;n.ModTime=time.Unix(100,0);n.ChangeTime=n.ModTime;n.AccessTime=n.ModTime
	// These are separately created fixture files. Normalize creation time too, while preserving differences in ACLs and flags.
	if raw, ok := n.GenericAttributes[data.TypeDarwinFileMetadata]; ok {
		var attrs map[string]json.RawMessage
		if err := json.Unmarshal(raw, &attrs); err != nil {
			return nil, err
		}
		attrs["birth_sec"] = json.RawMessage("100")
		attrs["birth_nsec"] = json.RawMessage("0")
		n.GenericAttributes[data.TypeDarwinFileMetadata], err = json.Marshal(attrs)
	}
	return n,err
}

func TestSnapshotDiffEqualSizeAndRenames(t *testing.T){
	// Fixture metadata is normalized so equal-size modifications must be
	// discovered by comparing bytes, not by comparing inode or timestamps.
	a,b:=t.TempDir(),t.TempDir()
	for _,root:=range []string{a,b}{
		if err:=os.Mkdir(filepath.Join(root,"dir"),0700);err!=nil{t.Fatal(err)}
		if err:=os.WriteFile(filepath.Join(root,"dir","same"),[]byte("same"),0600);err!=nil{t.Fatal(err)}
		if err:=os.Mkdir(filepath.Join(root,"clean"),0700);err!=nil{t.Fatal(err)}
		if err:=os.WriteFile(filepath.Join(root,"clean","same"),[]byte("same"),0600);err!=nil{t.Fatal(err)}
	}
	for _,x:=range []struct{root,name,body string}{{a,"edit","AAAA"},{b,"edit","BBBB"},{a,"removed","old"},{b,"added","new"}}{
		if err:=os.WriteFile(filepath.Join(x.root,"dir",x.name),[]byte(x.body),0600);err!=nil{t.Fatal(err)}
	}
	entries,err:=CompareSnapshotViews(t.Context(),diffFixtureFS{fs.NewLocal(),a},diffFixtureFS{fs.NewLocal(),b},[]string{"/fixture"},false)
	if err!=nil{t.Fatal(err)}
	idx:=fsevents.NewDirtyPathIndex(entries)
	for _,p:=range []string{"/fixture/dir","/fixture/dir/edit","/fixture/dir/added","/fixture/dir/removed"}{if idx.ShouldSkipDir(p){t.Fatalf("change missed: %s",p)}}
	for _,p:=range []string{"/fixture/clean","/fixture/clean/same","/fixture/dir/same"}{if !idx.ShouldSkipDir(p){t.Fatalf("equal source unexpectedly dirty: %s",p)}}
	buf1,buf2:=make([]byte,2),make([]byte,2)
	for _,tc:=range []struct{a,b string;equal bool}{{"AAAA","AAAA",true},{"AAAA","AAAB",false},{"","",true}}{
		got,err:=equalSnapshotBytes(t.Context(),bytes.NewBufferString(tc.a),bytes.NewBufferString(tc.b),uint64(len(tc.a)),buf1,buf2)
		if err!=nil||got!=tc.equal{t.Fatalf("%+v got=%v err=%v",tc,got,err)}
	}
	if _,err:=equalSnapshotBytes(t.Context(),bytes.NewBufferString("a"),bytes.NewBufferString("ab"),2,buf1,buf2);err==nil{t.Fatal("short read accepted")}
}

func TestSnapshotDiffBaselineBinding(t *testing.T){
	s:=fsevents.CursorState{BaselineVersion:fsevents.BaselineVersion,SnapshotID:"p",Selection:"s",VolumeUUID:"v",APFSSnapshotName:"name",APFSSnapshotUUID:"uuid"}
	if !SnapshotDiffBaselineMatches(s,"p","s","v"){t.Fatal("valid baseline rejected")}
	for _,args:=range [][3]string{{"wrong","s","v"},{"p","wrong","v"},{"p","s","wrong"},{"","s","v"}}{if SnapshotDiffBaselineMatches(s,args[0],args[1],args[2]){t.Fatal("wrong baseline accepted")}}
	s.Incomplete=true
	if SnapshotDiffBaselineMatches(s,"p","s","v"){t.Fatal("incomplete baseline accepted")}
}
