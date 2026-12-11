//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows

package lockfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExclusiveLockSurvivesRelease(t *testing.T) {
	path:=filepath.Join(t.TempDir(),"state.lock")
	a,err:=Acquire(path)
	if err!=nil {t.Fatal(err)}
	defer a.Close()
	if b,err:=Acquire(path);err==nil {b.Close();t.Fatal("second owner acquired lock")}
	if err:=a.Close();err!=nil {t.Fatal(err)}
	if _,err:=os.Stat(path);err!=nil {t.Fatal(err)}
	b,err:=Acquire(path)
	if err!=nil {t.Fatal(err)}
	defer b.Close()
}
