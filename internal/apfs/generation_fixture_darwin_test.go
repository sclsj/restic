//go:build darwin

package apfs

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"golang.org/x/sys/unix"
)

type generationCase struct {
	name string
	before,after []byte
	dirty bool
}
type generationFixtures struct{
	dir string
	cases []generationCase
	mapped []byte
	mappedFile *os.File
}
func prepareGenerationFixtures(t *testing.T,root string)*generationFixtures{
	t.Helper()
	g:=&generationFixtures{dir:filepath.Join(root,"generation-cases")}
	if err:=os.Mkdir(g.dir,0700);err!=nil{t.Fatal(err)}
	old:=bytes.Repeat([]byte{0x41},4096)
	edit:=append([]byte(nil),old...);edit[123]=0x42
	for _,name:=range []string{"unchanged","write","truncate-regrow","replace","mmap-held","mmap-closed","hardlink","metadata","clone-base"}{
		if err:=os.WriteFile(filepath.Join(g.dir,name),old,0600);err!=nil{t.Fatal(err)}
		after:=old;dirty:=false
		switch name{
		case "write","truncate-regrow","replace","mmap-held","mmap-closed","hardlink":after=edit;dirty=true
		case "metadata":dirty=true
		}
		g.cases=append(g.cases,generationCase{name,old,after,dirty})
	}
	if err:=os.Link(filepath.Join(g.dir,"hardlink"),filepath.Join(g.dir,"hardlink-alias"));err!=nil{t.Fatal(err)}
	g.cases=append(g.cases,generationCase{"hardlink-alias",old,edit,true})
	if out,err:=exec.Command("/bin/cp","-c",filepath.Join(g.dir,"clone-base"),filepath.Join(g.dir,"clone")).CombinedOutput();err!=nil{
		t.Logf("generation diagnostic clone unavailable: %v %s",err,out)
	}else{g.cases=append(g.cases,generationCase{"clone",old,edit,true})}
	// Keep a shared writable mapping open across both snapshot creations.
	// The test records whatever generation semantics the OS exposes, never
	// treats equality as permission to skip a read.
	f,err:=os.OpenFile(filepath.Join(g.dir,"mmap-held"),os.O_RDWR,0)
	if err!=nil{t.Fatal(err)}
	g.mappedFile=f
	g.mapped,err=unix.Mmap(int(f.Fd()),0,len(old),unix.PROT_READ|unix.PROT_WRITE,unix.MAP_SHARED)
	if err!=nil{f.Close();t.Fatal(err)}
	t.Cleanup(func(){g.close(t)})
	return g
}
func (g *generationFixtures) close(t *testing.T){
	if g.mapped!=nil{if err:=unix.Munmap(g.mapped);err!=nil{t.Error(err)};g.mapped=nil}
	if g.mappedFile!=nil{if err:=g.mappedFile.Close();err!=nil{t.Error(err)};g.mappedFile=nil}
}
func (g *generationFixtures) mutate(t *testing.T){
	t.Helper()
	for _,c:=range g.cases{
		p:=filepath.Join(g.dir,c.name)
		switch c.name{
		case "write","clone","hardlink-alias":
			f,err:=os.OpenFile(p,os.O_RDWR,0);if err!=nil{t.Fatal(err)}
			_,err=f.WriteAt(c.after[123:124],123)
			if err!=nil{f.Close();t.Fatal(err)}
			if err:=f.Close();err!=nil{t.Fatal(err)}
		case "truncate-regrow":
			if err:=os.Truncate(p,0);err!=nil{t.Fatal(err)}
			if err:=os.WriteFile(p,c.after,0600);err!=nil{t.Fatal(err)}
		case "replace":
			st,err:=os.Stat(p);if err!=nil{t.Fatal(err)}
			tmp:=p+".new"
			if err:=os.WriteFile(tmp,c.after,0600);err!=nil{t.Fatal(err)}
			if err:=os.Chtimes(tmp,st.ModTime(),st.ModTime());err!=nil{t.Fatal(err)}
			if err:=os.Rename(tmp,p);err!=nil{t.Fatal(err)}
		case "mmap-held":
			g.mapped[123]=c.after[123]
			if err:=unix.Msync(g.mapped,unix.MS_SYNC);err!=nil{t.Fatal(err)}
		case "mmap-closed":
			f,err:=os.OpenFile(p,os.O_RDWR,0);if err!=nil{t.Fatal(err)}
			b,err:=unix.Mmap(int(f.Fd()),0,len(c.before),unix.PROT_READ|unix.PROT_WRITE,unix.MAP_SHARED)
			if err!=nil{f.Close();t.Fatal(err)}
			b[123]=c.after[123]
			syncErr:=unix.Msync(b,unix.MS_SYNC)
			unmapErr:=unix.Munmap(b)
			closeErr:=f.Close()
			if syncErr!=nil||unmapErr!=nil||closeErr!=nil{t.Fatalf("mmap sync/unmap/close: %v %v %v",syncErr,unmapErr,closeErr)}
		case "metadata":
			if out,err:=exec.Command("/usr/bin/xattr","-w","com.restic.generation-test","changed",p).CombinedOutput();err!=nil{t.Fatalf("xattr: %v %s",err,out)}
		}
	}
}
func (g *generationFixtures) inspect(t *testing.T,old,new *SnapshotFS,idx *fsevents.DirtyPathIndex){
	t.Helper()
	read:=func(s *SnapshotFS,p string)([]byte,uint64){
		f,err:=s.OpenFile(p,fs.O_NOFOLLOW,false)
		if err!=nil{t.Fatal(err)}
		defer f.Close()
		fi,err:=f.Stat();if err!=nil{t.Fatal(err)}
		raw,err:=io.ReadAll(f);if err!=nil{t.Fatal(err)}
		return raw,fi.Inode
	}
	for _,c:=range g.cases{
		p:=filepath.Join(g.dir,c.name)
		a,ai:=read(old,p);b,bi:=read(new,p)
		if !bytes.Equal(a,c.before)||!bytes.Equal(b,c.after){t.Fatalf("snapshot fixture contents mismatch: %s",c.name)}
		ag,_:=snapshotGenerationProbe(old,p);bg,_:=snapshotGenerationProbe(new,p)
		t.Logf("generation case %s: inode %d -> %d; generation %d -> %d; bytes_changed=%t; dirty=%t",c.name,ai,bi,ag,bg,!bytes.Equal(a,b),!idx.ShouldSkipDir(p))
		if c.dirty&&idx.ShouldSkipDir(p){t.Fatalf("exact comparator missed %s",c.name)}
		if !c.dirty&&!bytes.Equal(a,b){t.Fatalf("unexpected data mutation %s",c.name)}
		if !bytes.Equal(a,b)&&ai==bi&&ag!=0&&ag==bg{t.Logf("GENERATION UNSAFE FOR SKIP: %s has changed bytes with equal nonzero generation and inode",c.name)}
	}
}
