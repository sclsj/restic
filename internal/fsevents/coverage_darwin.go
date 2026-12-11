//go:build darwin

package fsevents

import (
	"fmt"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// ValidateSourceCoverage rejects targets spanning different mounted
// filesystems. This is a conservative snapshot of mount topology, not proof
// of future topology: mount/unmount events separately invalidate history.
func ValidateSourceCoverage(targets []string) error {
	if len(targets)==0 {return fmt.Errorf("no targets")}
	n,err:=syscall.Getfsstat(nil,unix.MNT_NOWAIT)
	if err!=nil||n<=0 {return fmt.Errorf("cannot enumerate mounts: %v",err)}
	buf:=make([]syscall.Statfs_t,n+64)
	n,err=syscall.Getfsstat(buf,unix.MNT_NOWAIT)
	if err!=nil||n<=0||n>=len(buf) {return fmt.Errorf("unstable mount table: %v",err)}
	for _,target:=range targets {
		real,err:=filepath.EvalSymlinks(target)
		if err!=nil {return err}
		var source syscall.Statfs_t
		if err:=syscall.Statfs(real,&source);err!=nil {return err}
		mounts:=make([]mountCoverage,0,n)
		for _,entry:=range buf[:n] {
			b:=make([]byte,0,len(entry.Mntonname))
			for _,c:=range entry.Mntonname {if c==0 {break};b=append(b,byte(c))}
			mounts=append(mounts,mountCoverage{path:string(b),sameDevice:entry.Fsid==source.Fsid})
		}
		if err:=rejectNestedMounts(real,mounts);err!=nil {return err}
	}
	return nil
}
