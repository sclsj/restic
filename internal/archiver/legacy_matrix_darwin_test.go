package archiver

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// Validate the selected subtree, not the Data mount root, whose metadata
// may change between CLI snapshots. Recreate every small file independently
// from its ordinal. Stream dense files at the actual stored blob boundaries.
func TestLegacyMatrixOracle(t *testing.T) {
	if os.Getenv("RESTIC_EPHEMERAL_MAC") != "1" {
		t.Skip("disposable hosted Mac only")
	}
	ctx := t.Context()
	s := os.Getenv("MATRIX_STAGE")
	n, err := strconv.Atoi(os.Getenv("MATRIX_N"))
	workloadOK(t, err)
	size, err := strconv.ParseUint(os.Getenv("MATRIX_SIZE"), 10, 64)
	workloadOK(t, err)
	src := os.Getenv("MATRIX_SRC")
	if n <= 0 || n%10000 != 0 || !strings.HasPrefix(src, "/System/Volumes/Data/restic-matrix-") {
		t.Fatal("bad fixture")
	}
	r, _ := repository.TestOpenLocal(t, "repo")
	defer r.Close()
	workloadOK(t, r.LoadIndex(ctx, restic.NoopTerminalCounterFactory))
	id, err := restic.ParseID(os.Getenv("MATRIX_ID"))
	workloadOK(t, err)
	sn, err := data.LoadSnapshot(ctx, r, id)
	workloadOK(t, err)
	if sn.Tree == nil {
		t.Fatal("missing root")
	}
	tree := *sn.Tree
	for _, part := range strings.Split(strings.TrimPrefix(src, "/"), "/") {
		dir, err := data.LoadTree(ctx, r, tree)
		workloadOK(t, err)
		count := 0
		for x := range dir {
			workloadOK(t, x.Error)
			d := x.Node
			if d == nil || d.Error != "" || d.Name != part || d.Type != data.NodeTypeDir || d.Subtree == nil {
				t.Fatalf("unexpected ancestor, wanted %q", part)
			}
			tree = *d.Subtree
			count++
		}
		if count != 1 {
			t.Fatal("selection escaped fixture or missing path", part, count)
		}
	}
	fmt.Println("FIXTURE_TREE", tree.String())
	if strings.Contains(","+os.Getenv("MATRIX_VERIFIED")+",", ","+tree.String()+",") {
		fmt.Println("MATCHED_VERIFIED_TREE")
		return
	}
	buf := make([]byte, 8<<20)
	seen, changed := 0, 0
	var walk func(restic.ID, int, int)
	walk = func(id restic.ID, depth, base int) {
		dir, err := data.LoadTree(ctx, r, id)
		workloadOK(t, err)
		j := 0
		for x := range dir {
			workloadOK(t, x.Error)
			node := x.Node
			if node == nil || node.Error != "" {
				t.Fatal("missing node or source error")
			}
			if depth == 0 && j < 8 {
				name := fmt.Sprintf("b%d", j)
				want := size
				if s == "large" || s == "pilot" || s == "append" {
					changed++
					if s == "append" || j%2 == 1 {
						want += size / 4
					}
				}
				if node.Type != data.NodeTypeFile || node.Name != name || node.Size != want {
					t.Fatal("wrong dense file", name, node.Size, want)
				}
				f, err := os.Open(filepath.Join(src, name))
				workloadOK(t, err)
				var off uint64
				for _, blob := range node.Content {
					length, ok := r.LookupPersistedBlobSize(restic.BlobHandle{Type: restic.DataBlob, ID: blob})
					if !ok || length == 0 || length > uint(len(buf)) {
						t.Fatal("invalid dense reference")
					}
					_, err = io.ReadFull(f, buf[:length])
					workloadOK(t, err)
					if restic.Hash(buf[:length]) != blob {
						t.Fatal("wrong dense bytes", name, off)
					}
					off += uint64(length)
				}
				if _, err = f.Read(buf[:1]); err != io.EOF || off != want {
					t.Fatal("wrong dense end", name, off)
				}
				workloadOK(t, f.Close())
			} else if depth < 2 {
				name := fmt.Sprintf("g%04d", j-8)
				next := (j - 8) * 10000
				if depth == 1 {
					name = fmt.Sprintf("d%02d", j)
					next = base + 100*j
				}
				if node.Type != data.NodeTypeDir || node.Name != name || node.Subtree == nil {
					t.Fatal("directory", name, node.Name)
				}
				walk(*node.Subtree, depth+1, next)
			} else {
				k := base + j
				name := fmt.Sprintf("f%02d", j)
				old := restic.Hash([]byte("old-" + strconv.Itoa(k)))
				fresh := restic.Hash([]byte("new-" + strconv.Itoa(k)))
				b := old[:]
				perm := os.FileMode(0644)
				var attr []byte
				switch {
				case s == "minimal" && k%10000 == 0:
					b = fresh[:]
					changed++
				case s == "metadata" && j < 25:
					if j%2 == 0 {
						perm = 0600
					} else {
						attr = fresh[:]
					}
					changed++
				case (s == "mixed" || s == "pilot") && (k%10000 < 2000 || j < 25):
					changed++
					switch j % 5 {
					case 0:
						b = fresh[:]
					case 1:
						b = append(b, fresh[:]...)
					case 2:
						name += "-moved"
					case 3:
						name += "-added"
						b = fresh[:]
					case 4:
						b = b[:7]
					}
				}
				if node.Type != data.NodeTypeFile || node.Name != name || node.Size != uint64(len(b)) || node.Mode.Perm() != perm || !bytes.Equal(node.GetExtendedAttribute("com.example.matrix"), attr) || len(node.Content) != 1 || node.Content[0] != restic.Hash(b) {
					t.Fatal("small file mismatch", k, name, node.Name, node.Mode, node.Size)
				}
				seen++
			}
			j++
		}
		if j != []int{8 + n/10000, 100, 100}[depth] {
			t.Fatal("wrong fanout", depth, base, j)
		}
	}
	walk(tree, 0, 0)
	if seen != n {
		t.Fatal("wrong file count", seen)
	}
	fmt.Printf("ORACLE_OK small=%d dense=8 changed=%d\n", seen, changed)
}
