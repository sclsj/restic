package archiver

import (
	"hash/crc32"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The source volume, event streams and native comparison keep their original full scale.
// Assign each quiet subtree as a unit. Active directories are structural ancestors in all
// partitions, with their file and symlink children assigned by relative path. Never hash a
// runner-specific root. Apply the same partition to both views, seed, control and trials.
func matrixSelection(t *testing.T) SelectByNameFunc {
	t.Helper()
	_, part, split := strings.Cut(os.Getenv("STRATEGIES"), "-part")
	if !split {
		return func(string) bool { return true }
	}
	if !strings.HasPrefix(os.Getenv("SCENARIO"), "volume-") || (part != "0" && part != "1" && part != "2") {
		t.Fatal("invalid volume partition")
	}
	src, err := filepath.Abs("src")
	workloadOK(t, err)
	return func(path string) bool {
		if path == src {
			return true
		}
		rel, ok := strings.CutPrefix(path, src+"/")
		if !ok {
			panic("unexpected matrix path")
		}
		return volumePart(rel, int(part[0]-'0'))
	}
}

func volumePart(rel string, part int) bool {
	key := rel
	if pos := strings.Index("/"+rel, "/q"); pos >= 0 {
		if end := strings.IndexByte(rel[pos:], '/'); end >= 0 {
			key = rel[:pos+end]
		}
	} else if leaf := filepath.Base(rel); len(leaf) == 8 && leaf[0] == 'd' {
		if _, err := strconv.Atoi(leaf[1:]); err == nil {
			return true
		}
	}
	return int(crc32.ChecksumIEEE([]byte(key))%3) == part
}

func TestVolumeParts(t *testing.T) {
	for _, path := range []string{"keep-000001", "d0000001/q11", "q6/cold00000/f000001", "d0000001/d0000003/grew-123456", "d0000001/sym7"} {
		hits := 0
		for i := 0; i < 3; i++ {
			if volumePart(path, i) {
				hits++
			}
		}
		if hits != 1 {
			t.Fatal("partition overlap or gap", path)
		}
	}
	for _, part := range []int{0, 1, 2} {
		if !volumePart("d0000001/d0000002", part) {
			t.Fatal("lost an ancestor")
		}
		for _, p := range []string{"q10", "d0000001/d0000002/q345"} {
			if volumePart(p, part) != volumePart(p+"/cold00012/cold00203/f000001", part) {
				t.Fatal("split quiet subtree", p)
			}
		}
	}
}
