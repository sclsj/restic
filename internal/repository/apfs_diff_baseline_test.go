package repository

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestAuthenticatedAPFSDiffBaseline(t *testing.T){
	r,be:=TestRepositoryWithBackend(t,nil,2,Options{})
	p:=filepath.Join(t.TempDir(),"baseline.enc")
	payload:=[]byte(`{"snapshot_id":"parent","apfs_snapshot_uuid":"uuid"}`)
	if err:=r.StoreAPFSDiffBaseline(p,"selection",payload);err!=nil{t.Fatal(err)}
	reopened:=TestOpenBackend(t,be)
	if got:=reopened.LoadAPFSDiffBaseline(p,"selection");!bytes.Equal(got,payload){t.Fatal("valid baseline rejected")}
	if reopened.LoadAPFSDiffBaseline(p,"other")!=nil{t.Fatal("wrong selection accepted")}
	other:=TestRepository(t)
	if other.LoadAPFSDiffBaseline(p,"selection")!=nil{t.Fatal("wrong repository accepted")}
	raw,err:=os.ReadFile(p)
	if err!=nil||bytes.Contains(raw,payload){t.Fatal("baseline not encrypted")}
	raw[len(raw)-1]^=1
	if err:=os.WriteFile(p,raw,0600);err!=nil{t.Fatal(err)}
	if reopened.LoadAPFSDiffBaseline(p,"selection")!=nil{t.Fatal("corrupt baseline accepted")}
	if err:=os.WriteFile(p,payload,0600);err!=nil{t.Fatal(err)}
	if reopened.LoadAPFSDiffBaseline(p,"selection")!=nil{t.Fatal("legacy plaintext accepted")}
}

func TestDataBaselineIsolation(t *testing.T) {
	r := TestRepository(t)
	p := filepath.Join(t.TempDir(), "data.enc")
	payload := bytes.Repeat([]byte("sensitive-directory"), 1500)
	if err := r.StoreDataBaseline(p, "selection", payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.LoadDataBaseline(p, "selection"), payload) || r.LoadDataBaseline(p, "other") != nil {
		t.Fatal("incorrect Data certificate scope")
	}
	if err := r.StoreDataBaseline(p, "selection", []byte("small")); err != nil {
		t.Fatal(err)
	}
	if r.LoadAPFSDiffBaseline(p, "selection") != nil {
		t.Fatal("Data certificate accepted as snapshot diff")
	}
	if err := r.StoreAPFSDiffBaseline(p, "selection", []byte("small")); err != nil {
		t.Fatal(err)
	}
	if r.LoadDataBaseline(p, "selection") != nil {
		t.Fatal("snapshot diff accepted as Data certificate")
	}
}
