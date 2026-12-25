package main

import (
	"errors"
	"testing"

	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/fs"
)

type countedMetadataPath struct {
	fs.FS
	calls int
	err   error
}

func (s *countedMetadataPath) MetadataPath(name string) (string, error) {
	s.calls++
	return name, s.err
}

func TestMacFiltersShareResolution(t *testing.T) {
	for _, test := range []struct {
		tm, cloud bool
		calls     int
	}{{true, true, 1}, {true, false, 1}, {false, true, 1}, {false, false, 0}} {
		s := &countedMetadataPath{FS: fs.NewLocal()}
		opts := BackupOptions{ExcludeTMExcluded: test.tm, ExcludeCloudFiles: test.cloud}
		selectName := archiver.CombineRejectByNames(appendMacFilters(nil, opts, s, nil))
		if !selectName(t.TempDir()) || s.calls != test.calls {
			t.Fatalf("unexpected selection or lookups for %+v: %d", test, s.calls)
		}
		s.err = errors.New("cannot identify snapshot")
		if !selectName("/private/var/vm/test") {
			t.Fatal("silently excluded failed lookup")
		}
	}
}
