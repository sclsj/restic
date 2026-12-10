package restorer

import (
	"slices"

	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
)

// PackBlobSpan identifies a single needed blob inside a remote pack object.
type PackBlobSpan struct {
	PackID restic.ID
	BlobID restic.ID
	Offset uint64
	Length uint64
}

// RangeReadPlan represents either a single coalesced HTTP Range GET or a disjoint parallel range fetch.
type RangeReadPlan struct {
	PackID          restic.ID
	StartOffset     uint64
	EndOffset       uint64
	UsefulBytes     uint64
	WastedGapBytes  uint64
	Spans           []PackBlobSpan
	FetchFullPack   bool
	ParallelBatches bool
}

// BuildCoalescedRestorePlan orders reads by pack and applies provider-calibrated
// range coalescing from the Box / OneDriveB measurement profile:
//   - On Box (CoalesceMaxGapKiB=1024): merges gaps up to 1 MiB into one HTTP Range GET,
//     avoiding Box's 1.9s per-request RTT and preserving the 1,000 req/min API quota.
//   - On OneDriveB (CoalesceMaxGapKiB=64, PreferParallelSmallRange=true): keeps gaps > 64 KiB
//     as separate parallel range requests because OneDriveB's 0.59 MiB/s GET throttle makes
//     downloading 1 MiB gaps take 7.03s vs 1.37s for 4 parallel 64 KiB ranges.
func BuildCoalescedRestorePlan(spans []PackBlobSpan, packSizeBytes uint64, profile *repository.StorageProfile) []RangeReadPlan {
	if len(spans) == 0 {
		return nil
	}

	maxGap := uint64(256 * 1024) // conservative default
	preferParallel := false
	if profile != nil {
		maxGap = uint64(profile.CoalesceMaxGapKiB) * 1024
		preferParallel = profile.PreferParallelSmallRange
	}

	byPack := make(map[restic.ID][]PackBlobSpan)
	for _, s := range spans {
		byPack[s.PackID] = append(byPack[s.PackID], s)
	}

	var plans []RangeReadPlan
	for packID, list := range byPack {
		slices.SortFunc(list, func(a, b PackBlobSpan) int {
			if a.Offset < b.Offset {
				return -1
			}
			if a.Offset > b.Offset {
				return 1
			}
			return 0
		})

		var totalUseful uint64
		for _, s := range list {
			totalUseful += s.Length
		}

		// If useful bytes exceed 70% of pack size on a fast-GET provider (Box), fetch the full pack once.
		if !preferParallel && packSizeBytes > 0 && float64(totalUseful) >= 0.70*float64(packSizeBytes) {
			plans = append(plans, RangeReadPlan{
				PackID:        packID,
				StartOffset:   0,
				EndOffset:     packSizeBytes,
				UsefulBytes:   totalUseful,
				FetchFullPack: true,
				Spans:         list,
			})
			continue
		}

		cur := RangeReadPlan{
			PackID:          packID,
			StartOffset:     list[0].Offset,
			EndOffset:       list[0].Offset + list[0].Length,
			UsefulBytes:     list[0].Length,
			Spans:           []PackBlobSpan{list[0]},
			ParallelBatches: preferParallel,
		}

		for _, s := range list[1:] {
			spanEnd := s.Offset + s.Length
			if s.Offset <= cur.EndOffset+maxGap {
				if s.Offset > cur.EndOffset {
					cur.WastedGapBytes += s.Offset - cur.EndOffset
				}
				if spanEnd > cur.EndOffset {
					cur.EndOffset = spanEnd
				}
				cur.UsefulBytes += s.Length
				cur.Spans = append(cur.Spans, s)
			} else {
				plans = append(plans, cur)
				cur = RangeReadPlan{
					PackID:          packID,
					StartOffset:     s.Offset,
					EndOffset:       spanEnd,
					UsefulBytes:     s.Length,
					Spans:           []PackBlobSpan{s},
					ParallelBatches: preferParallel,
				}
			}
		}
		plans = append(plans, cur)
	}

	return plans
}
