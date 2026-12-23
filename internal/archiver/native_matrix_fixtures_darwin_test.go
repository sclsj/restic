//go:build darwin && arm64 && cgo

package archiver

import (
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

// Reuse the measured growth bins and seed stream for each independent phase.
func TestNativeGrowthStep(t *testing.T) {
	nativeCIOnly(t)
	phase := os.Getenv("NATIVE_PHASE")
	sparse := os.Getenv("NATIVE_GROWTH") == "long"
	bins := []growthBin{{"mid", 2, 1449084259, 1449136083, 1055924224}}
	if sparse {
		bins = []growthBin{{"mid", 6, 2557871148, 2645225694, 674516992}, {"large", 4, 36978475008, 37704577024, 23863230464}}
	}
	rng := rand.New(rand.NewSource(211))
	buf := make([]byte, workloadMiB)
	var files []growthFile
	for _, bin := range bins {
		files = append(files, bin.files(t)...)
	}
	if phase == "initial" {
		workloadOK(t, os.Mkdir("src", 0700))
	}
	write := func(stage, path string, off, length int64) {
		// Consume prior random bytes without overwriting the frozen parent.
		if stage != phase {
			if stage == "initial" || stage == "extend" && phase == "rewrite-grow" {
				_, err := io.CopyBuffer(io.Discard, io.LimitReader(rng, length), buf)
				workloadOK(t, err)
			}
			return
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
		workloadOK(t, err)
		_, err = f.Seek(off, io.SeekStart)
		workloadOK(t, err)
		count, err := io.CopyBuffer(f, io.LimitReader(rng, length), buf)
		workloadOK(t, err)
		if count != length {
			t.Fatal("short growth write")
		}
		workloadOK(t, f.Close())
	}
	for _, f := range files {
		if sparse {
			for _, off := range []int64{0, f.before / 2, f.before - 4*workloadMiB} {
				write("initial", f.path, off, 4*workloadMiB)
			}
		} else {
			write("initial", f.path, 0, f.before)
		}
	}
	for _, f := range files {
		if sparse {
			write("extend", f.path, f.before, workloadMiB)
			write("extend", f.path, f.after-11*workloadMiB, 11*workloadMiB)
		} else {
			write("extend", f.path, f.before, f.after-f.before)
		}
	}
	for _, f := range files {
		write("rewrite-grow", f.path, 4095, 2)
		write("rewrite-grow", f.path, f.before/2+1, 4096)
		write("rewrite-grow", f.path, f.before-1, 1)
		s, err := os.Stat(f.path)
		workloadOK(t, err)
		want := f.after
		if phase == "initial" {
			want = f.before
		}
		if s.Size() != want {
			t.Fatal("incorrect endpoint")
		}
	}
}

func TestNativeSparseStep(t *testing.T) {
	nativeCIOnly(t)
	const size int64 = 32 << 30
	for i := range 64 {
		p := fmt.Sprintf("src/vm%02d/disk", i)
		if os.Getenv("NATIVE_PHASE") == "initial" {
			workloadOK(t, os.MkdirAll(filepath.Dir(p), 0700))
			workloadOK(t, os.WriteFile(p, nil, 0600))
			workloadOK(t, os.Truncate(p, size))
			if i != 0 {
				workloadWrite(t, p, 0, []byte{byte(i)})
				workloadWrite(t, p, (4<<30)-1, []byte{byte(i), 12, 34})
				workloadWrite(t, p, 16<<30, bytes.Repeat([]byte{byte(i)}, 128<<10))
				workloadWrite(t, p, size-1, []byte{79})
			}
		} else if i%8 == 1 {
			if i%16 == 1 {
				workloadPunch(t, p, 16<<30, 128<<10)
			} else {
				workloadOK(t, os.Truncate(p, 8<<30))
				workloadOK(t, os.Truncate(p, size))
			}
			workloadWrite(t, p, (24<<30)+4095, []byte{0xad, 0xfe})
		}
	}
}
