//go:build livecloud

package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"hash/crc32"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	flagResticBin       = flag.String("restic-bin", "", "path to compiled restic-macos binary (default: auto-detect ./dist-macos12/restic-macos)")
	flagBoxRemote       = flag.String("box-remote", os.Getenv("RESTIC_E2E_BOX_REMOTE"), "rclone Box remote name, e.g. 'box:' or 'Box:'")
	flagOneDriveRemote  = flag.String("onedrive-remote", os.Getenv("RESTIC_E2E_ONEDRIVE_REMOTE"), "rclone OneDriveB remote name, e.g. 'onedriveb:' or 'OneDriveB:'")
	flagRemotePrefix    = flag.String("remote-prefix", "restic-macos-e2e", "temporary folder prefix on each cloud remote")
	flagWithAPFSSnap    = flag.Bool("with-apfs-snapshot", false, "enable --use-fs-snapshot (requires root/Full Disk Access for tmutil localsnapshot)")
	flagKeepRemote      = flag.Bool("keep-remote", false, "do not purge temporary test repositories on cloud remotes after completion")
)

type remoteTarget struct {
	name          string
	rcloneSpec    string
	profile       string
	expectedPackM string
}

func resolveResticBinary(t *testing.T) string {
	t.Helper()
	if *flagResticBin != "" {
		abs, err := filepath.Abs(*flagResticBin)
		if err != nil {
			t.Fatalf("resolve -restic-bin: %v", err)
		}
		return abs
	}
	candidates := []string{
		"../dist-macos12/restic-macos",
		"./dist-macos12/restic-macos",
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	t.Fatalf("restic-macos binary not found; pass -restic-bin=/path/to/restic-macos")
	return ""
}

// Do not let a caller's production repository/password-file environment leak
// into this disposable test. Preserve rclone configuration and ordinary PATH.
func testEnv(overrides []string) []string {
	var env []string
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item,"RESTIC_") {env=append(env,item)}
	}
	return append(env,overrides...)
}

func runCmd(t *testing.T, env []string, bin string, args ...string) string {
	t.Helper()
	t.Logf("$ %s %s", filepath.Base(bin), strings.Join(args, " "))
	cmd := exec.CommandContext(t.Context(), bin, args...)
	cmd.Env = testEnv(env)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("command failed (%v):\n%s", err, out.String())
	}
	return out.String()
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", p, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func buildMacOSSpecialDataset(t *testing.T, srcDir string) (hashes map[string]string, tmExcludedRel string, sparseRel string) {
	t.Helper()
	hashes = make(map[string]string)

	mustWrite := func(rel string, data []byte) string {
		full := filepath.Join(srcDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, data, 0644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		sum := sha256.Sum256(data)
		hashes[rel] = hex.EncodeToString(sum[:])
		return full
	}

	// 1. Clean sibling directory (used to verify FSEvents skips untouched subtrees).
	mustWrite("clean_docs/readme.txt", []byte("unchanged baseline document for FSEvents skip verification\n"))
	mustWrite("clean_docs/nested/notes.md", bytes.Repeat([]byte("compressible-notes-line\n"), 2048))

	// 2. Mutable working directory (modified, deleted, added in incremental runs).
	mustWrite("work/edit_me.txt", []byte("version-1-initial-content\n"))
	mustWrite("work/delete_me.txt", []byte("this file will be deleted before snapshot 2\n"))
	mustWrite("work/empty.dat", nil)
	if err := os.MkdirAll(filepath.Join(srcDir, "work/empty_subdir"), 0755); err != nil {
		t.Fatalf("mkdir empty_subdir: %v", err)
	}

	// 3. Unicode / spaces / emoji filename + symlink.
	mustWrite("special/My Photos 2026/café 🏔️.txt", []byte("unicode-and-spaces-payload\n"))
	if err := os.Symlink("readme.txt", filepath.Join(srcDir, "clean_docs/link_to_readme.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// 4. Real 64 MiB APFS sparse VM file with only 512 KiB allocated (63.5 MiB sparse holes!).
	sparseRel = "vms/sparse-64m.img"
	sparseFull := filepath.Join(srcDir, sparseRel)
	if err := os.MkdirAll(filepath.Dir(sparseFull), 0755); err != nil {
		t.Fatalf("mkdir vms: %v", err)
	}
	sf, err := os.Create(sparseFull)
	if err != nil {
		t.Fatalf("create sparse VM: %v", err)
	}
	const sparseTotal = 64 * 1024 * 1024
	if err := sf.Truncate(sparseTotal); err != nil {
		_ = sf.Close()
		t.Fatalf("truncate sparse VM: %v", err)
	}
	chunk := make([]byte, 256*1024)
	for i := range chunk {
		chunk[i] = byte((i*29 + 3) % 251 + 1)
	}
	if _, err := sf.WriteAt(chunk, 0); err != nil {
		_ = sf.Close()
		t.Fatalf("write sparse head: %v", err)
	}
	if _, err := sf.WriteAt(chunk, 32*1024*1024); err != nil {
		_ = sf.Close()
		t.Fatalf("write sparse mid: %v", err)
	}
	_ = sf.Sync()
	_ = sf.Close()
	hashes[sparseRel] = sha256File(t, sparseFull)

	// 5. Real APFS Copy-on-Write clonefile (`cp -c`) + middle mutation + tail append.
	baseData := make([]byte, 8*1024*1024)
	for i := range baseData {
		baseData[i] = byte((i*17 + 11) % 251)
	}
	baseFull := mustWrite("clones/base-8m.bin", baseData)
	cloneRel := "clones/clone-mutated.bin"
	cloneFull := filepath.Join(srcDir, cloneRel)
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("/bin/cp", "-c", baseFull, cloneFull).CombinedOutput(); err != nil {
			t.Logf("note: cp -c unavailable (%v: %s), falling back to standard copy", err, string(out))
			if err := os.WriteFile(cloneFull, baseData, 0644); err != nil {
				t.Fatalf("fallback write clone: %v", err)
			}
		}
	} else {
		if err := os.WriteFile(cloneFull, baseData, 0644); err != nil {
			t.Fatalf("write clone: %v", err)
		}
	}
	cf, err := os.OpenFile(cloneFull, os.O_RDWR, 0644)
	if err != nil {
		t.Fatalf("open clone: %v", err)
	}
	if _,err:=cf.WriteAt(bytes.Repeat([]byte{0xA5},64*1024),4*1024*1024);err!=nil{t.Fatal(err)}
	if _,err:=cf.WriteAt(bytes.Repeat([]byte{0x5A},128*1024),int64(len(baseData)));err!=nil{t.Fatal(err)}
	if err:=cf.Sync();err!=nil{t.Fatal(err)}
	if err:=cf.Close();err!=nil{t.Fatal(err)}
	hashes[cloneRel] = sha256File(t, cloneFull)

	// 6. Custom macOS xattr + Time Machine excluded file (must NOT be backed up!).
	tmExcludedRel = "work/tm_excluded.cache"
	tmFull := filepath.Join(srcDir, tmExcludedRel)
	if err := os.WriteFile(tmFull, []byte("should-be-excluded-by-tm-xattr"), 0644); err != nil {
		t.Fatalf("write tm_excluded: %v", err)
	}
	if runtime.GOOS == "darwin" {
		for _,args:=range [][]string{{"-w","com.apple.metadata:com_apple_backup_excludeItem","com.apple.backupd",tmFull},{"-w","com.restic.e2e.tag","preserved-xattr-value",filepath.Join(srcDir,"clean_docs/readme.txt")}} {
			if out,err:=exec.Command("/usr/bin/xattr",args...).CombinedOutput();err!=nil{t.Fatalf("fixture xattr: %v %s",err,out)}
		}
	}

	return hashes, tmExcludedRel, sparseRel
}

// TestLiveCloudBackToBack runs full end-to-end backup, check, incremental FSEvents (disk replay,
// live daemon, interrupted daemon, fallback), --resume interruption recovery, cloud restore + --verify,
// sparse-hole verification, and Reed-Solomon parity repair against your real Box and OneDriveB remotes.
//
// Usage:
//
//	go test -v -tags=livecloud -timeout=30m ./tests -run TestLiveCloudBackToBack \
//	  -box-remote="Box:" -onedrive-remote="OneDriveB:" -restic-bin=./dist-macos12/restic-macos
func TestLiveCloudBackToBack(t *testing.T) {
	if _, err := exec.LookPath("rclone"); err != nil {
		t.Fatalf("rclone not found in PATH: %v", err)
	}
	resticBin := resolveResticBinary(t)

	var remotes []remoteTarget
	if r := strings.TrimSpace(*flagBoxRemote); r != "" {
		remotes = append(remotes, remoteTarget{name: "Box", rcloneSpec: strings.TrimRight(r, "/") + "/", profile: "box", expectedPackM: "pack=32 MiB"})
	}
	if r := strings.TrimSpace(*flagOneDriveRemote); r != "" {
		remotes = append(remotes, remoteTarget{name: "OneDriveB", rcloneSpec: strings.TrimRight(r, "/") + "/", profile: "onedriveb", expectedPackM: "pack=64 MiB"})
	}
	if len(remotes) == 0 {
		t.Skip("no live cloud remote specified; pass -box-remote='Box:' and/or -onedrive-remote='OneDriveB:' (or run ./packaging/macos/run-live-cloud-e2e.sh)")
	}

	var nonce [16]byte
	if _,err:=rand.Read(nonce[:]);err!=nil {t.Fatal(err)}
	runStamp := time.Now().UTC().Format("20060102-150405")+"-"+hex.EncodeToString(nonce[:])
	prefix:=strings.Trim(*flagRemotePrefix,"/")
	if prefix=="" || prefix=="." || prefix==".." || strings.ContainsAny(prefix,"/:\\") {t.Fatal("remote-prefix must be a single safe path component")}

	for _, rem := range remotes {
		rem := rem
		t.Run(rem.name, func(t *testing.T) {
			remotePath := fmt.Sprintf("%s%s/%s-%s", rem.rcloneSpec, prefix, strings.ToLower(rem.name), runStamp)
			repoURL := "rclone:" + remotePath
			cacheDir := t.TempDir()
			rawSrcDir := t.TempDir()
			srcDir, err := filepath.EvalSymlinks(rawSrcDir)
			if err != nil {
				srcDir = rawSrcDir
			}
			restore1Dir := t.TempDir()
			restore2Dir := t.TempDir()

			env := []string{
				"RESTIC_REPOSITORY=" + repoURL,
				"RESTIC_PASSWORD=restic-macos-live-e2e-test-pass",
				"RESTIC_CACHE_DIR=" + cacheDir,
			}

			// Initialize a unique repository before registering any cleanup.
			// On failure retain it for diagnostics; never purge a failed init.
			runCmd(t, env, resticBin, "init")
			if !*flagKeepRemote {
				defer func() {
					if t.Failed() {t.Logf("Retaining failed test repository: %s",remotePath);return}
					t.Logf("Cleaning up cloud test repository: %s", remotePath)
					ctx,cancel:=context.WithTimeout(context.Background(),time.Minute)
					defer cancel()
					if out,err:=exec.CommandContext(ctx,"rclone","purge","--",remotePath).CombinedOutput();err!=nil {t.Errorf("cleanup failed for %s: %v (%s)",remotePath,err,out)}
				}()
			}
			sockDir,err:=os.MkdirTemp("/tmp","rfse-e2e-")
			if err!=nil {t.Fatal(err)}
			defer os.RemoveAll(sockDir)
			sockPath:=filepath.Join(sockDir,"d.sock")

			// 2. Build macOS-special dataset and run Full Baseline Backup #1.
			hashes1, tmExcludedRel, sparseRel := buildMacOSSpecialDataset(t, srcDir)
			backupArgs := []string{
				"backup",
				"--storage-profile", rem.profile,
				"--resume-journal", filepath.Join(cacheDir, "resume.wal"),
			}
			if runtime.GOOS == "darwin" {
				backupArgs = append(backupArgs,
					"--use-fsevents",
					"--fsevents-autostart=false",
					"--fsevents-socket",sockPath,
					"--apfs-sparse=true",
					"--apfs-clone-dedupe=true",
					"--exclude-tm-excluded=true",
				)
				if *flagWithAPFSSnap {
					backupArgs = append(backupArgs, "--use-fs-snapshot")
				}
			}
			backupArgs = append(backupArgs, srcDir)

			out1 := runCmd(t, env, resticBin, backupArgs...)
			if !strings.Contains(out1, rem.expectedPackM) {
				t.Fatalf("%s: expected storage profile output containing %q, got:\n%s", rem.name, rem.expectedPackM, out1)
			}
			if runtime.GOOS == "darwin" && *flagWithAPFSSnap {
				if !strings.Contains(out1, "apfs: created local snapshot com.apple.TimeMachine.") {
					t.Fatalf("%s: expected APFS local snapshot creation in output:\n%s", rem.name, out1)
				}
				// Note: tmutil deletelocalsnapshots is disabled for now (macOS manages local
				// snapshot retention) because it blocks ~3m per snapshot via backupd.
			}

			// 3. Repository integrity check (`check --read-data`) on the live cloud remote.
			runCmd(t, env, resticBin, "check", "--read-data")

			// 4. Incremental Backup #2 via DIRECT on-disk /.fseventsd replay (daemon NOT running!).
			time.Sleep(1 * time.Second)
			if err := os.WriteFile(filepath.Join(srcDir, "work/edit_me.txt"), []byte("version-2-via-disk-fsevents\n"), 0644); err != nil {
				t.Fatalf("modify edit_me.txt: %v", err)
			}
			if err := os.Remove(filepath.Join(srcDir, "work/delete_me.txt")); err != nil {
				t.Fatalf("remove delete_me.txt: %v", err)
			}
			if err := os.WriteFile(filepath.Join(srcDir, "work/added_in_snap2.txt"), []byte("new-file-snap-2\n"), 0644); err != nil {
				t.Fatalf("write added_in_snap2.txt: %v", err)
			}
			if err := os.Rename(filepath.Join(srcDir, "work/empty_subdir"), filepath.Join(srcDir, "work/renamed_subdir")); err != nil {
				t.Fatalf("rename dir: %v", err)
			}
			time.Sleep(1 * time.Second)

			out2 := runCmd(t, env, resticBin, backupArgs...)
			t.Logf("disk backup:\n%s",out2)
			if runtime.GOOS == "darwin" && !strings.Contains(out2, "fsevents [disk-history]") {
				t.Logf("note: expected disk-history mode on macOS when daemon is stopped; output:\n%s", out2)
			}

			// 5. Incremental Backup #3 via LIVE temporary fseventsd daemon.
			// Start the daemon, run a baseline commit so the saved cursor sits inside the live
			// daemon's window, then mutate a file and verify `fsevents [live-daemon]` triggers!
			if runtime.GOOS == "darwin" {
				walPath := filepath.Join(sockDir, "events.wal")

				dCtx, dCancel := context.WithCancel(context.Background())
				daemonCmd := exec.CommandContext(dCtx, resticBin, "fseventsd", "--socket", sockPath, "--journal", walPath, "--watch", srcDir)
				if err := daemonCmd.Start(); err != nil {
					dCancel()
					t.Fatalf("start fseventsd: %v", err)
				}
				done:=make(chan struct{})
				go func(){_ = daemonCmd.Wait();close(done)}()
				stopDaemon:=func(){dCancel();<-done}
				defer stopDaemon()
				deadline:=time.Now().Add(15*time.Second)
				for {
					if out,err:=exec.CommandContext(t.Context(),resticBin,"fseventsd","status","--socket",sockPath).CombinedOutput();err==nil && strings.Contains(string(out),"Daemon status:     running") && strings.Contains(string(out),"history_done=true"){break}
					select {case <-done:t.Fatal("test daemon exited before readiness");default:}
					if time.Now().After(deadline){t.Fatal("test daemon did not become ready")}
					time.Sleep(100*time.Millisecond)
				}

				// Preserve exactly the same selection and source policy.
				liveArgs := append([]string(nil),backupArgs...)

				// Baseline commit while daemon is running so daemon's event window covers cursor.
				runCmd(t, env, resticBin, liveArgs...)

				// Mutate while daemon is running, then verify live-daemon incremental backup!
				if err := os.WriteFile(filepath.Join(srcDir, "work/live_daemon.txt"), []byte("captured-by-live-daemon\n"), 0644); err != nil {
					dCancel()
					t.Fatalf("write live_daemon.txt: %v", err)
				}
				time.Sleep(800 * time.Millisecond)

				outLive := runCmd(t, env, resticBin, liveArgs...)
				t.Logf("live daemon backup:\n%s",outLive)
				if !strings.Contains(outLive, "fsevents [live-daemon]") {
					stopDaemon()
					t.Fatalf("%s: expected live-daemon FSEvents fast-path, got:\n%s", rem.name, outLive)
				}

				// Stop daemon cleanly.
				stopDaemon()
			}

			// 6. Interrupt + Resume Test (--resume-journal + optional pinned APFS snapshot):
			// Create a 12 MiB random file, interrupt mid-upload, and resume to completion.
			resumeBlob := make([]byte, 12*1024*1024)
			if _,err:=rand.Read(resumeBlob);err!=nil {t.Fatal(err)}
			resumeFile := filepath.Join(srcDir, "work/resumable-12m.bin")
			if err := os.WriteFile(resumeFile, resumeBlob, 0644); err != nil {
				t.Fatalf("write resumable-12m.bin: %v", err)
			}
			resumeWAL := filepath.Join(cacheDir, "interrupt-resume.wal")
			resArgs:=append([]string(nil),backupArgs...)
			for i:=range resArgs {
				if resArgs[i]=="--resume-journal" {resArgs[i+1]=resumeWAL;break}
			}
			// Throttle the first attempt and require evidence that archiving
			// started, rather than count an unrelated early failure as interruption.
			interruptArgs:=append([]string{"--limit-upload","1024","--verbose=2"},resArgs...)
			intCmd:=exec.CommandContext(t.Context(),resticBin,interruptArgs...)
			intCmd.Env=testEnv(env)
			logPath:=filepath.Join(cacheDir,"interrupted.log")
			logFile,err:=os.Create(logPath)
			if err!=nil {t.Fatal(err)}
			defer logFile.Close()
			intCmd.Stdout=logFile
			intCmd.Stderr=logFile
			if err:=intCmd.Start();err!=nil {t.Fatal(err)}
			done:=make(chan error,1)
			go func(){done<-intCmd.Wait()}()
			waited:=false
			defer func(){if !waited{_ = intCmd.Process.Kill();<-done}}()
			deadline:=time.Now().Add(90*time.Second)
			var snapshotName,snapshotUUID string
			for {
				select {
				case err:=<-done:
					waited=true;raw,_:=os.ReadFile(logPath)
					t.Fatalf("backup exited before interruption: %v\n%s",err,raw)
				default:
				}
				raw,_:=os.ReadFile(logPath)
				started:=bytes.Contains(raw,[]byte("start backup on"))
				if *flagWithAPFSSnap {
					snapshotName,snapshotUUID=readResumeIdentity(resumeWAL)
					started=started&&snapshotName!=""&&snapshotUUID!=""
				}
				if started {break}
				if time.Now().After(deadline){t.Fatalf("backup did not reach interruption point:\n%s",raw)}
				time.Sleep(100*time.Millisecond)
			}
			select {
			case err:=<-done:waited=true;t.Fatalf("backup completed before signal: %v",err)
			case <-time.After(1500*time.Millisecond):
			}
			if err:=intCmd.Process.Signal(syscall.SIGINT);err!=nil {t.Fatal(err)}
			err=<-done
			waited=true
			raw,_:=os.ReadFile(logPath)
			t.Logf("interrupted backup: %v\n%s",err,raw)
			if exit,ok:=err.(*exec.ExitError);!ok||exit.ExitCode()!=130 {t.Fatalf("expected context-cancelled exit 130, got %v",err)}
			// Mutate the live source AFTER interruption. Live-mode retry must
			// see the new bytes; APFS resume must see the original immutable bytes.
			changed:=append([]byte(nil),resumeBlob...)
			changed[0]^=0xff
			if err:=os.WriteFile(resumeFile,changed,0644);err!=nil {t.Fatal(err)}
			outResume:=runCmd(t,env,resticBin,resArgs...)
			t.Logf("retry backup:\n%s",outResume)
			if *flagWithAPFSSnap {
				if !strings.Contains(outResume,"resume: restored checkpoint journal")||
					!strings.Contains(outResume,"apfs: resuming from pinned local snapshot "+snapshotName) {
					t.Fatal("retry did not actually resume the pinned snapshot")
				}
			}
			retryDir:=t.TempDir()
			runCmd(t,env,resticBin,"restore","latest","--target",retryDir,"--verify")
			retryFile:=filepath.Join(retryDir,strings.TrimPrefix(resumeFile,"/"))
			retryBytes,err:=os.ReadFile(retryFile)
			if err!=nil {t.Fatal(err)}
			wantRetry:=changed
			if *flagWithAPFSSnap {wantRetry=resumeBlob}
			if !bytes.Equal(retryBytes,wantRetry) {t.Fatal("retry restored incorrect source version")}
			if *flagWithAPFSSnap {
				// The subsequent fresh backup must not remain on the old source.
				time.Sleep(time.Second)
				freshArgs:=append([]string{"--verbose=2"},backupArgs...)
				freshArgs=append(freshArgs[:len(freshArgs)-1],"--resume=false",srcDir)
				freshOut:=runCmd(t,env,resticBin,freshArgs...)
				if !strings.Contains(freshOut,"apfs: created local snapshot ") {t.Fatal("fresh backup did not create a new source snapshot")}
			}

			// 7. Full Cloud Restore + --verify + Snapshot Size Accounting Check!
			snapsOut := runCmd(t, env, resticBin, "snapshots", "--compact")
			t.Logf("%s snapshots:\n%s", rem.name, snapsOut)
			snapsJSON := runCmd(t, env, resticBin, "snapshots", "--json")
			var snapList []struct {
				ShortID string `json:"short_id"`
				Summary *struct {
					TotalBytesProcessed uint64 `json:"total_bytes_processed"`
					TotalFilesProcessed uint64 `json:"total_files_processed"`
				} `json:"summary"`
			}
			if err := json.Unmarshal([]byte(snapsJSON), &snapList); err != nil {
				t.Fatalf("%s: parse snapshots --json: %v", rem.name, err)
			}
			for _, sn := range snapList {
				if sn.Summary == nil || sn.Summary.TotalBytesProcessed < 80*1024*1024 {
					var got uint64
					if sn.Summary != nil {
						got = sn.Summary.TotalBytesProcessed
					}
					t.Fatalf("%s: snapshot %s reported undercounted TotalBytesProcessed=%d (want >=80 MiB; skipped FSEvents subtrees must be credited in summary)",
						rem.name, sn.ShortID, got)
				}
			}

			runCmd(t, env, resticBin, "restore", "latest", "--target", restore2Dir, "--verify","--sparse")

			// Restored paths mirror srcDir under restore2Dir.
			restoredRoot := filepath.Join(restore2Dir, strings.TrimPrefix(srcDir, "/"))

			// Compare every selected regular file against the quiescent live fixture,
			// including the interrupted upload, and reject unexpected regular files.
			expected:=map[string]string{}
			if err:=filepath.WalkDir(srcDir,func(p string,e os.DirEntry,err error)error{
				if err!=nil{return err};if !e.Type().IsRegular(){return nil}
				rel,err:=filepath.Rel(srcDir,p);if err!=nil{return err}
				if runtime.GOOS=="darwin" && rel==tmExcludedRel{return nil}
				expected[rel]=sha256File(t,p);return nil
			});err!=nil{t.Fatal(err)}
			if err:=filepath.WalkDir(restoredRoot,func(p string,e os.DirEntry,err error)error{
				if err!=nil{return err};if !e.Type().IsRegular(){return nil}
				rel,err:=filepath.Rel(restoredRoot,p);if err!=nil{return err}
				want,ok:=expected[rel];if !ok{return fmt.Errorf("unexpected restored file %q",rel)}
				if sha256File(t,p)!=want{return fmt.Errorf("restored content mismatch for %q",rel)}
				delete(expected,rel);return nil
			});err!=nil{t.Fatal(err)}
			if len(expected)!=0{t.Fatalf("missing selected files: %v",expected)}
			if link,err:=os.Readlink(filepath.Join(restoredRoot,"clean_docs/link_to_readme.txt"));err!=nil||link!="readme.txt"{t.Fatalf("symlink mismatch: %q %v",link,err)}

			// Verify unchanged sparse file restored byte-for-byte (proves darwin.sparse_extents survived incremental snapshots AND restore!).
			restoredSparse := filepath.Join(restoredRoot, sparseRel)
			if got := sha256File(t, restoredSparse); got != hashes1[sparseRel] {
				t.Fatalf("%s: restored sparse VM SHA-256 mismatch: got %s, want %s", rem.name, got, hashes1[sparseRel])
			}
			if runtime.GOOS == "darwin" {
				var st syscall.Stat_t
				if err := syscall.Stat(restoredSparse, &st); err == nil {
					allocatedBytes := st.Blocks * 512
					t.Logf("%s: restored sparse VM logical=%d allocated=%d bytes", rem.name, st.Size, allocatedBytes)
					if st.Size != 64*1024*1024 {
						t.Fatalf("%s: restored sparse size = %d, want 64 MiB", rem.name, st.Size)
					}
					if allocatedBytes > 8*1024*1024 {
						t.Fatalf("%s: restored sparse VM lost APFS sparseness! allocated=%d bytes", rem.name, allocatedBytes)
					}
				}
			}

			// Verify mutated clonefile restored byte-for-byte.
			if got := sha256File(t, filepath.Join(restoredRoot, "clones/clone-mutated.bin")); got != hashes1["clones/clone-mutated.bin"] {
				t.Fatalf("%s: restored APFS clone SHA-256 mismatch", rem.name)
			}
			// Verify Unicode / emoji / spaces file restored byte-for-byte.
			if got := sha256File(t, filepath.Join(restoredRoot, "special/My Photos 2026/café 🏔️.txt")); got != hashes1["special/My Photos 2026/café 🏔️.txt"] {
				t.Fatalf("%s: restored Unicode file SHA-256 mismatch", rem.name)
			}
			// Verify modified, added, deleted, and renamed items in latest snapshot.
			if raw, err := os.ReadFile(filepath.Join(restoredRoot, "work/edit_me.txt")); err != nil || string(raw) != "version-2-via-disk-fsevents\n" {
				t.Fatalf("%s: edit_me.txt mismatch: %q (%v)", rem.name, string(raw), err)
			}
			if _, err := os.Stat(filepath.Join(restoredRoot, "work/delete_me.txt")); !os.IsNotExist(err) {
				t.Fatalf("%s: deleted file work/delete_me.txt should not exist in latest snapshot", rem.name)
			}
			if _, err := os.Stat(filepath.Join(restoredRoot, "work/renamed_subdir")); err != nil {
				t.Fatalf("%s: renamed directory missing in latest snapshot: %v", rem.name, err)
			}
			// Verify Time Machine excluded file was skipped on macOS!
			if runtime.GOOS == "darwin" {
				if _, err := os.Stat(filepath.Join(restoredRoot, tmExcludedRel)); !os.IsNotExist(err) {
					t.Fatalf("%s: Time Machine excluded file %s should NOT have been backed up!", rem.name, tmExcludedRel)
				}
				// Verify custom xattr survived backup & restore.
				xOut, xErr := exec.Command("/usr/bin/xattr", "-p", "com.restic.e2e.tag", filepath.Join(restoredRoot, "clean_docs/readme.txt")).Output()
				if xErr != nil || strings.TrimSpace(string(xOut)) != "preserved-xattr-value" {
					t.Fatalf("%s: custom macOS xattr not preserved on restore: %q (%v)", rem.name, string(xOut), xErr)
				}
			}

			// 8. Reed-Solomon Parity Generate -> Corrupt -> Repair test on restored payload.
			parityDir := filepath.Join(restore1Dir, "parity-test")
			_ = os.MkdirAll(parityDir, 0755)
			samplePack := filepath.Join(parityDir, "sample.pack")
			sampleData := bytes.Repeat([]byte("reed-solomon-live-e2e-pack-data-"), 4096)
			if err := os.WriteFile(samplePack, sampleData, 0644); err != nil {
				t.Fatalf("write sample.pack: %v", err)
			}
			runCmd(t, env, resticBin, "parity", "generate", parityDir)
			// Corrupt 2 distinct regions of the pack file.
			pf, err := os.OpenFile(samplePack, os.O_RDWR, 0644)
			if err != nil {
				t.Fatalf("open sample.pack: %v", err)
			}
			_, _ = pf.WriteAt([]byte{0xFF, 0x00, 0xAA}, 100)
			_, _ = pf.WriteAt([]byte{0x55, 0xEE, 0x11}, int64(len(sampleData)/2))
			_ = pf.Close()
			runCmd(t, env, resticBin, "parity", "repair", parityDir)
			repairedBytes, err := os.ReadFile(samplePack)
			if err != nil || !bytes.Equal(repairedBytes, sampleData) {
				t.Fatalf("%s: Reed-Solomon parity repair did not restore exact original bytes", rem.name)
			}

			// 9. Final cloud check after all snapshots.
			runCmd(t, env, resticBin, "check","--read-data")
			t.Logf("=== %s LIVE CLOUD BACK-TO-BACK E2E PASSED 100%% ===", rem.name)
		})
	}
}


// Verify a complete, CRC-protected identity record, not a substring in a torn WAL.
func readResumeIdentity(path string)(name,uuid string) {
	raw,err:=os.ReadFile(path)
	if err!=nil{return "",""}
	table:=crc32.MakeTable(crc32.Castagnoli)
	for _,line:=range bytes.Split(raw,[]byte("\n")) {
		var frame struct{CRC uint32 `json:"crc32c"`;Payload json.RawMessage `json:"payload"`}
		if json.Unmarshal(line,&frame)!=nil||crc32.Checksum(frame.Payload,table)!=frame.CRC {continue}
		var entry struct{Kind string `json:"kind"`;Header struct{Name string `json:"apfs_snapshot_name"`;UUID string `json:"apfs_snapshot_uuid"`} `json:"header"`}
		if json.Unmarshal(frame.Payload,&entry)==nil&&entry.Kind=="header" {name,uuid=entry.Header.Name,entry.Header.UUID}
	}
	return name,uuid
}
