package fsevents

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// Enumerate the Boolean product, not just one-invalid-field cases. This is a
// bounded executable model of the real production publication decision.
func TestPublicationExhaustiveSafety(t *testing.T) {
	for mask:=0;mask<1<<12;mask++ {
		bit:=func(i uint)bool{return mask&(1<<i)!=0}
		p:=Publication{
			Published:bit(0),SourceComplete:bit(1),WorkersComplete:bit(2),
			DryRun:bit(3),CoverageVerified:bit(4),
			Plan:ResolveResult{Mode:ModeLiveDaemon,UsedDaemon:bit(8)},
		}
		if bit(5){p.SnapshotID="snapshot"}
		if bit(6){p.Selection="selection"}
		if bit(7){p.Plan.VolumeUUID="volume";p.Plan.NextCursor=100}
		if bit(9){p.Plan.ShouldCommitID=100}
		if bit(10){p.Plan.ShouldCommitID=101}
		failPersist:=bit(11)
		// Independent oracle: the abstract action is permitted exactly when
		// each required observation holds and no dry-run flag is present.
		required:=0b11110111
		allow:=mask&required==required && !bit(3)
		persisted,pruned:=false,false
		err:=PublishBaseline(context.Background(),p,func(c CursorState)error{
			if !allow {t.Fatalf("mask=%012b: unauthorized certificate",mask)}
			if c.EventID!=100 || c.SnapshotID!="snapshot" || c.Selection!="selection" || c.VolumeUUID!="volume" || c.BaselineVersion!=BaselineVersion || c.Incomplete {
				t.Fatalf("mask=%012b: incorrect certificate %+v",mask,c)
			}
			if failPersist{return errors.New("injected persistence failure")}
			persisted=true
			return nil
		},func(_ context.Context,id uint64)error{
			if !persisted || id!=100 || !allow {t.Fatalf("mask=%012b: pruning before durable authorization",mask)}
			pruned=true
			return nil
		})
		if persisted!=(allow&&!failPersist) || pruned!=(allow&&!failPersist&&bit(8)&&bit(9)&&!bit(10)) || (err!=nil)!=(allow&&failPersist){
			t.Fatalf("mask=%012b: unexpected outcome persist=%v prune=%v err=%v",mask,persisted,pruned,err)
		}
	}
}

func TestPublicationFailureAtDaemonIsRecoverable(t *testing.T) {
	p:=Publication{Published:true,SourceComplete:true,WorkersComplete:true,CoverageVerified:true,SnapshotID:"snapshot",Selection:"selection",
		Plan:ResolveResult{NextCursor:10,VolumeUUID:"volume",UsedDaemon:true,ShouldCommitID:10}}
	var cert CursorState
	err:=PublishBaseline(t.Context(),p,func(c CursorState)error{cert=c;return nil},func(context.Context,uint64)error{return fmt.Errorf("lost daemon acknowledgement")})
	if err==nil || cert.EventID!=10 || cert.SnapshotID!="snapshot" {t.Fatal("daemon error invalidated the already persisted certificate")}
}
