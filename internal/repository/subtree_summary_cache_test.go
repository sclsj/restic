package repository

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/restic"
)

func TestSubtreeSummaryCacheIdentityAndCorruption(t *testing.T){
	r,be:=TestRepositoryWithBackend(t,nil,2,Options{})
	r.treeBlobCacheDir=t.TempDir()
	a,b:=restic.Hash([]byte("tree A")),restic.Hash([]byte("tree B"))
	payload:=[]byte("private summary metadata")
	r.StoreBackupSubtreeSummary(a,payload)
	reopened:=TestOpenBackend(t,be)
	reopened.treeBlobCacheDir=r.treeBlobCacheDir
	if !bytes.Equal(reopened.LoadBackupSubtreeSummary(a),payload){t.Fatal("summary cache missing")}
	raw,err:=os.ReadFile(r.summaryPath(a))
	if err!=nil||bytes.Contains(raw,payload){t.Fatal("summary not encrypted")}
	if err:=os.MkdirAll(filepath.Dir(r.summaryPath(b)),0700);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile(r.summaryPath(b),raw,0600);err!=nil{t.Fatal(err)}
	if reopened.LoadBackupSubtreeSummary(b)!=nil{t.Fatal("wrong tree summary accepted")}
	raw[len(raw)-1]^=1
	if err:=os.WriteFile(r.summaryPath(a),raw,0600);err!=nil{t.Fatal(err)}
	if reopened.LoadBackupSubtreeSummary(a)!=nil{t.Fatal("corrupt summary accepted")}
}
