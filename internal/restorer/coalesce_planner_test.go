package restorer

import (
	"testing"

	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

func TestBuildCoalescedRestorePlanBoxVsOneDriveB(t *testing.T) {
	packID := restic.Hash([]byte("pack-coalesce"))
	const kib = 1024

	// Four 64 KiB spans separated by 256 KiB gaps (matches Storage profile.md coalescing trials).
	spans := []PackBlobSpan{
		{PackID: packID, BlobID: restic.Hash([]byte("b3")), Offset: 640 * kib, Length: 64 * kib},
		{PackID: packID, BlobID: restic.Hash([]byte("b1")), Offset: 0, Length: 64 * kib},
		{PackID: packID, BlobID: restic.Hash([]byte("b4")), Offset: 960 * kib, Length: 64 * kib},
		{PackID: packID, BlobID: restic.Hash([]byte("b2")), Offset: 320 * kib, Length: 64 * kib},
	}

	// On Box (CoalesceMaxGapKiB=1024), all 4 spans merge into 1 single HTTP Range GET.
	boxProf := repository.ProfileBox
	boxPlans := BuildCoalescedRestorePlan(spans, 32*1024*1024, &boxProf)
	if len(boxPlans) != 1 {
		t.Fatalf("Box expected 1 merged RangeReadPlan, got %d", len(boxPlans))
	}
	if boxPlans[0].UsefulBytes != 256*kib || boxPlans[0].WastedGapBytes != 768*kib {
		t.Fatalf("Box unexpected byte accounting: %+v", boxPlans[0])
	}

	// On OneDriveB (CoalesceMaxGapKiB=64, PreferParallelSmallRange=true), 256 KiB gaps stay separate.
	odProf := repository.ProfileOneDriveB
	odPlans := BuildCoalescedRestorePlan(spans, 64*1024*1024, &odProf)
	if len(odPlans) != 4 {
		t.Fatalf("OneDriveB expected 4 parallel small range plans, got %d", len(odPlans))
	}
	for i, p := range odPlans {
		if !p.ParallelBatches || p.WastedGapBytes != 0 {
			t.Fatalf("OneDriveB plan[%d] expected parallel with 0 gap waste: %+v", i, p)
		}
	}

	// Full-pack fetch threshold (>=70% useful bytes) on Box.
	denseSpans := []PackBlobSpan{
		{PackID: packID, BlobID: restic.Hash([]byte("big")), Offset: 0, Length: 24 * 1024 * 1024},
	}
	fullPlans := BuildCoalescedRestorePlan(denseSpans, 32*1024*1024, &boxProf)
	if len(fullPlans) != 1 || !fullPlans[0].FetchFullPack {
		t.Fatalf("Box expected FetchFullPack=true for 75%% pack coverage, got %+v", fullPlans)
	}
}
