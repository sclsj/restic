//go:build darwin

package archiver

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Independent oracle for the real four-mode CLI fixture. Walk in tree order,
// retaining only one path down the tree. Reconstruct old and edited bytes
// from the generation rule, never from another backup or the live source.
func TestPublishedIncrementalScale(t *testing.T) {
	if os.Getenv("RESTIC_EPHEMERAL_MAC") != "1" {
		t.Skip("hosted macOS scale fixture")
	}
	n, err := strconv.Atoi(os.Getenv("SCALE_FILES"))
	workloadOK(t, err)
	if n != 100000 && n != 500000 && n != 10000000 {
		t.Fatal("unexpected fixture size")
	}
	shared := os.Getenv("SCALE_SHARED") == "1"
	repo, _ := repository.TestOpenLocal(t, "repo")
	defer repo.Close()
	workloadOK(t, repo.LoadIndex(t.Context(), restic.NoopTerminalCounterFactory))
	snapshotID, err := restic.ParseID(os.Getenv("SCALE_SNAPSHOT"))
	workloadOK(t, err)
	sn, err := data.LoadSnapshot(t.Context(), repo, snapshotID)
	workloadOK(t, err)
	if sn.Parent == nil || sn.Tree == nil {
		t.Fatal("missing tree or parent")
	}
	old := func(k int) restic.ID {
		if shared {
			k = k/10000*10000 + k%100
		}
		return restic.Hash([]byte("old-" + strconv.Itoa(k)))
	}
	next := func(k int) restic.ID { return restic.Hash([]byte("new-" + strconv.Itoa(k))) }
	seen, changes := 0, 0
	var walk func(restic.ID, int, int)
	walk = func(id restic.ID, depth, base int) {
		tree, err := data.LoadTree(t.Context(), repo, id)
		workloadOK(t, err)
		j := 0
		for it := range tree {
			workloadOK(t, it.Error)
			node := it.Node
			if node == nil || node.Error != "" {
				t.Fatal("incomplete node")
			}
			if depth < 3 {
				var name string
				child := base
				switch depth {
				case 0:
					name = "src"
				case 1:
					name = fmt.Sprintf("g%04d", j)
					child = j * 10000
				case 2:
					name = fmt.Sprintf("d%02d", j)
					child += j * 100
				}
				if node.Type != data.NodeTypeDir || node.Name != name || node.Subtree == nil {
					t.Fatalf("expected directory %q, got %q", name, node.Name)
				}
				walk(*node.Subtree, depth+1, child)
				j++
				continue
			}
			k := base + j
			name := fmt.Sprintf("f%02d", j)
			first := old(k)
			buf := first[:]
			mode := os.FileMode(0644)
			var attr []byte
			if k%10000 < 500 || k%10000 < 5500 && j < 10 {
				changes++
				v := next(k)
				switch j % 10 {
				case 0:
					buf[15] ^= 255
				case 1:
					buf = append(buf, v[:]...)
				case 2:
					buf = buf[:7]
				case 3:
					name += "-renamed"
				case 4:
					name += "-added"
					buf = v[:]
				case 5:
					buf = v[:]
				case 6:
					mode = 0640
				case 7:
					clear(buf)
				case 8:
					x, y := old(k-7), next(k-7)
					buf = append(x[:], y[:]...)
				case 9:
					attr = v[:]
				}
			}
			if node.Name != name || node.Type != data.NodeTypeFile || node.Mode.Perm() != mode || node.Size != uint64(len(buf)) ||
				len(node.Content) != 1 || node.Content[0] != restic.Hash(buf) || !bytes.Equal(node.GetExtendedAttribute("com.example.restic.fixture"), attr) {
				t.Fatalf("unexpected file #%d, want %q mode=%o len=%d, got %+v", k, name, mode, len(buf), node)
			}
			seen++
			j++
		}
		if j != []int{1, n / 10000, 100, 100}[depth] {
			t.Fatalf("unexpected fanout %d at depth %d", j, depth)
		}
	}
	walk(*sn.Tree, 0, 0)
	if seen != n || changes != n/10 {
		t.Fatalf("verified %d entries, %d changes", seen, changes)
	}
	t.Logf("ORACLE files=%d changed=%d tree=%s", seen, changes, sn.Tree.String())
}
