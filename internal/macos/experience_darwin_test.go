//go:build darwin && cgo

package macos

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMacOSNativeChecks(t *testing.T) {
	// Exercise IOKit battery power query without crashing.
	_ = IsOnBattery()

	// Exercise IOKit sleep assertion acquire + release.
	assertion, err := PreventIdleSleep("restic-macos unit test")
	if err == nil && assertion != nil {
		assertion.Release()
	}

	// Verify Time Machine system path exclusion and regular file non-exclusion.
	if !IsTimeMachineExcluded("/Users/alice/.Spotlight-V100") {
		t.Fatal("expected .Spotlight-V100 to be excluded")
	}
	tmp := filepath.Join(t.TempDir(), "normal.txt")
	if err := os.WriteFile(tmp, []byte("ok"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if IsTimeMachineExcluded(tmp) {
		t.Fatal("normal temp file should not be Time Machine excluded")
	}
	if IsDatalessCloudPlaceholder(tmp) {
		t.Fatal("normal temp file should not have SF_DATALESS flag")
	}
}
