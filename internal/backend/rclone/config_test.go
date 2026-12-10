package rclone

import (
	"strings"
	"testing"
)

func TestApplyMeasuredProfile(t *testing.T) {
	// 1. Auto-detect Box remote.
	boxCfg, err := ParseConfig("rclone:box:restic-repo")
	if err != nil {
		t.Fatalf("ParseConfig box: %v", err)
	}
	boxCfg.ApplyMeasuredProfile()
	if boxCfg.Connections != 8 {
		t.Fatalf("box connections = %d, want 8", boxCfg.Connections)
	}
	for _, wantFlag := range []string{"--transfers=8", "--checkers=4", "--box-upload-cutoff=50M", "--tpslimit=14"} {
		if !strings.Contains(boxCfg.Args, wantFlag) {
			t.Fatalf("box args %q missing %q", boxCfg.Args, wantFlag)
		}
	}
	// Idempotency: calling ApplyMeasuredProfile twice must not duplicate flags.
	argsBefore := boxCfg.Args
	boxCfg.ApplyMeasuredProfile()
	if boxCfg.Args != argsBefore {
		t.Fatalf("ApplyMeasuredProfile not idempotent: %q != %q", boxCfg.Args, argsBefore)
	}

	// 2. Auto-detect OneDriveB remote.
	odCfg, err := ParseConfig("rclone:OneDriveB:restic-repo")
	if err != nil {
		t.Fatalf("ParseConfig onedriveb: %v", err)
	}
	odCfg.ApplyMeasuredProfile()
	if odCfg.Connections != 4 {
		t.Fatalf("onedriveb connections = %d, want 4", odCfg.Connections)
	}
	for _, wantFlag := range []string{"--transfers=4", "--checkers=4", "--onedrive-chunk-size=40M", "--onedrive-list-chunk=1000"} {
		if !strings.Contains(odCfg.Args, wantFlag) {
			t.Fatalf("onedriveb args %q missing %q", odCfg.Args, wantFlag)
		}
	}

	// 3. Preserve custom user-supplied Connections override.
	customConn := NewConfig()
	customConn.Remote = "box:custom"
	customConn.Connections = 12
	customConn.ApplyMeasuredProfile()
	if customConn.Connections != 12 {
		t.Fatalf("custom connections overridden: got %d, want 12", customConn.Connections)
	}

	// 4. Profile "none" disables all automatic tuning.
	noneCfg := NewConfig()
	noneCfg.Remote = "box:unmodified"
	noneCfg.Profile = "none"
	noneCfg.ApplyMeasuredProfile()
	if noneCfg.Connections != defaultConfig.Connections || noneCfg.Args != defaultConfig.Args {
		t.Fatalf("profile=none should not mutate config: got %+v", noneCfg)
	}
}
