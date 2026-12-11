package fsevents

import (
	"fmt"
	"path/filepath"
	"strings"
)

// topologyPath folds only for conservative rejection of a potential nested
// mount. It is not used to prove that two devices are identical.
func topologyPath(p string) string {
	p=dirtyPathKey(normalizeSnapPath(p))
	prefix:=dirtyPathKey(apfsDataVolumePrefix)
	if p==prefix {return "/"}
	if strings.HasPrefix(p,prefix+"/") {return strings.TrimPrefix(p,prefix)}
	return p
}

type mountCoverage struct {
	path string
	sameDevice bool
}

func rejectNestedMounts(target string,mounts []mountCoverage) error {
	if !filepath.IsAbs(target) {return fmt.Errorf("nonabsolute target %q",target)}
	t:=topologyPath(target)
	for _,m:=range mounts {
		if m.sameDevice {continue}
		if !filepath.IsAbs(m.path) {return fmt.Errorf("unknown mount path")}
		p:=topologyPath(m.path)
		// A foreign root that equals or is beneath the target is unsafe.
		// The system volume at / is not a descendant of /Users, for example.
		if p==t || t=="/" || strings.HasPrefix(p,t+"/") {
			return fmt.Errorf("foreign filesystem %q intersects target %q",m.path,target)
		}
	}
	return nil
}
