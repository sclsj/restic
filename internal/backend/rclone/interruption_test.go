package rclone

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/restic/restic/internal/backend"
)

// interruptReader terminates the real rclone child only after HTTP has started
// consuming the upload body. This avoids sleep-based interruption timing.
type interruptReader struct {
	backend.RewindReader
	read int64
	once sync.Once
	interrupt func()
}

func (r *interruptReader) Read(p []byte)(int,error) {
	n,err:=r.RewindReader.Read(p)
	r.read+=int64(n)
	if r.read>=512*1024 {r.once.Do(r.interrupt)}
	return n,err
}

func TestRcloneChildInterruptedUpload(t *testing.T) {
	if _,err:=exec.LookPath("rclone");err!=nil {t.Skipf("rclone unavailable: %v",err)}
	ctx,cancel:=context.WithTimeout(t.Context(),60*time.Second)
	defer cancel()
	cfg:=NewConfig()
	cfg.Remote=t.TempDir()
	cfg.Profile="none"
	cfg.Timeout=10*time.Second
	log:=func(format string,args ...any){t.Logf(format,args...)}
	b,err:=Create(ctx,cfg,nil,log)
	if err!=nil {t.Fatal(err)}
	defer b.Close()
	handle:=func(p []byte)backend.Handle {
		id:=sha256.Sum256(p)
		return backend.Handle{Type:backend.PackFile,Name:hex.EncodeToString(id[:])}
	}
	old:=[]byte("previously committed pack")
	oldHandle:=handle(old)
	if err:=b.Save(ctx,oldHandle,backend.NewByteReader(old,b.Hasher()));err!=nil {t.Fatal(err)}
	payload:=make([]byte,8*1024*1024)
	for i:=range payload {payload[i]=byte(i%251)}
	h:=handle(payload)
	killed:=make(chan error,1)
	reader:=&interruptReader{
		RewindReader:backend.NewByteReader(payload,b.Hasher()),
		interrupt:func(){killed<-b.(*rclone).cmd.Process.Kill()},
	}
	err=b.Save(ctx,h,reader)
	select {
	case killErr:=<-killed:
		if killErr!=nil {t.Fatalf("could not interrupt child: %v",killErr)}
	default:
		t.Fatal("upload did not reach interruption point")
	}
	if err==nil {t.Fatal("interrupted upload reported success")}
	_ = b.Close()
	// Reopening starts an independent rclone process and HTTP transport.
	reopened,err:=Open(ctx,cfg,nil,log)
	if err!=nil {t.Fatal(err)}
	defer reopened.Close()
	verify:=func(h backend.Handle,want []byte) {
		t.Helper()
		if err:=reopened.Load(ctx,h,0,0,func(r io.Reader)error{
			got,err:=io.ReadAll(r)
			if err==nil && !bytes.Equal(got,want) {t.Errorf("incorrect persisted object %s: %d != %d bytes",h,len(got),len(want))}
			return err
		});err!=nil {t.Fatal(err)}
	}
	verify(oldHandle,old)
	// A killed rclone child can leave a partial uncommitted object. The
	// repository must not index it (tested at the commit boundary separately).
	// For this disposable backend fixture, explicitly retry the exact object
	// without deleting it, and check all bytes, not just its reported length.
	fi,err:=reopened.Stat(ctx,h)
	switch {
	case err==nil:
		t.Logf("interrupted object visible: %d of %d bytes",fi.Size,len(payload))
	case reopened.IsNotExist(err):
		t.Log("interrupted object absent")
	default:
		t.Fatal(err)
	}
	if err:=reopened.Save(ctx,h,backend.NewByteReader(payload,reopened.Hasher()));err!=nil {t.Fatalf("retry same object: %v",err)}
	verify(h,payload)
	verify(oldHandle,old)
}
