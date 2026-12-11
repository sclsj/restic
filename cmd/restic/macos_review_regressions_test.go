package main

import (
	"github.com/restic/restic/internal/restic"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/filter"
	"github.com/restic/restic/internal/parity"
)

// Reproduces P2 bug at CLI level: "Parity verification reports OK for a pack with trailing corruption"
func TestParityCLIVerifyAndRepairTrailingBytes(t *testing.T) {
	dir := t.TempDir()
	packPath := filepath.Join(dir, "sample.pack")
	orig := bytes.Repeat([]byte("0123456789"), 10) // 100 bytes
	if err := os.WriteFile(packPath, orig, 0600); err != nil {
		t.Fatalf("write pack: %v", err)
	}

	opts := ParityOptions{
		DataShards:   parity.DefaultDataShards,
		ParityShards: parity.DefaultParityShards,
		SidecarExt:   ".fec.json",
	}
	if err := runParityCommand("generate", packPath, opts); err != nil {
		t.Fatalf("parity generate: %v", err)
	}
	if err := runParityCommand("verify", packPath, opts); err != nil {
		t.Fatalf("parity verify intact: %v", err)
	}

	// Append 14 trailing bytes -> 114 bytes total.
	appended := append(append([]byte(nil), orig...), []byte("12345678901234")...)
	if err := os.WriteFile(packPath, appended, 0600); err != nil {
		t.Fatalf("append trailing bytes: %v", err)
	}

	// parity verify MUST fail (non-nil error) on 114-byte file!
	if err := runParityCommand("verify", packPath, opts); err == nil {
		t.Fatal("parity verify reported OK for a 100-byte pack with 14 trailing bytes")
	}

	// parity repair MUST truncate and restore the exact original 100 bytes!
	if err := runParityCommand("repair", packPath, opts); err != nil {
		t.Fatalf("parity repair: %v", err)
	}
	got, err := os.ReadFile(packPath)
	if err != nil {
		t.Fatalf("read repaired pack: %v", err)
	}
	if len(got) != 100 || !bytes.Equal(got, orig) {
		t.Fatalf("parity repair left pack at %d bytes (want 100 exact original bytes)", len(got))
	}

	// Subsequent parity verify MUST pass.
	if err := runParityCommand("verify", packPath, opts); err != nil {
		t.Fatalf("parity verify after repair failed: %v", err)
	}
}

// Reproduces P1 bug: "Changing exclusions can leave newly included files out indefinitely"
func TestBackupSelectionFingerprintDetectsAllExclusionChanges(t *testing.T) {
	dir := t.TempDir()
	exclFile := filepath.Join(dir, "excludes.txt")
	if err := os.WriteFile(exclFile, []byte("*.tmp\n"), 0600); err != nil {
		t.Fatalf("write excludes file: %v", err)
	}

	baseOpts := func() BackupOptions {
		return BackupOptions{
			ExcludePatternOptions: filter.ExcludePatternOptions{
				Excludes:     []string{"*.log", "secret.txt"},
				ExcludeFiles: []string{exclFile},
			},
			ExcludeCaches:     true,
			ExcludeTMExcluded: true,
		}
	}

	targets := []string{"/Users/alice/work", "/Users/alice/docs"}
	o1 := baseOpts()
	if err := o1.ExcludePatternOptions.ResolveFiles(); err != nil {
		t.Fatalf("ResolveFiles o1: %v", err)
	}
	fp1 := computeBackupSelectionFingerprint(o1, targets)

	// Identical ordered inputs must produce the same fingerprint.
	oSame := BackupOptions{
		ExcludePatternOptions: filter.ExcludePatternOptions{
			Excludes:     []string{"*.log", "secret.txt"},
			ExcludeFiles: []string{exclFile},
		},
		ExcludeCaches:     true,
		ExcludeTMExcluded: true,
	}
	if err := oSame.ExcludePatternOptions.ResolveFiles(); err != nil {
		t.Fatalf("ResolveFiles oSame: %v", err)
	}
	if fpSame := computeBackupSelectionFingerprint(oSame, targets); fpSame != fp1 {
		t.Fatalf("expected identical fingerprint for identical ordered inputs, got %s vs %s", fpSame, fp1)
	}

	// Removing an inline exclusion MUST change the fingerprint.
	oRemoved := baseOpts()
	oRemoved.Excludes = []string{"*.log"}
	if err := oRemoved.ExcludePatternOptions.ResolveFiles(); err != nil {
		t.Fatalf("ResolveFiles oRemoved: %v", err)
	}
	if fpRemoved := computeBackupSelectionFingerprint(oRemoved, targets); fpRemoved == fp1 {
		t.Fatal("removing an exclusion did not change selection fingerprint")
	}

	// Editing the contents of --exclude-file (same CLI flag!) MUST change the fingerprint.
	if err := os.WriteFile(exclFile, []byte("*.tmp\n*.bak\n"), 0600); err != nil {
		t.Fatalf("update excludes file: %v", err)
	}
	oEditedFile := baseOpts()
	if err := oEditedFile.ExcludePatternOptions.ResolveFiles(); err != nil {
		t.Fatalf("ResolveFiles oEditedFile: %v", err)
	}
	if fpEdited := computeBackupSelectionFingerprint(oEditedFile, targets); fpEdited == fp1 {
		t.Fatal("editing --exclude-file contents did not change selection fingerprint")
	}

	// Toggling ExcludeTMExcluded, ExcludeCloudFiles, ExcludeCaches, ExcludeOtherFS, or ExcludeLargerThan MUST change it.
	oToggle := baseOpts()
	oToggle.ExcludeTMExcluded = false
	_ = oToggle.ExcludePatternOptions.ResolveFiles()
	if computeBackupSelectionFingerprint(oToggle, targets) == computeBackupSelectionFingerprint(oEditedFile, targets) {
		t.Fatal("toggling ExcludeTMExcluded did not change selection fingerprint")
	}
}

// Reproduces P1 bug: "Relative backup targets miss changes the daemon actually recorded"
func TestCanonicalizeFSEventsTargetsRelativeAndSymlink(t *testing.T) {
	realBase := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(realBase); err == nil {
		realBase = resolved
	}
	folder := filepath.Join(realBase, "folder")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatalf("mkdir folder: %v", err)
	}
	t.Chdir(realBase)

	got := canonicalizeFSEventsTargets([]string{"folder"})
	if len(got) != 1 || got[0] != folder {
		t.Fatalf("canonicalizeFSEventsTargets([folder]) = %v, want [%s]", got, folder)
	}
}

func TestBackupSelectionFingerprintPreservesNegationOrder(t *testing.T) {
	a := BackupOptions{ExcludePatternOptions:filter.ExcludePatternOptions{Excludes:[]string{"*.txt","!keep.txt"}}}
	b := BackupOptions{ExcludePatternOptions:filter.ExcludePatternOptions{Excludes:[]string{"!keep.txt","*.txt"}}}
	target := []string{"/Users/alice"}
	if computeBackupSelectionFingerprint(a,target) == computeBackupSelectionFingerprint(b,target) {
		t.Fatal("different exclusion semantics share a baseline certificate")
	}
}

func TestBackupSelectionFingerprintArchiveMapping(t *testing.T) {
	opts := BackupOptions{}
	a := []string{"/one/same", "/two/same"}
	b := []string{"/two/same", "/one/same"}
	if computeBackupSelectionFingerprint(opts,a,"same","../two/same") == computeBackupSelectionFingerprint(opts,b,"../two/same","same") {
		t.Fatal("ordered target mappings share certificate")
	}
	if computeBackupSelectionFingerprint(opts,a,"same","../two/same") == computeBackupSelectionFingerprint(opts,a,a...) {
		t.Fatal("relative and absolute archive mappings share certificate")
	}
}

func TestSelectionFingerprintIncludesImplicitCacheExclusion(t *testing.T) {
	targets:=[]string{"/Users/alice"}
	a:=BackupOptions{cacheExclusionBase:"/Users/alice/old-cache"}
	b:=BackupOptions{cacheExclusionBase:"/Users/alice/new-cache"}
	c:=BackupOptions{}
	seen:=map[string]bool{}
	for _,opts:=range []BackupOptions{a,b,c} {
		fp:=computeBackupSelectionFingerprint(opts,targets)
		if seen[fp] {t.Fatal("different implicit cache exclusions shared a fingerprint")}
		seen[fp]=true
	}
}

func TestSnapshotDiffPublicationID(t *testing.T){
	parent:=restic.Hash([]byte("parent"))
	published:=restic.Hash([]byte("published"))
	for _,x:=range []struct{id,parent restic.ID;skip,complete,dry bool;want restic.ID}{
		{published,parent,false,true,false,published},
		{restic.ID{},parent,true,true,false,parent},
		{restic.ID{},parent,false,true,false,restic.ID{}},
		{restic.ID{},parent,true,false,false,restic.ID{}},
		{restic.ID{},parent,true,true,true,restic.ID{}},
		{restic.ID{},restic.ID{},true,true,false,restic.ID{}},
		{published,parent,true,false,false,restic.ID{}},
		{published,parent,true,true,true,restic.ID{}},
	}{
		if got:=snapshotDiffPublicationID(x.id,x.parent,x.skip,x.complete,x.dry);got!=x.want{t.Fatalf("%+v got %v",x,got)}
	}
}
