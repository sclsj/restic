//go:build livecloud

package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var diffUpstreamLine = regexp.MustCompile(`repository upstream reads: [0-9]+ load calls, [0-9]+ list calls; pack=[0-9]+ index=[0-9]+ snapshot=[0-9]+ other=[0-9]+ bytes`)
var diffTreeHits = regexp.MustCompile(`apfs tree cache: [1-9][0-9]* hits`)

// TestLiveCloudSnapshotDiff is a separate, small deterministic workload
// for measuring direct APFS snapshot comparison and warm repository reads.
// Without -with-apfs-snapshot it rehearses only the harness and restores,
// never claims to have measured the APFS optimization.
func TestLiveCloudSnapshotDiff(t *testing.T) {
	if *flagWithAPFSSnap && (runtime.GOOS!="darwin" || os.Geteuid()!=0) {t.Fatal("real APFS benchmark requires root on macOS")}
	if _,err:=exec.LookPath("rclone");err!=nil{t.Fatal(err)}
	var remotes []remoteTarget
	for _,r:=range []remoteTarget{
		{name:"Box",rcloneSpec:*flagBoxRemote,profile:"box"},
		{name:"OneDriveB",rcloneSpec:*flagOneDriveRemote,profile:"onedriveb"},
	}{
		if strings.TrimSpace(r.rcloneSpec)!=""{remotes=append(remotes,r)}
	}
	if len(remotes)==0{t.Skip("no explicit test remotes")}
	bin:=resolveResticBinary(t)
	prefix:=strings.Trim(*flagRemotePrefix,"/")
	if prefix==""||prefix=="."||prefix==".."||strings.ContainsAny(prefix,"/:\\"){t.Fatal("unsafe remote prefix")}
	var nonce [16]byte
	if _,err:=rand.Read(nonce[:]);err!=nil{t.Fatal(err)}
	for _,r:=range remotes{
		t.Run(r.name,func(t *testing.T){
			remotePath:=strings.TrimRight(r.rcloneSpec,"/")+"/"+prefix+"/snapshot-diff-"+strings.ToLower(r.name)+"-"+hex.EncodeToString(nonce[:])
			root:=t.TempDir()
			root,err:=filepath.EvalSymlinks(root);if err!=nil{t.Fatal(err)}
			src:=filepath.Join(root,"src")
			cacheDir:=filepath.Join(root,"cache")
			env:=[]string{"RESTIC_REPOSITORY=rclone:"+remotePath,"RESTIC_PASSWORD=disposable-snapshot-diff-benchmark","RESTIC_CACHE_DIR="+cacheDir}
			run:=func(args ...string)string{
				t.Helper()
				c:=exec.CommandContext(t.Context(),bin,args...)
				c.Dir=root;c.Env=testEnv(env)
				out,err:=c.CombinedOutput()
				if err!=nil{t.Fatalf("%s: %v\n%s",strings.Join(args," "),err,out)}
				return string(out)
			}
			run("init")
			t.Logf("disposable repository: %s",remotePath)
			if !*flagKeepRemote{
				defer func(){
					if t.Failed(){t.Logf("retaining failed test repository: %s",remotePath);return}
					ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
					if out,err:=exec.CommandContext(ctx,"rclone","purge","--",remotePath).CombinedOutput();err!=nil{t.Errorf("cleanup: %v %s",err,out)}
				}()
			}
			want:=map[string][]byte{}
			write:=func(rel string,p []byte){
				t.Helper()
				full:=filepath.Join(src,rel)
				if err:=os.MkdirAll(filepath.Dir(full),0700);err!=nil{t.Fatal(err)}
				if err:=os.WriteFile(full,p,0600);err!=nil{t.Fatal(err)}
				want[rel]=append([]byte(nil),p...)
			}
			for i:=0;i<32;i++{
				for j:=0;j<16;j++{
					rel:=fmt.Sprintf("clean/d%02d/f%02d",i,j)
					write(rel,bytes.Repeat([]byte(rel+"\n"),128))
				}
			}
			write("dirty/edit",[]byte("version 1\n"))
			write("dirty/remove",[]byte("to remove\n"))
			write("dirty/rename",[]byte("to rename\n"))
			ids:=func()[]string{
				t.Helper()
				var snaps []struct{ID string `json:"id"`}
				if err:=json.Unmarshal([]byte(run("snapshots","--json")),&snaps);err!=nil{t.Fatal(err)}
				var out []string
				for _,s:=range snaps{if s.ID==""{t.Fatal("missing snapshot ID")};out=append(out,s.ID)}
				slices.Sort(out);return out
			}
			verify:=func(label string){
				t.Helper()
				dest:=filepath.Join(root,"restore-"+label)
				run("restore","latest","--target",dest,"--verify")
				got:=map[string]bool{}
				err:=filepath.WalkDir(filepath.Join(dest,"src"),func(p string,e os.DirEntry,err error)error{
					if err!=nil{return err};if e.IsDir(){return nil}
					rel,err:=filepath.Rel(filepath.Join(dest,"src"),p);if err!=nil{return err}
					expected,ok:=want[rel];if !ok{return fmt.Errorf("unexpected restored entry %s",rel)}
					b,err:=os.ReadFile(p);if err!=nil{return err}
					if !bytes.Equal(b,expected){return fmt.Errorf("wrong bytes: %s",rel)}
					got[rel]=true;return nil
				})
				if err!=nil||len(got)!=len(want){t.Fatalf("restore %s: %d/%d files, %v",label,len(got),len(want),err)}
			}
			backup:=func(label string,events,noop,requireDiff bool){
				t.Helper()
				args:=[]string{"backup","--storage-profile",r.profile,"--no-scan","--resume=false"}
				if *flagWithAPFSSnap{
					args=append(args,"--use-fs-snapshot","--apfs-snapshot-diff","--exclude-tm-excluded=false","--fsevents-autostart=false","--fsevents-socket",filepath.Join(cacheDir,"unused.sock"),fmt.Sprintf("--use-fsevents=%t",events))
				}
				if noop{args=append(args,"--skip-if-unchanged")}
				args=append(args,"src")
				before:=ids()
				start:=time.Now()
				out:=run(args...)
				elapsed:=time.Since(start)
				t.Logf("snapshot-diff benchmark %s/%s elapsed=%s\n%s",r.name,label,elapsed,out)
				after:=ids()
				if noop{
					if !slices.Equal(before,after){t.Fatalf("%s no-op published a new snapshot",label)}
				}else if len(after)!=len(before)+1{t.Fatalf("%s expected exactly one new snapshot",label)}
				if *flagWithAPFSSnap{
					if requireDiff&&!strings.Contains(out,"apfs [snapshot-diff]"){t.Fatalf("%s did not execute direct local comparison",label)}
					if requireDiff&&!diffTreeHits.MatchString(out){t.Fatalf("%s did not reuse local tree cache",label)}
					if noop&&!strings.Contains(out,"apfs: refreshed local snapshot baseline"){t.Fatalf("%s no-op did not refresh baseline",label)}
					line:=diffUpstreamLine.FindString(out)
					if line==""{t.Fatal("missing upstream counters")}
					t.Logf("MEASUREMENT %s %s elapsed=%s %s",r.name,label,elapsed,line)
				}
			}
			if !*flagWithAPFSSnap{t.Log("HARNESS REHEARSAL ONLY: no APFS comparison or cloud performance claims")}
			backup("initial",false,false,false)
			time.Sleep(2*time.Second)
			backup("direct-unchanged",false,true,true)
			time.Sleep(2*time.Second)
			write("dirty/edit",[]byte("version 2\n"))
			if err:=os.Remove(filepath.Join(src,"dirty/remove"));err!=nil{t.Fatal(err)};delete(want,"dirty/remove")
			if err:=os.Rename(filepath.Join(src,"dirty/rename"),filepath.Join(src,"dirty/renamed"));err!=nil{t.Fatal(err)}
			want["dirty/renamed"]=want["dirty/rename"];delete(want,"dirty/rename")
			write("dirty/add",[]byte("added\n"))
			backup("direct-modified",false,false,true)
			verify("direct")
			time.Sleep(2*time.Second)
			write("dirty/edit",[]byte("version 3\n"))
			backup("events-modified",true,false,false)
			time.Sleep(2*time.Second)
			backup("events-unchanged",true,true,false)
			verify("final")
			run("check","--read-data")
			if *flagWithAPFSSnap{t.Log("REAL SNAPSHOT-DIFF CLOUD WORKLOAD PASSED")}else{t.Log("SNAPSHOT-DIFF HARNESS REHEARSAL PASSED")}
		})
	}
}
