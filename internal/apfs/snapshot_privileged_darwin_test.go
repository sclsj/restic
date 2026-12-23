//go:build darwin

package apfs

import (
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"github.com/restic/restic/internal/fsevents"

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
	clean:=filepath.Join(dir,"clean")
	if err:=os.Mkdir(clean,0700);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile(filepath.Join(clean,"same"),[]byte("same"),0600);err!=nil{t.Fatal(err)}
	// A link on the snapshot mount will resolve to the live source. The
	// protected-path fallback must check its containing mount as well.
	link := filepath.Join(dir, "back-to-live")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	genFixtures:=prepareGenerationFixtures(t,dir)
	defer genFixtures.close(t)
	base,err:=os.MkdirTemp("/private/tmp","restic-apfs-mount-")
	if err!=nil {t.Fatal(err)}
	// MkdirTemp creates mode 0700; testing.TempDir may use 0755.
	defer func(){entries,err:=os.ReadDir(base);if err!=nil {t.Error(err);return};for _,e:=range entries {p:=filepath.Join(base,e.Name());if e.Type().IsRegular() && filepath.Ext(p)==".lock" {_=os.Remove(p)}};if err:=os.Remove(base);err!=nil {t.Errorf("cleanup temporary base (left intact if mount remains): %v",err)}}()
	cfg:=SnapshotConfig{VolumePath:DefaultDataVolume,MountBaseDir:base}
	h,err:=CreateOrResumeSnapshot(ctx,cfg)
	if err!=nil {t.Fatalf("real snapshot create/mount: %v",err)}
	defer h.Cleanup()
	if h.UUID=="" {t.Fatal("no UUID on real snapshot")}
	if err:=os.WriteFile(source,[]byte("live modified"),0600);err!=nil {t.Fatal(err)}
	genFixtures.mutate(t)
	check:=func(handle *SnapshotHandle) {
		t.Helper()
		if err := handle.verifyLiveVolume(source, 0, syscall.EPERM); err != nil {
			t.Fatalf("denied path on the verified live volume: %v", err)
		}
		for _, path := range []string{source, link} {
			if err := handle.verifyLiveVolume(handle.ResolveSnapshotPath(path), 0, syscall.EPERM); err == nil {
				t.Fatalf("accepted snapshot mount as live volume for %q", path)
			}
		}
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
	// Simulate an interrupted owner. A comparison must release the lock and
	// descriptor but leave the mount for that owner's next resume.
	retained := cfg
	retained.KeepOnInterrupt = true
	owner, err := CreateOrResumeSnapshot(ctx, retained)
	if err != nil { t.Fatal(err) }
	if err := owner.Cleanup(); err != nil { t.Fatal(err) }
	borrow := cfg
	borrow.BorrowExisting = true
	reader, err := CreateOrResumeSnapshot(ctx, borrow)
	if err != nil { t.Fatal(err) }
	check(reader)
	reader.MarkCompleted()
	if err := reader.Cleanup(); err != nil { t.Fatal(err) }
	if !isMounted(owner.MountPoint) { t.Fatal("comparison unmounted another backup's source") }
	resumed,err:=CreateOrResumeSnapshot(ctx,cfg)
	if err!=nil {t.Fatal(err)}
	defer resumed.Cleanup()
	if resumed.UUID!=uuid {t.Fatal("snapshot UUID changed on remount")}
	check(resumed)
	// The original snapshot remains mounted while we obtain a second real
	// immutable source. Never delete Time Machine snapshots during testing.
	time.Sleep(1100*time.Millisecond)
	fresh,err:=CreateOrResumeSnapshot(ctx,SnapshotConfig{VolumePath:DefaultDataVolume,MountBaseDir:base})
	if err!=nil{t.Fatalf("create second snapshot: %v",err)}
	defer fresh.Cleanup()
	if fresh.UUID==resumed.UUID{t.Fatal("second snapshot reused previous UUID")}
	entries,err:=CompareSnapshotViews(ctx,NewSnapshotFS(fs.NewLocal(),resumed),NewSnapshotFS(fs.NewLocal(),fresh),[]string{dir},false)
	if err!=nil{t.Fatal(err)}
	for _,p:=range []string{source,filepath.Join(clean,"same"),clean,dir}{
		a,ad:=snapshotGenerationProbe(NewSnapshotFS(fs.NewLocal(),resumed),p)
		b,bd:=snapshotGenerationProbe(NewSnapshotFS(fs.NewLocal(),fresh),p)
		t.Logf("generation probe %s: file %d -> %d; recursive directory %d -> %d (zero = unavailable)",filepath.Base(p),a,b,ad,bd)
	}
	// Check both raw mount identity and stable archive identity across mounts.
	for _,h:=range []*SnapshotHandle{resumed,fresh}{
		f,err:=NewSnapshotFS(fs.NewLocal(),h).OpenFile(clean,fs.O_NOFOLLOW,true)
		if err!=nil{t.Fatal(err)}
		fi,err:=f.Stat()
		if err!=nil||fi.DeviceID!=h.DeviceID(){t.Fatal("raw mount device identity changed")}
		if dev:=f.(interface{ArchiveDeviceID()uint64}).ArchiveDeviceID();dev!=h.sourceDeviceID||dev==fi.DeviceID{t.Fatal("archive device not separated from mount device")}
		if err:=f.Close();err!=nil{t.Fatal(err)}
	}
	idx:=fsevents.NewDirtyPathIndex(entries)
	genFixtures.inspect(t,NewSnapshotFS(fs.NewLocal(),resumed),NewSnapshotFS(fs.NewLocal(),fresh),idx)
	if idx.ShouldSkipDir(source){t.Fatal("real APFS comparison missed modification")}
	if !idx.ShouldSkipDir(clean){t.Fatal("unchanged real APFS subtree was not reusable")}
	if err:=fresh.Cleanup();err!=nil{t.Fatal(err)}
	if err:=resumed.Cleanup();err!=nil {t.Fatal(err)}
}
