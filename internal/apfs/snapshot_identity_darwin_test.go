//go:build darwin

package apfs

import (
	"strings"
	"testing"
)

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

func TestPersistentSnapshotLossDiagnostics(t *testing.T) {
	const want = "AABBCCDD-1234-4567-89AB-0123456789AB"
	const other = "BBBBCCCC-1234-4567-89AB-0123456789AB"
	for _, tc := range []struct {
		inventory map[string]string
		reason    string
	}{
		{map[string]string{}, "missing from inventory"},
		{map[string]string{"original": other}, "UUID mismatch"},
		{map[string]string{"different": want}, "renamed"},
		{map[string]string{"different": want, "original": other}, "renamed"},
	} {
		err := verifyPersistentSnapshot(tc.inventory, "original", strings.ToLower(want))
		if err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("expected %q, got %v", tc.reason, err)
		}
	}
}
