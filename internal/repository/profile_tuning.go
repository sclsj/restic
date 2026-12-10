package repository

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// StorageProfile encodes empirical pack-size, concurrency, rate-limit backoff,
// and partial-restore coalescing parameters derived from the measured
// macOS -> Box and OneDriveB storage profile (rclone v1.66.0).
type StorageProfile struct {
	Name                     string
	PackSizeMiB              uint          // Target immutable pack object size in MiB
	UploadWorkers            uint          // Concurrent pack PUT workers
	DownloadWorkers          uint          // Concurrent pack GET workers
	StatWorkers              uint          // Concurrent metadata / stat workers (below 429 cliff)
	ListPageSize             uint          // Directory listing page size (1000 halves listing latency)
	CoalesceMaxGapKiB        uint          // Merge adjacent range reads only when intervening gap <= threshold
	PreferParallelSmallRange bool          // On OneDriveB, parallel small ranges outperform gap-merged reads
	RcloneExtraArgs          []string      // Provider-specific rclone tuning flags
	MinRetryAfter            time.Duration // Observed minimum HTTP 429 Retry-After
	MaxRetryAfter            time.Duration // Observed maximum HTTP 429 Retry-After
	ExpectedPutMiBs          float64
	ExpectedGetMiBs          float64
}

var (
	// ProfileBox implements the measured Box sweet spot:
	// - 32 MiB pack @ 8 put workers => 28.02 MiB/s (10.4 h/TiB), below 50 MiB multipart cutoff
	// - 32 MiB pack @ 4 get workers => 18.90 MiB/s (15.4 h/TiB)
	// - Stat workers capped at 4 (3.25 ops/s, 0 HTTP 429 vs 114 429s at 16 workers)
	// - CoalesceMaxGapKiB = 1024 (2.06s merged vs 7.70s separate, 4x fewer calls vs 1000 req/min cap)
	ProfileBox = StorageProfile{
		Name:                     "box",
		PackSizeMiB:              32,
		UploadWorkers:            8,
		DownloadWorkers:          4,
		StatWorkers:              4,
		ListPageSize:             1000,
		CoalesceMaxGapKiB:        1024,
		PreferParallelSmallRange: false,
		RcloneExtraArgs: []string{
			"--transfers=8",
			"--checkers=4",
			"--box-upload-cutoff=50M",
			"--tpslimit=14",
			"--tpslimit-burst=4",
			"--retries-sleep=3s",
		},
		MinRetryAfter:   1 * time.Second,
		MaxRetryAfter:   14 * time.Second,
		ExpectedPutMiBs: 28.02,
		ExpectedGetMiBs: 18.90,
	}

	// ProfileOneDriveB implements the measured OneDriveB sweet spot:
	// - 64 MiB pack @ 4 put workers => 22.17 MiB/s (13.1 h/TiB), 0 HTTP 429s
	// - 40 MiB Graph fragment size (divisible by 320 KiB, < 60 MiB limit): 9.40 vs 6.16 MiB/s at 10 MiB
	// - CoalesceMaxGapKiB = 64: OneDriveB merged 1024 KiB gap degrades to 7.03s while parallel stays 1.37s
	// - Long Retry-After window observed (44s–119s): honor Retry-After strictly & halve workers
	ProfileOneDriveB = StorageProfile{
		Name:                     "onedriveb",
		PackSizeMiB:              64,
		UploadWorkers:            4,
		DownloadWorkers:          4,
		StatWorkers:              4,
		ListPageSize:             1000,
		CoalesceMaxGapKiB:        64,
		PreferParallelSmallRange: true,
		RcloneExtraArgs: []string{
			"--transfers=4",
			"--checkers=4",
			"--onedrive-chunk-size=40M",
			"--onedrive-list-chunk=1000",
			"--retries-sleep=10s",
		},
		MinRetryAfter:   44 * time.Second,
		MaxRetryAfter:   119 * time.Second,
		ExpectedPutMiBs: 22.17,
		ExpectedGetMiBs: 0.59,
	}
)

// ResolveStorageProfile selects a tuned profile by name or infers it from a restic rclone URI.
func ResolveStorageProfile(profileName, repoURI string) (*StorageProfile, error) {
	name := strings.ToLower(strings.TrimSpace(profileName))
	if name == "" || name == "none" {
		return nil, nil
	}
	if name == "auto" {
		lowerURI := strings.ToLower(repoURI)
		switch {
		case strings.Contains(lowerURI, "onedrive"):
			p := ProfileOneDriveB
			return &p, nil
		case strings.Contains(lowerURI, "box"):
			p := ProfileBox
			return &p, nil
		default:
			return nil, nil
		}
	}

	switch name {
	case "box":
		p := ProfileBox
		return &p, nil
	case "onedrive", "onedriveb":
		p := ProfileOneDriveB
		return &p, nil
	default:
		return nil, fmt.Errorf("unknown storage profile %q (expected auto|box|onedriveb|none)", profileName)
	}
}

// AdaptiveThrottleController implements AIMD concurrency control driven by HTTP 429/503 Retry-After headers.
type AdaptiveThrottleController struct {
	mu            sync.Mutex
	minWorkers    uint
	maxWorkers    uint
	current       uint
	cooldownUntil time.Time
	successStreak uint
}

func NewAdaptiveThrottleController(minWorkers, maxWorkers uint) *AdaptiveThrottleController {
	if minWorkers == 0 {
		minWorkers = 1
	}
	if maxWorkers < minWorkers {
		maxWorkers = minWorkers
	}
	return &AdaptiveThrottleController{
		minWorkers: minWorkers,
		maxWorkers: maxWorkers,
		current:    maxWorkers,
	}
}

// OnThrottle halves active concurrency immediately and enforces the provider's Retry-After window.
func (c *AdaptiveThrottleController) OnThrottle(retryAfter time.Duration) (newWorkers uint, wait time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.successStreak = 0
	if c.current > c.minWorkers {
		c.current = max(c.minWorkers, c.current/2)
	}
	if retryAfter <= 0 {
		retryAfter = 5 * time.Second
	}
	until := time.Now().Add(retryAfter)
	if until.After(c.cooldownUntil) {
		c.cooldownUntil = until
	}
	return c.current, time.Until(c.cooldownUntil)
}

// OnSuccess gradually restores concurrency (+1 every 16 clean transfers after cooldown).
func (c *AdaptiveThrottleController) OnSuccess() uint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.cooldownUntil) {
		return c.current
	}
	c.successStreak++
	if c.successStreak >= 16 && c.current < c.maxWorkers {
		c.current++
		c.successStreak = 0
	}
	return c.current
}

func (c *AdaptiveThrottleController) CurrentWorkers() uint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}
