//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package archiver

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/restic"
)

func TestResumeJournalCrashHelper(t *testing.T) {
	path:=os.Getenv("RESTIC_TEST_CRASH_WAL")
	if path=="" {return}
	j,_,err:=OpenResumeJournal(path,ResumeHeader{RepoID:"crash",Selection:"same"})
	if err!=nil {t.Fatal(err)}
	if err:=j.SetAPFSSnapshotIdentity("snapshot",testSnapshotUUID);err!=nil {t.Fatal(err)}
	if err:=j.BindSnapshot("snapshot",testSnapshotUUID,42);err!=nil {t.Fatal(err)}
	node:=&data.Node{Name:"file",Type:data.NodeTypeFile,DeviceID:42,Size:4,Content:restic.IDs{restic.Hash([]byte("data"))}}
	if err:=j.RecordCompletedFile("/file","/source/file",42,node);err!=nil {t.Fatal(err)}
	if err:=j.file.Sync();err!=nil {t.Fatal(err)}
	// A torn frame must not prevent later valid checkpoints from being recovered.
	if _,err:=j.file.WriteString(`{"crc32c":123,"payload":`);err!=nil {t.Fatal(err)}
	if err:=j.file.Sync();err!=nil {t.Fatal(err)}
	if err:=os.WriteFile(path+".ready",nil,0600);err!=nil {t.Fatal(err)}
	for {time.Sleep(time.Second)}
}

func TestResumeJournalAfterProcessKill(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"resume.wal")
	cmd:=exec.Command(os.Args[0],"-test.run=^TestResumeJournalCrashHelper$")
	cmd.Env=append(os.Environ(),"RESTIC_TEST_CRASH_WAL="+path)
	cmd.Stdout=os.Stdout
	cmd.Stderr=os.Stderr
	if err:=cmd.Start();err!=nil {t.Fatal(err)}
	waited:=false
	defer func(){if !waited {_=cmd.Process.Kill();_=cmd.Wait()}}()
	deadline:=time.Now().Add(15*time.Second)
	for {
		if _,err:=os.Stat(path+".ready");err==nil {break}
		if time.Now().After(deadline) {t.Fatal("child did not reach checkpoint")}
		time.Sleep(20*time.Millisecond)
	}
	hdr:=ResumeHeader{RepoID:"crash",Selection:"same"}
	if other,_,err:=OpenResumeJournal(path,hdr);err==nil {other.FlushAndKeep();t.Fatal("live child lock was bypassed")}
	if err:=cmd.Process.Kill();err!=nil {t.Fatal(err)}
	if err:=cmd.Wait();err==nil {t.Fatal("child unexpectedly exited successfully")}
	waited=true
	j,resumed,err:=OpenResumeJournal(path,hdr)
	if err!=nil||!resumed {t.Fatalf("recovery after process kill: %v %v",resumed,err)}
	if err:=j.BindSnapshot("snapshot",testSnapshotUUID,42);err!=nil {t.Fatal(err)}
	if _,ok:=j.LookupCompletedFile("/file","/source/file",42);!ok {t.Fatal("durable file lost")}
	node:=&data.Node{Name:"empty",Type:data.NodeTypeFile,DeviceID:42,Content:restic.IDs{}}
	if err:=j.RecordCompletedFile("/empty","/source/empty",42,node);err!=nil {t.Fatal(err)}
	if err:=j.FlushAndKeep();err!=nil {t.Fatal(err)}
	j,resumed,err=OpenResumeJournal(path,hdr)
	if err!=nil||!resumed {t.Fatalf("second recovery: %v %v",resumed,err)}
	defer j.CloseAndRemove()
	if err:=j.BindSnapshot("snapshot",testSnapshotUUID,42);err!=nil {t.Fatal(err)}
	if _,ok:=j.LookupCompletedFile("/empty","/source/empty",42);!ok {t.Fatal("valid record after torn tail was lost")}
}
