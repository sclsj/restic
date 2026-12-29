package archiver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

func TestBoundedIndexInterrupted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "partial")
	db, err := bolt.Open(file, 0600, nil)
	if err != nil { t.Fatal(err) }
	tx, err := db.Begin(true)
	if err != nil { t.Fatal(err) }
	p, err := prepareIndexed(t.Context(), tx, "/src", nil, nil)
	if err != nil { t.Fatal(err) }
	if p.regular(1, "/src/no-stream", 0) == nil { t.Fatal("zero stream accepted") }
	for i:=0; i<2*indexBatchWrites; i++ {
		name := fmt.Sprintf("/src/%s/%08d", strings.Repeat("x", 340), i)
		if err:=p.regular(uint64(i+42),name,12); err!=nil { t.Fatal(err) }
		if p.batchBytes>indexBatchBytes || p.batchWrites>indexBatchWrites { t.Fatal("batch budget") }
	}
	if p.flushes<4 { t.Fatal("no byte-based rollover") }
	if err:=p.regular(51,"/src/alias",12); err!=nil {t.Fatal(err)}
	if err:=p.tx.Bucket(postingsBucket).Delete(posting(12,"/src/alias"));err!=nil{t.Fatal(err)}
	if p.checkPosting(51,"/src/alias",1,true)==nil{t.Fatal("missing split stream accepted")}
	if err:=p.tx.Rollback();err!=nil{t.Fatal(err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	db,err=bolt.Open(file,0600,nil)
	if err!=nil{t.Fatal(err)}
	defer db.Close()
	tx,err=db.Begin(true)
	if err!=nil{t.Fatal(err)}
	defer tx.Rollback()
	if tx.Bucket(postingsBucket).Stats().KeyN==0{t.Fatal("no persisted scratch rows")}
	tree:=restic.ID{1}
	if _,err=prepareIndexed(t.Context(),tx,"/src",&data.Snapshot{Tree:&tree},nil);err==nil||!strings.Contains(err.Error(),"not complete"){t.Fatal("partial image accepted",err)}
}

func TestBoundedIndexScale(t *testing.T) {
	if os.Getenv("RUNNER_ENVIRONMENT")!="github-hosted" || os.Getenv("INDEX_SCALE")!="yes" {t.Skip("hosted index experiment only")}
	const total=9268755
	file:=filepath.Join(t.TempDir(),"map")
	db,err:=bolt.Open(file,0600,nil)
	if err!=nil{t.Fatal(err)}
	tx,err:=db.Begin(true); if err!=nil{t.Fatal(err)}
	p,err:=prepareIndexed(t.Context(),tx,"/src",nil,nil); if err!=nil{t.Fatal(err)}
	// Synthetic, mostly sequential source IDs and paths. Aliases and split
	// streams cross batch boundaries. This is an index test, not a backup.
	item:=func(i int)(uint64,string,uint64){
		id:=uint64(i+500)
		if i%1000==999{id-=900}
		sid:=id
		if id%100==0{sid+=1<<44}
		return id,fmt.Sprintf("/src/d%07d/d%07d/q%02d/cold%06d/f%08d",i/100000,i/10000,i/1000%10,i/64,i),sid
	}
	start:=time.Now()
	var peak uint64
	for i:=0;i<total;i++{
		id,n,sid:=item(i)
		if err:=p.regular(id,n,sid);err!=nil{t.Fatal(err)}
		if i%200==0{if err:=p.put(watchesBucket,[]byte(n),[]byte{1});err!=nil{t.Fatal(err)}}
		if p.batchWrites>indexBatchWrites||p.batchBytes>indexBatchBytes{t.Fatal("budget")}
		if i%100000==0{var m runtime.MemStats;runtime.ReadMemStats(&m);peak=max(peak,m.HeapAlloc)}
	}
	if err:=p.tx.Commit();err!=nil{t.Fatal(err)}
	if err:=db.Close();err!=nil{t.Fatal(err)}
	build:=time.Since(start)
	st,err:=os.Stat(file);if err!=nil{t.Fatal(err)}
	db,err=bolt.Open(file,0600,&bolt.Options{ReadOnly:true});if err!=nil{t.Fatal(err)}
	defer db.Close()
	start=time.Now()
	err=db.View(func(tx *bolt.Tx)error{
		p.tx=tx
		for i:=0;i<total;i++{
			id,n,sid:=item(i)
			if err:=p.checkPosting(id,n,1,true);err!=nil{return err}
			if !bytes.Equal(tx.Bucket(postingsBucket).Get(posting(id,n)),append([]byte{1},posting(sid,"")...)){return fmt.Errorf("wrong stream at %d",i)}
			if i%200==0 && !bytes.Equal(tx.Bucket(watchesBucket).Get([]byte(n)),[]byte{1}){return fmt.Errorf("missing watch")}
		}
		return nil
	})
	if err!=nil{t.Fatal(err)}
	fmt.Printf("SCALE names=%d postings=%d flushes=%d build_s=%.3f verify_s=%.3f size_B=%d sampled_heap_B=%d\n",total,p.postings,p.flushes,build.Seconds(),time.Since(start).Seconds(),st.Size(),peak)
}
