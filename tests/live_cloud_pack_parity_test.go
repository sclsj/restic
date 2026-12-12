//go:build livecloud

package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Use a newly initialized random repository only. The mutations below are
// intentionally destructive to fixture objects, never to a selected existing
// repository. A failed run retains the test repository for investigation.
func TestLiveCloudPackParity(t *testing.T) {
	if *flagWithAPFSSnap{t.Fatal("parity test requires no APFS snapshots")}
	if _,err:=exec.LookPath("rclone");err!=nil{t.Fatal(err)}
	bin:=resolveResticBinary(t)
	prefix:=strings.Trim(*flagRemotePrefix,"/")
	if prefix==""||prefix=="."||prefix==".."||strings.ContainsAny(prefix,"/:\\"){t.Fatal("unsafe remote prefix")}
	for _,rem:=range []remoteTarget{
		{name:"Box",rcloneSpec:*flagBoxRemote,profile:"box"},
		{name:"OneDriveB",rcloneSpec:*flagOneDriveRemote,profile:"onedriveb"},
	}{
		if strings.TrimSpace(rem.rcloneSpec)==""{continue}
		t.Run(rem.name,func(t *testing.T){
			var nonce [16]byte
			if _,err:=rand.Read(nonce[:]);err!=nil{t.Fatal(err)}
			remotePath:=strings.TrimRight(rem.rcloneSpec,"/")+"/"+prefix+"/pack-parity-"+strings.ToLower(rem.name)+"-"+hex.EncodeToString(nonce[:])
			root:=t.TempDir()
			env:=[]string{"RESTIC_REPOSITORY=rclone:"+remotePath,"RESTIC_PASSWORD=disposable-pack-parity-test","RESTIC_CACHE_DIR="+filepath.Join(root,"cache")}
			run:=func(ok bool,args ...string)string{
				t.Helper()
				cmd:=exec.CommandContext(t.Context(),bin,append([]string{"--no-cache"},args...)...)
				cmd.Dir=root;cmd.Env=testEnv(env)
				out,err:=cmd.CombinedOutput()
				t.Logf("restic %s: %v\n%s",strings.Join(args," "),err,out)
				if (err==nil)!=ok{t.Fatalf("unexpected restic exit status: %v",err)}
				if t.Context().Err()!=nil{t.Fatal(t.Context().Err())}
				return string(out)
			}
			rc:=func(args ...string)[]byte{
				t.Helper()
				cmd:=exec.CommandContext(t.Context(),"rclone",args...)
				var stderr bytes.Buffer
				cmd.Stderr=&stderr
				out,err:=cmd.Output()
				if err!=nil{t.Fatalf("rclone %s: %v %s",args[0],err,stderr.String())}
				return out
			}
			run(true,"init")
			t.Logf("disposable FEC repository: %s",remotePath)
			if !*flagKeepRemote{
				defer func(){
					if t.Failed(){t.Logf("retaining failed repository: %s",remotePath);return}
					ctx,cancel:=context.WithTimeout(context.Background(),time.Minute);defer cancel()
					if out,err:=exec.CommandContext(ctx,"rclone","purge","--",remotePath).CombinedOutput();err!=nil{t.Errorf("cleanup: %v %s",err,out)}
				}()
			}
			want:=make([]byte,256*1024)
			if _,err:=rand.Read(want);err!=nil{t.Fatal(err)}
			if err:=os.Mkdir(filepath.Join(root,"src"),0700);err!=nil{t.Fatal(err)}
			if err:=os.WriteFile(filepath.Join(root,"src","payload"),want,0600);err!=nil{t.Fatal(err)}
			run(true,"backup","--pack-parity","--compression","off","--storage-profile",rem.profile,"--no-scan","src")
			run(true,"check","--read-data")
			restore:=func(label string,enable,ok bool){
				t.Helper()
				dest:=filepath.Join(root,"restore-"+label)
				args:=[]string{"restore","latest","--target",dest,"--verify"}
				if enable{args=append(args,"--pack-parity")}
				run(ok,args...)
				if ok{
					raw,err:=os.ReadFile(filepath.Join(dest,"src","payload"))
					if err!=nil||!bytes.Equal(raw,want){t.Fatalf("%s restored bytes mismatch: %v",label,err)}
				}
			}
			restore("healthy-no-fec",false,true)
			// Enumerate physical pack paths using the real rclone transport,
			// and require a matching sidecar for every pack in this fresh repo.
			names:=strings.Fields(string(rc("lsf","--recursive","--files-only",remotePath+"/data")))
			fecNames:=strings.Fields(string(rc("lsf","--files-only",remotePath+"/fec")))
			fec:=map[string]bool{}
			for _,n:=range fecNames{fec[n]=true}
			if len(names)<2||len(fec)!=len(names){t.Fatalf("unexpected pack/parity inventory: %d/%d",len(names),len(fec))}
			var selected string
			var cipher,side []byte
			for _,name:=range names{
				id:=filepath.Base(name)
				decoded,err:=hex.DecodeString(id)
				if err!=nil||len(decoded)!=sha256.Size||name!=id[:2]+"/"+id{t.Fatalf("invalid pack path %q",name)}
				if !fec[id]{t.Fatalf("no sidecar for pack %s",id)}
				raw:=rc("cat",remotePath+"/data/"+name)
				if fmt.Sprintf("%x",sha256.Sum256(raw))!=id{t.Fatal("pack identity mismatch before fault injection")}
				if len(raw)>len(cipher){selected=name;cipher=raw}
			}
			if len(cipher)<len(want){t.Fatal("expected uncompressed data pack")}
			id:=filepath.Base(selected)
			packPath:=remotePath+"/data/"+selected
			sidePath:=remotePath+"/fec/"+id
			run(true,"repo-parity","audit")
			// Simulate an older deduplicated pack without parity. Do not touch
			// its original ciphertext or index; backfill must protect it in place.
			rc("deletefile",sidePath)
			run(false,"repo-parity","audit")
			run(true,"repo-parity","backfill")
			run(true,"repo-parity","audit")
			if !bytes.Equal(rc("cat",packPath),cipher){t.Fatal("backfill changed original ciphertext")}
			side=rc("cat",sidePath)
			if len(side)==0{t.Fatal("empty sidecar")}
			// Keep local original bytes. rclone copyto overwrites the exact
			// chosen test object; --ignore-times avoids same-size shortcuts.
			replace:=func(remote string,raw []byte){
				t.Helper()
				p:=filepath.Join(root,"fault-object")
				if err:=os.WriteFile(p,raw,0600);err!=nil{t.Fatal(err)}
				rc("copyto","--ignore-times",p,remote)
				if got:=rc("cat",remote);!bytes.Equal(got,raw){t.Fatal("remote mutation not confirmed")}
			}
			shard:=(len(cipher)+9)/10
			broken:=append([]byte(nil),cipher...)
			broken[17]^=0x80
			broken[shard+17]^=0x40
			replace(packPath,broken)
			restore("corrupt-no-fec",false,false)
			restore("two-shards",true,true)
			if !bytes.Equal(rc("cat",packPath),broken){t.Fatal("restore unexpectedly rewrote remote pack")}
			// Raw repository check must not silently report the damaged
			// object as healthy merely because restore could reconstruct it.
			run(false,"check","--read-data","--pack-parity")
			// Export the exact repaired ciphertext without any remote mutation.
			exportPath:=filepath.Join(root,"recovered-pack")
			run(true,"repo-parity","recover-pack",id,"--output",exportPath)
			exported,err:=os.ReadFile(exportPath)
			if err!=nil||!bytes.Equal(exported,cipher){t.Fatalf("ciphertext export mismatch: %v",err)}
			run(false,"repo-parity","recover-pack",id,"--output",exportPath)
			if !bytes.Equal(rc("cat",packPath),broken){t.Fatal("export rewrote remote pack")}
			// A truncated data blob must recover through the range-read fallback.
			replace(packPath,cipher[:len(cipher)-shard])
			restore("truncated",true,true)
			// Reject a third bad shard, and then reject an authenticated
			// sidecar with a tampered tag.
			three:=append([]byte(nil),broken...)
			three[2*shard+17]^=0x20
			replace(packPath,three)
			restore("three-shards",true,false)
			replace(packPath,broken)
			tampered:=append([]byte(nil),side...);tampered[len(tampered)-1]^=1
			replace(sidePath,tampered)
			restore("tampered-sidecar",true,false)
			// Return the disposable repository to its exact original state.
			replace(sidePath,side)
			replace(packPath,cipher)
			restore("final",false,true)
			run(true,"check","--read-data")
			// Enable persistent policy only after the existing coverage audit.
			run(true,"repo-parity","enable")
			policyPath:=remotePath+"/fec/policy-v1"
			policy:=rc("cat",policyPath)
			if len(policy)==0{t.Fatal("missing policy")}
			run(true,"repo-parity","enable")
			if !bytes.Equal(policy,rc("cat",policyPath)){t.Fatal("policy rewritten")}
			replace(packPath,broken)
			restore("persistent-auto",false,true)
			replace(packPath,cipher)
			badPolicy:=append([]byte(nil),policy...);badPolicy[len(badPolicy)-1]^=1
			replace(policyPath,badPolicy)
			run(false,"snapshots")
			replace(policyPath,policy)
			// A subsequent backup and prune without any --pack-parity flag
			// must preserve protection, including newly repacked objects.
			if _,err:=rand.Read(want);err!=nil{t.Fatal(err)}
			if err:=os.WriteFile(filepath.Join(root,"src","payload"),want,0600);err!=nil{t.Fatal(err)}
			run(true,"backup","--compression","off","--force","--no-scan","src")
			run(true,"repo-parity","audit")
			out:=run(true,"prune","--repack-uncompressed")
			if !strings.Contains(out,"repacking packs"){t.Fatal("prune did not exercise repack")}
			audit:=run(true,"repo-parity","audit")
			if strings.Contains(audit,"orphan=0"){t.Fatal("fixture did not produce orphan sidecars")}
			before:=rc("lsf","--files-only",remotePath+"/fec")
			preview:=run(true,"repo-parity","gc")
			if !strings.Contains(preview,"ORPHAN CANDIDATE"){t.Fatal("no cleanup candidates")}
			if !bytes.Equal(before,rc("lsf","--files-only",remotePath+"/fec")){t.Fatal("preview modified repository")}
			run(true,"repo-parity","gc","--apply")
			if out:=run(true,"repo-parity","audit");!strings.Contains(out,"orphan=0"){t.Fatal("orphan cleanup incomplete")}
			if !bytes.Equal(policy,rc("cat",policyPath)){t.Fatal("cleanup modified policy")}
			run(true,"repo-parity","gc","--apply")
			restore("post-repack",false,true)
			run(true,"check","--read-data")
			t.Log("ENCRYPTED PACK PARITY TRANSPORT TEST PASSED")
		})
	}
}
