package apfs

import (
	"fmt"
	"time"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/restic/restic/internal/fs"
)

func TestGenerationVeto(t *testing.T) {
	const inode = 1<<40 | 31
	base := snapshotFile{deviceID: 72, archiveDeviceID: 54, live: generationSample{54, inode, 8}, frozen: generationSample{72, inode, 8}}
	if base.VetoParentReuse(inode) {
		t.Fatal("veto on a verified pair")
	}
	if !base.VetoParentReuse(0) || !base.VetoParentReuse(inode+1) {
		t.Fatal("accepted a different opened file")
	}
	for name, change := range map[string]func(*snapshotFile){
		"no live sample":       func(f *snapshotFile) { f.live = generationSample{} },
		"no snapshot sample":   func(f *snapshotFile) { f.frozen = generationSample{} },
		"live mapped":          func(f *snapshotFile) { f.live.generation = 0 },
		"both invalid":         func(f *snapshotFile) { f.live.generation = 0; f.frozen.generation = 0 },
		"unmapped":             func(f *snapshotFile) { f.live.generation++ },
		"live replacement":     func(f *snapshotFile) { f.live.inode++ },
		"snapshot replacement": func(f *snapshotFile) { f.frozen.inode++ },
		"live mount":           func(f *snapshotFile) { f.live.device++ },
		"snapshot mount":       func(f *snapshotFile) { f.frozen.device++ },
		"same mount":           func(f *snapshotFile) { f.archiveDeviceID = f.deviceID; f.live.device = f.deviceID },
	} {
		t.Run(name, func(t *testing.T) {
			v := base
			change(&v)
			if !v.VetoParentReuse(inode) {
				t.Fatal("unsafe metadata reuse")
			}
		})
	}
}

func TestSnapshotNoFollowBoundaries(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	live, mount := filepath.Join(root, "live"), filepath.Join(root, "mount")
	for _, dir := range []string{live, mount, filepath.Join(mount, "internal")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(live, "file"), []byte("LIVE"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mount, "internal", "file"), []byte("FROZEN"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"escape": live, "inside": "internal"} {
		if err := os.Symlink(target, filepath.Join(mount, name)); err != nil {
			t.Fatal(err)
		}
	}
	var st syscall.Stat_t
	if err := syscall.Stat(root, &st); err != nil {
		t.Fatal(err)
	}
	h := &SnapshotHandle{VolumePath: live, MountPoint: mount, deviceID: uint64(st.Dev), sourceDeviceID: uint64(st.Dev)}
	s := NewSnapshotFS(fs.NewLocal(), h)
	bad := filepath.Join(live, "escape", "file")
	if f, e := s.OpenFile(bad, fs.O_NOFOLLOW, true); e == nil {
		_ = f.Close()
		t.Fatal("escaped snapshot during metadata open")
	}
	if _, e := s.MetadataPath(bad); e == nil {
		t.Fatal("escaped snapshot during filtering")
	}
	if _, e := s.Lstat(bad); e == nil {
		t.Fatal("escaped snapshot during scan")
	}
	if fi, e := s.Lstat(filepath.Join(live, "escape")); e != nil || fi.Mode&os.ModeSymlink == 0 {
		t.Fatalf("did not preserve final symlink: %v", e)
	}
	if fi, e := s.Lstat(filepath.Join(live, "inside", "file")); e != nil || fi.Size != 6 {
		t.Fatalf("in-tree alias resolution failed: %v", e)
	}
	if got := sampleGeneration(filepath.Join(mount, "escape", "file")); got != (generationSample{}) {
		t.Fatal("kernel shortcut crossed an intermediate symlink")
	}
	if got := sampleGeneration(filepath.Join(live, "file") + "\x00extra"); got != (generationSample{}) {
		t.Fatal("NUL truncation")
	}
}

func TestFilterMetadataLookupParity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil { t.Fatal(err) }
	live, frozen := filepath.Join(root, "live"), filepath.Join(root, "frozen")
	for _, p := range []string{live, frozen} {
		if err := os.Mkdir(p, 0700); err != nil { t.Fatal(err) }
	}
	var st syscall.Stat_t
	if err := syscall.Stat(root, &st); err != nil { t.Fatal(err) }
	h := &SnapshotHandle{VolumePath: live, MountPoint: frozen, deviceID: uint64(st.Dev), sourceDeviceID: uint64(st.Dev)}
	source := NewSnapshotFS(fs.NewLocal(), h)
	old := func(name string) (string,error) {
		p,err:=source.resolveChecked(name,true,nil,false)
		if err!=nil{return "",err}
		fi,err:=source.FS.Lstat(p)
		if err!=nil{return "",err}
		if fi.DeviceID!=source.Handle.deviceID {return "",fmt.Errorf("apfs: metadata outside snapshot")}
		return p,nil
	}
	for _, width := range []int{100,10000} {
		var paths []string
		for i:=0;i<10000;i++ {
			dir:=fmt.Sprintf("w%d/d%d",width,i/width)
			if i%width==0 {
				for _, p:=range []string{live,frozen} {if err:=os.MkdirAll(filepath.Join(p,dir),0700);err!=nil{t.Fatal(err)}}
			}
			name:=filepath.Join(dir,fmt.Sprintf("file-%06d",i))
			for _,p:=range []string{live,frozen} {if err:=os.WriteFile(filepath.Join(p,name),[]byte("x"),0600);err!=nil{t.Fatal(err)}}
			paths=append(paths,filepath.Join(live,name))
		}
		// Validate all resolved names before timing; same-volume synthetic fixture
		// exercises the path-resolution cost without changing any backup decision.
		for _,p:=range paths{
			a,e:=old(p);b,f:=source.MetadataPath(p)
			if e!=nil||f!=nil||a!=b {t.Fatalf("lookup parity failed %q: %s %v != %s %v",p,a,e,b,f)}
		}
		for round:=0;round<4;round++ {
			order:=[]struct{name string;fn func(string)(string,error)}{{"baseline",old},{"candidate",source.MetadataPath}}
			if round%2==1 {order[0],order[1]=order[1],order[0]}
			for _,mode:=range order {
				start:=time.Now()
				for _,p:=range paths{if _,err:=mode.fn(p);err!=nil{t.Fatal(err)}}
				fmt.Printf("FILTER_LOOKUP width=%d round=%d mode=%s paths=%d ms=%.3f\n",width,round,mode.name,len(paths),float64(time.Since(start))/1e6)
			}
		}
	}
}
