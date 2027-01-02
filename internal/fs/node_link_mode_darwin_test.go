//go:build darwin && cgo

package fs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/data"
)

func TestDarwinLinkModeNoFollow(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{"target", "missing"} {
		link := filepath.Join(root, dest+"-link")
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		n := &data.Node{Type: data.NodeTypeSymlink}
		if err := nodeFillGenericAttributes(n, link, nil); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []os.FileMode{0711, 0755, 0700, 0700} {
			n.Mode = os.ModeSymlink | mode
			if err := nodeRestoreFinalAttributes(n, link); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Lstat(link)
			if err != nil || fi.Mode() != n.Mode {
				t.Fatalf("link %s want %v, got %v, error %v", link, n.Mode, fi, err)
			}
			if got, err := os.Readlink(link); err != nil || got != dest {
				t.Fatalf("link changed: %q %v", got, err)
			}
		}
		if err := nodeRestoreFinalAttributes(n, target); err == nil {
			t.Fatal("accepted a regular file as a symlink")
		}
		if fi, err := os.Lstat(target); err != nil || fi.Mode() != 0600 {
			t.Fatalf("target changed: %v %v", fi, err)
		}
	}
}
