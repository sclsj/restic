//go:build darwin && arm64 && cgo

package apfs

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Extend the existing, manually dispatched APFS source-loss matrix.
// No runner or current directory is inferred from a user's local checkout.
func TestPersistentSnapshotMutationInventory(t *testing.T) {
	if os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" ||
		os.Getenv("GITHUB_REPOSITORY") != "sclsj/restic" ||
		os.Getenv("GITHUB_REF") != "refs/heads/test/apfs-replication-coverage-20261227" ||
		os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" ||
		os.Getenv("GITHUB_WORKFLOW") != "APFS source loss and retention" {
		t.Skip("only run on this experiment's disposable CI jobs")
	}
	root := os.Getenv("GITHUB_WORKSPACE")
	if !filepath.IsAbs(root) || os.Geteuid() == 0 {
		t.Fatal("unexpected runner identity or checkout")
	}
	cmd := exec.Command("python3", "-B", "-u", "packaging/macos/replication/inventory.py")
	cmd.Dir = root
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}
