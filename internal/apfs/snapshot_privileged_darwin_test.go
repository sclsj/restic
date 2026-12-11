//go:build darwin

package apfs

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/fs"
)

// This test creates a real Time Machine local snapshot and mounts it read-only.
// It never deletes snapshots. Only run when explicitly enabled, on a machine
// where creating a local snapshot and mounting it are acceptable.
func TestPrivilegedSnapshotMountAndResume(t *testing.T) {
	if os.Getenv("RESTIC_TEST_PRIVILEGED_APFS")!="1" {t.Skip("set RESTIC_TEST_PRIVILEGED_APFS=1 on an authorized macOS host")}
	if os.Geteuid()!=0 {t.Fatal("privileged APFS test requires root")}
	ctx:=t.Context()
	dir,err:=os.MkdirTemp("/private/tmp","restic-apfs-source-")
	if err!=nil {t.Fatal(err)}
	defer os.RemoveAll(dir)
	source:=filepath.Join(dir,"file")
	if err:=os.WriteFile(source,[]byte("snapshot original"),0600);err!=nil {t.Fatal(err)}
	base:=t.TempDir()
	cfg:=SnapshotConfig{VolumePath:DefaultDataVolume,MountBaseDir:base}
	h,err:=CreateOrResumeSnapshot(ctx,cfg)
	if err!=nil {t.Fatalf("real snapshot create/mount: %v",err)}
	defer h.Cleanup()
	if h.UUID=="" {t.Fatal("no UUID on real snapshot")}
	if err:=os.WriteFile(source,[]byte("live modified"),0600);err!=nil {t.Fatal(err)}
	check:=func(handle *SnapshotHandle) {
		t.Helper()
		f,err:=NewSnapshotFS(fs.NewLocal(),handle).OpenFile(source,0,false)
		if err!=nil {t.Fatal(err)}
		defer f.Close()
		b,err:=io.ReadAll(f)
		if err!=nil||string(b)!="snapshot original" {t.Fatalf("snapshot content %q err=%v",b,err)}
	}
	check(h)
	name,uuid:=h.Name,h.UUID
	if err:=h.Cleanup();err!=nil {t.Fatal(err)}
	cfg.ExistingName=name
	cfg.ExistingUUID="00000000-0000-0000-0000-000000000000"
	if wrong,err:=CreateOrResumeSnapshot(ctx,cfg);err==nil {wrong.Cleanup();t.Fatal("wrong UUID accepted")}
	cfg.ExistingUUID=uuid
	resumed,err:=CreateOrResumeSnapshot(ctx,cfg)
	if err!=nil {t.Fatal(err)}
	defer resumed.Cleanup()
	if resumed.UUID!=uuid {t.Fatal("snapshot UUID changed on remount")}
	check(resumed)
	if err:=resumed.Cleanup();err!=nil {t.Fatal(err)}
}
