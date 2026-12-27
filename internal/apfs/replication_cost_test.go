package apfs

import (
    "fmt"
    "os"
    "path/filepath"
    "strconv"
    "testing"
    "time"
)

// Isolate the bookkeeping from snapshot lookup and restic I/O. These are
// synthetic attribute responses with known ground truth, not APFS evidence.
func TestReplicationOwnerCost(t *testing.T) {
    if os.Getenv("REPLICATION_OWNER_COST")!="hosted" || os.Getenv("GITHUB_ACTIONS")!="true" {t.Skip("hosted only")}
    const n=1000000
    for _,step:=range []int{0,100,1} {
        root:=t.TempDir()
        path:=filepath.Join(root,"owners")
        emit:=func(mode string,plan *ReplicationChanges) OwnerSeal{
            start:=time.Now()
            o,err:=StageOwners(path,plan);if err!=nil{t.Fatal(err)}
            defer o.Abort()
            for i:=1;i<=n;i++{
                id,sid:=uint64(i),uint64(i)
                if step!=0 && i%step==0{sid+=n}
                o.Observe(testIdentity(sid),strconv.Itoa(i),id,1)
            }
            checkpoint:=time.Now()
            seal,err:=o.Commit(t.Context(),n)
            if err!=nil{t.Fatal(err)}
            st,err:=os.Stat(path);if err!=nil{t.Fatal(err)}
            fmt.Printf("OWNER_COST step=%d mode=%s files=%d rows=%d size_B=%d hits=%d build_ms=%.3f commit_ms=%.3f\n",step,mode,n,seal.Rows,st.Size(),o.Hits,float64(checkpoint.Sub(start))/1e6,float64(time.Since(checkpoint))/1e6)
            return seal
        }
        seal:=emit("seed",nil)
        p:=new(ReplicationChanges)
        for i:=100;i<=n;i+=100{p.ids=append(p.ids,uint64(i+n))}
        begin:=time.Now()
        if err:=p.JoinOwners(t.Context(),path,seal);err!=nil{t.Fatal(err)}
        fmt.Printf("OWNER_JOIN step=%d ids=%d ms=%.3f\n",step,p.Count(),float64(time.Since(begin))/1e6)
        if p.Contains(100)!=(step!=0){t.Fatal("wrong owner resolution")}
        next:=emit("maintenance",p)
        if next!=seal{t.Fatal("non-reproducible mapping")}
        if err:=os.Truncate(path,0);err!=nil{t.Fatal(err)}
        if step>0 && p.JoinOwners(t.Context(),path,seal)==nil{t.Fatal("accepted truncated index")}
        if emit("rebuild",nil)!=seal{t.Fatal("failed recovery")}
    }
}
