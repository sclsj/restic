package fsevents

import "testing"

func TestNestedMountCoverageFailsClosed(t *testing.T) {
	for _,tc:=range []struct{target,mount string;same,unsafe bool}{
		{"/Users/alice","/Users/alice/external",false,true},
		{"/Users/alice","/System/Volumes/Data/Users/alice/external",false,true},
		{"/System/Volumes/Data/Users/alice","/users/ALICE/external",false,true},
		{"/Users/alice","/Users/alice",false,true},
		{"/Users/alice","/Users/alice/external",true,false},
		{"/Users/alice","/Users/alice-other",false,false},
		{"/Users/alice","/",false,false},
		{"/","/Volumes/external",false,true},
	} {
		err:=rejectNestedMounts(tc.target,[]mountCoverage{{path:tc.mount,sameDevice:tc.same}})
		if (err!=nil)!=tc.unsafe {t.Fatalf("%+v: %v",tc,err)}
	}
}
