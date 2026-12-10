//go:build darwin && cgo

package fsevents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMacOSRealDiskFSEventsReplayAndTimeLookup(t *testing.T) {
	// Resolve symlinks (e.g. /var -> /private/var) so watch paths match kernel FSEvents paths.
	rawDir := t.TempDir()
	dir, err := filepath.EvalSymlinks(rawDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	volUUID, err := GetVolumeUUID(dir)
	if err != nil || volUUID == "" {
		t.Fatalf("GetVolumeUUID(%q) failed: uuid=%q err=%v", dir, volUUID, err)
	}
	beforeID := GetCurrentEventID()
	if beforeID == 0 {
		t.Fatal("GetCurrentEventID returned 0 on macOS")
	}

	// Verify snapshot-timestamp lookup works against macOS /.fseventsd.
	histID, err := LookupEventIDBeforeTime(dir, time.Now().Add(-2*time.Second))
	if err != nil {
		t.Fatalf("LookupEventIDBeforeTime failed: %v", err)
	}
	t.Logf("macOS FSEvents: volUUID=%s beforeID=%d lookupBefore2s=%d", volUUID, beforeID, histID)

	// Mutate real files inside dir WITHOUT running restic fseventsd.
	dirtySub := filepath.Join(dir, "dirty-folder")
	cleanSub := filepath.Join(dir, "clean-folder")
	if err := os.MkdirAll(cleanSub, 0700); err != nil {
		t.Fatalf("mkdir cleanSub: %v", err)
	}
	// Let cleanSub settle, then capture a fresh cursor before mutating dirtySub.
	time.Sleep(300 * time.Millisecond)
	cursorAfterBaseline := GetCurrentEventID()

	if err := os.MkdirAll(dirtySub, 0700); err != nil {
		t.Fatalf("mkdir dirtySub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirtySub, "changed.txt"), []byte("hello macos fsevents"), 0600); err != nil {
		t.Fatalf("write changed.txt: %v", err)
	}
	// Allow macOS kernel fseventsd to flush the event batch.
	time.Sleep(800 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := ReplayFromDisk(ctx, []string{dir}, cursorAfterBaseline, volUUID)
	if err != nil {
		t.Fatalf("ReplayFromDisk failed: %v", err)
	}
	if !resp.HistoryDone {
		t.Fatal("expected HistoryDone=true from macOS /.fseventsd replay")
	}
	if resp.FullScanRequired {
		t.Fatalf("unexpected FullScanRequired=true from fresh replay: %+v", resp)
	}

	idx := NewDirtyPathIndex(resp.DirtyPaths)
	t.Logf("macOS /.fseventsd direct replay: cursor %d -> %d, dirtyEntries=%d", cursorAfterBaseline, resp.CurrentEventID, len(resp.DirtyPaths))

	if idx.ShouldSkipDir(dirtySub) {
		t.Fatalf("expected dirtySub %q to NOT be skipped (dirty paths: %+v)", dirtySub, resp.DirtyPaths)
	}

	// Verify UUID mismatch forces FullScanRequired=true cleanly.
	mismatchResp, err := ReplayFromDisk(ctx, []string{dir}, cursorAfterBaseline, "WRONG-UUID-0000")
	if err != nil {
		t.Fatalf("ReplayFromDisk mismatch err: %v", err)
	}
	if !mismatchResp.FullScanRequired {
		t.Fatal("expected FullScanRequired=true when VolumeUUID mismatches")
	}
}

func TestMacOSRealDaemonLifecycleAndCrashRecovery(t *testing.T) {
	// Use /tmp for short Unix socket path (<104 bytes on macOS).
	sockDir, err := os.MkdirTemp("/tmp", "rfse-life-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	defer os.RemoveAll(sockDir)

	watchRaw := t.TempDir()
	watchDir, err := filepath.EvalSymlinks(watchRaw)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	sockPath := filepath.Join(sockDir, "d.sock")
	walPath := filepath.Join(sockDir, "events.wal")

	// Phase 1: Start live daemon, mutate a file, verify live Status + Query.
	d1, err := NewDaemon(DaemonConfig{
		SocketPath:  sockPath,
		JournalPath: walPath,
		WatchPaths:  []string{watchDir},
		Latency:     100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDaemon #1: %v", err)
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	done1 := make(chan error, 1)
	go func() { done1 <- d1.Run(ctx1) }()

	client := NewClient(sockPath)
	var st *IPCResponse
	for i := 0; i < 30; i++ {
		if s, err := client.Status(context.Background()); err == nil {
			st = s
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st == nil || !st.HistoryDone || st.VolumeUUID == "" {
		cancel1()
		t.Fatalf("daemon #1 did not become healthy: %+v", st)
	}
	cursor0 := st.CurrentEventID

	f1 := filepath.Join(watchDir, "phase1.txt")
	if err := os.WriteFile(f1, []byte("live-event"), 0600); err != nil {
		cancel1()
		t.Fatalf("write phase1.txt: %v", err)
	}
	time.Sleep(500 * time.Millisecond)

	q1, err := client.QueryDirtyPathsWithUUID(context.Background(), cursor0, st.VolumeUUID)
	if err != nil {
		cancel1()
		t.Fatalf("Query #1 failed: %v", err)
	}
	if q1.FullScanRequired || len(q1.DirtyPaths) == 0 {
		cancel1()
		t.Fatalf("expected live dirty paths after phase1 write, got %+v", q1)
	}

	// Phase 2: Stop daemon #1 WITHOUT committing cursor (simulating crash + offline mutation!).
	cancel1()
	<-done1

	f2 := filepath.Join(watchDir, "while-crashed.txt")
	if err := os.WriteFile(f2, []byte("mutated-while-daemon-down"), 0600); err != nil {
		t.Fatalf("write while-crashed.txt: %v", err)
	}
	time.Sleep(500 * time.Millisecond)

	// Phase 3: Restart daemon #2 against the SAME WAL -> must replay from /.fseventsd & wait for HistoryDone!
	d2, err := NewDaemon(DaemonConfig{
		SocketPath:  sockPath,
		JournalPath: walPath,
		WatchPaths:  []string{watchDir},
		Latency:     100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewDaemon #2: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { done2 <- d2.Run(ctx2) }()
	defer func() {
		cancel2()
		<-done2
	}()

	var q2 *IPCResponse
	for i := 0; i < 30; i++ {
		if resp, err := client.QueryDirtyPathsWithUUID(context.Background(), cursor0, st.VolumeUUID); err == nil {
			q2 = resp
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if q2 == nil {
		t.Fatal("daemon #2 query failed after restart")
	}
	if !q2.HistoryDone || !q2.ReplayedAfterRestart {
		t.Fatalf("expected HistoryDone=true & ReplayedAfterRestart=true after restart, got %+v", q2)
	}

	idx2 := NewDirtyPathIndex(q2.DirtyPaths)
	if idx2.ShouldSkipDir(watchDir) {
		t.Fatalf("expected watchDir to be dirty after crash recovery, got %+v", q2.DirtyPaths)
	}
	t.Logf("macOS daemon crash recovery verified: mode=%s replayed=%v dirty=%d", q2.Mode, q2.ReplayedAfterRestart, len(q2.DirtyPaths))
}

func TestRenderLaunchdPlistValidXML(t *testing.T) {
	plist := RenderLaunchdPlist(LaunchdConfig{
		BinaryPath:  "/usr/local/bin/restic-macos",
		SocketPath:  "/tmp/test.sock",
		JournalPath: "/tmp/test.wal",
		WatchPaths:  []string{"/Users/alice"},
	})
	for _, want := range []string{"com.restic.fseventsd", "<key>KeepAlive</key>", "<key>RunAtLoad</key>", "/usr/local/bin/restic-macos", "/Users/alice"} {
		if !strings.Contains(plist, want) {
			t.Fatalf("generated launchd plist missing %q:\n%s", want, plist)
		}
	}
}
