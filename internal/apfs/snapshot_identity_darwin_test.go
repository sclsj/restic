//go:build darwin

package apfs

import "testing"

func TestPersistentSnapshotIdentity(t *testing.T) {
	const id = "AABBCCDD-1234-4567-89AB-0123456789AB"
	const raw = `{"Snapshots":[{"SnapshotName":"same-name","SnapshotUUID":"AABBCCDD-1234-4567-89AB-0123456789AB","SnapshotXID":12}]}`
	ids,err:=parseSnapshotUUIDs([]byte(raw))
	if err!=nil {t.Fatal(err)}
	if err:=verifyPersistentSnapshot(ids,"same-name",id);err!=nil {t.Fatal(err)}
	for _,wrong:=range []string{"","00000000-0000-0000-0000-000000000000","BBBBCCCC-1234-4567-89AB-0123456789AB"} {
		if err:=verifyPersistentSnapshot(ids,"same-name",wrong);err==nil {t.Fatal("unverified snapshot accepted")}
	}
	for _,bad:=range []string{`{}`,`{"Snapshots":null}`,`{"Snapshots":[{"SnapshotName":"a","SnapshotUUID":"wrong"}]}`,`{"Snapshots":[{"SnapshotName":"a","SnapshotUUID":"AABBCCDD-1234-4567-89AB-0123456789AB"},{"SnapshotName":"b","SnapshotUUID":"AABBCCDD-1234-4567-89AB-0123456789AB"}]}`} {
		if _,err:=parseSnapshotUUIDs([]byte(bad));err==nil {t.Fatalf("invalid list accepted: %s",bad)}
	}
}
