//go:build darwin && cgo

package fsevents

import "testing"

func TestDaemonCoverageFailureDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		flags         uint32
		id            uint64
		path          string
		want          string
		journalFailed bool
	}{
		{FlagItemModified, 10, "/valid", "", false},
		{FlagHistoryDone, 0, "", "", false},
		{FlagHistoryDone | FlagUserDropped, 0, "", failureUserDrop, false},
		{FlagMustScanSubDirs | FlagKernelDropped, 10, "/valid", failureKernelDrop, false},
		{FlagUserDropped, 10, "/valid", failureUserDrop, false},
		{FlagEventIdsWrapped, 10, "/valid", failureWrapped, true},
		{FlagRootChanged, 0, "", failureRoot, true},
		{FlagMount, 10, "/valid", failureMount, true},
		{FlagUnmount, 10, "/valid", failureMount, true},
		{FlagItemCreated, 0, "/valid", failureZeroID, true},
		{FlagItemCreated, 10, "", failureEmptyPath, true},
	} {
		d := &Daemon{coverageStart: 1, historyDone: true, queriedThrough: 20}
		d.checkEvent(tc.flags, tc.id, tc.path)
		if d.coverageFailure != tc.want || d.fullReq != (tc.want != "") || d.journalFailed != tc.journalFailed {
			t.Fatalf("flags=%x id=%d path=%q: reason=%q full=%t invalid journal=%t", tc.flags, tc.id, tc.path, d.coverageFailure, d.fullReq, d.journalFailed)
		}
		if tc.want != "" {
			d.checkEvent(FlagRootChanged, 0, "")
			if d.coverageFailure != tc.want || d.mayPrune(10) {
				t.Fatalf("lost first failure or allowed pruning after %q", tc.want)
			}
		}
	}

	d := new(Daemon)
	if err := d.writeJournalRecord(EventRecord{}); err == nil || d.coverageFailure != failureJournal || !d.fullReq || !d.journalFailed {
		t.Fatal("journal I/O failure not recorded")
	}
}
