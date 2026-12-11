package fsevents

import (
	"context"
	"fmt"
	"testing"
)

// Enumerate all combinations of parent, source, event-history and watch
// coverage evidence against the abstract authorization rule. This exercises
// the real resolver, not a parallel implementation of the optimization.
func TestResolverAuthorizationModel(t *testing.T) {
	const n=15
	for mask:=0;mask<1<<n;mask++ {
		bit:=func(i uint)bool{return mask&(1<<i)!=0}
		req:=ResolveRequest{Targets:[]string{"/Users/alice"},Selection:"selection",ParentSnapshotID:"parent",
			HasParentSnapshot:bit(0),ForceFullScan:!bit(1),SnapshotSource:true,
			SourceBoundary:150,SourceVolumeUUID:"volume",
			SavedCursor:CursorState{BaselineVersion:BaselineVersion,Selection:"selection",EventID:100,VolumeUUID:"volume",SnapshotID:"parent"}}
		if !bit(2){req.SavedCursor.BaselineVersion=0}
		if !bit(3){req.SavedCursor.SnapshotID="other"}
		if !bit(4){req.SavedCursor.Selection="other"}
		if !bit(5){req.SavedCursor.VolumeUUID="other"}
		if !bit(6){req.SavedCursor.EventID=201}
		if !bit(7){req.SourceBoundary=99}
		if !bit(8){req.SavedCursor.Incomplete=true}
		if !bit(9){req.SourceVolumeUUID="other"}
		resp:=IPCResponse{CurrentEventID:200,MinEventID:90,VolumeUUID:"volume",HistoryDone:bit(10),FullScanRequired:!bit(11),WatchPaths:[]string{"/Users/alice"}}
		if !bit(12){resp.MinEventID=101}
		if !bit(13){resp.WatchPaths=[]string{"/Users/bob"}}
		if !bit(14){resp.CurrentEventID=199}
		plan:=ResolveIncrementalPlan(context.Background(),req,ResolverDeps{
			GetCurrentEventID:func()uint64{return 200},
			GetVolumeUUID:func(string)(string,error){return "volume",nil},
			QueryDaemon:func(context.Context,uint64,string)(*IPCResponse,error){return &resp,nil},
			ReplayFromDisk:func(context.Context,[]string,uint64,string)(*IPCResponse,error){return nil,fmt.Errorf("unavailable")},
		})
		allowed:=mask==(1<<n)-1
		if (plan.DirtyIndex!=nil)!=allowed {t.Fatalf("mask=%015b: unexpected reuse decision: %+v",mask,plan)}
		ClampCursorForAPFSSnapshot(&plan,req.SourceBoundary,true)
		if plan.NextCursor>req.SourceBoundary || plan.ShouldCommitID>req.SourceBoundary {t.Fatalf("mask=%015b: cursor exceeds source boundary",mask)}
		if !allowed && plan.ShouldCommitID!=0 {t.Fatalf("mask=%015b: rejected baseline authorized pruning",mask)}
	}
}
