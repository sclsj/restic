package main

import (
	"github.com/restic/restic/internal/global"
	"testing"
)

func TestAPFSAuditDoesNotNeedPassword(t *testing.T) {
	if needsPassword("apfs-audit") {
		t.Fatal("offline audit must not resolve secrets")
	}
	root := newRootCommand(&global.Options{})
	cmd, _, err := root.Find([]string{"apfs-audit"})
	if err != nil || cmd.Name() != "apfs-audit" || cmd.Flags().Lookup("max-examples").DefValue != "0" {
		t.Fatal("missing safe audit defaults")
	}
}
