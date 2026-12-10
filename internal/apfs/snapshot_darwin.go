//go:build darwin

package apfs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/restic/restic/internal/debug"
	"github.com/restic/restic/internal/fs"
)

const (
	// DefaultDataVolume is the writable APFS Data volume on macOS 12 Monterey.
	DefaultDataVolume = "/System/Volumes/Data"
	// SnapshotPrefix matches Time Machine APFS local snapshots created by tmutil.
	SnapshotPrefix = "com.apple.TimeMachine."
)

var (
	// tmutil localsnapshot output format on macOS 12:
	// "Created local snapshot with date: 2026-12-09-191502"
	tmutilDateRe = regexp.MustCompile(`(\d{4}-\d{2}-\d{2}-\d{6})`)

	// macOS 12 APFS synthetic firmlinks that redirect root paths onto /System/Volumes/Data.
	defaultFirmlinks = []string{
		"/AppleInternal",
		"/Applications",
		"/Library",
		"/System/Library/Caches",
		"/System/Library/Assets",
		"/System/Library/AssetsV2",
		"/Users",
		"/Volumes",
		"/cores",
		"/opt",
		"/private",
		"/usr/local",
	}
)

// SnapshotConfig configures macOS 12 APFS local snapshot creation and pinning.
type SnapshotConfig struct {
	VolumePath      string
	MountBaseDir    string
	ExistingName    string // Optional: re-mount an existing snapshot when resuming an interrupted backup
	KeepOnInterrupt bool   // Preserve snapshot on SIGINT/network drop so backup remains resumable
	MessageHandler  func(msg string, args ...any)
}

// SnapshotHandle represents a live, mounted, prune-protected macOS 12 APFS local snapshot.
type SnapshotHandle struct {
	Name       string // e.g. com.apple.TimeMachine.2026-12-09-191502.local
	DateStamp  string // e.g. 2026-12-09-191502
	VolumePath string // e.g. /System/Volumes/Data
	MountPoint string // e.g. /tmp/restic-apfs-<stamp>
	CreatedAt  time.Time

	mu          sync.Mutex
	pinFD       int // Open O_RDONLY|O_DIRECTORY fd on MountPoint prevents apfs_vfsop_unmount & tmutil pruning
	closed      bool
	keepOnClose bool
	msgf        func(msg string, args ...any)
}

// CreateOrResumeSnapshot creates a fresh APFS local snapshot via
// `tmutil localsnapshot /System/Volumes/Data/` (or attaches to ExistingName on resume),
// mounts it read-only via `mount_apfs -s`, and holds a kernel-level directory pin
// so macOS diskspaced / tmutil thinlocalsnapshots cannot purge it mid-backup.
func CreateOrResumeSnapshot(ctx context.Context, cfg SnapshotConfig) (*SnapshotHandle, error) {
	if cfg.VolumePath == "" {
		cfg.VolumePath = DefaultDataVolume
	}
	if cfg.MountBaseDir == "" {
		cfg.MountBaseDir = "/var/run/restic-apfs"
		if err := os.MkdirAll(cfg.MountBaseDir, 0700); err != nil {
			cfg.MountBaseDir = os.TempDir()
		}
	}
	msgf := cfg.MessageHandler
	if msgf == nil {
		msgf = func(string, ...any) {}
	}

	var snapName, dateStamp string
	if cfg.ExistingName != "" {
		exists, err := SnapshotExists(ctx, cfg.VolumePath, cfg.ExistingName)
		if err != nil {
			return nil, fmt.Errorf("apfs: failed checking existing snapshot %q: %w", cfg.ExistingName, err)
		}
		if !exists {
			return nil, fmt.Errorf("apfs: resume snapshot %q no longer exists on %s", cfg.ExistingName, cfg.VolumePath)
		}
		snapName = cfg.ExistingName
		if m := tmutilDateRe.FindStringSubmatch(snapName); len(m) == 2 {
			dateStamp = m[1]
		}
		msgf("apfs: resuming from pinned local snapshot %s\n", snapName)
	} else {
		var err error
		snapName, dateStamp, err = createLocalSnapshot(ctx, cfg.VolumePath)
		if err != nil {
			return nil, err
		}
		msgf("apfs: created local snapshot %s on %s\n", snapName, cfg.VolumePath)
	}

	mountPoint := filepath.Join(cfg.MountBaseDir, "snap-"+dateStamp)
	if err := os.MkdirAll(mountPoint, 0700); err != nil {
		return nil, fmt.Errorf("apfs: mkdir mount point %q: %w", mountPoint, err)
	}

	if !isMounted(mountPoint) {
		if err := mountAPFSSnapshot(ctx, snapName, cfg.VolumePath, mountPoint); err != nil {
			_ = os.Remove(mountPoint)
			return nil, err
		}
	}

	// Open a read-only directory FD on the mount root. On macOS 12 APFS, a mounted
	// snapshot with an open VFS vnode reference returns EBUSY to both `diskspaced`
	// low-space thinning and `tmutil thinlocalsnapshots`, preventing automatic pruning.
	pinFD, err := syscall.Open(mountPoint, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = unmountSnapshot(mountPoint)
		return nil, fmt.Errorf("apfs: failed to acquire kernel pin fd on %q: %w", mountPoint, err)
	}

	handle := &SnapshotHandle{
		Name:        snapName,
		DateStamp:   dateStamp,
		VolumePath:  cfg.VolumePath,
		MountPoint:  mountPoint,
		CreatedAt:   time.Now(),
		pinFD:       pinFD,
		keepOnClose: cfg.KeepOnInterrupt,
		msgf:        msgf,
	}

	debug.Log("apfs: mounted and pinned %s at %s (fd=%d)", snapName, mountPoint, pinFD)
	return handle, nil
}

// MarkCompleted clears KeepOnInterrupt so Cleanup unmounts and deletes the APFS snapshot.
func (h *SnapshotHandle) MarkCompleted() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keepOnClose = false
}

// Cleanup releases the directory pin, unmounts the snapshot, and deletes it via
// `tmutil deletelocalsnapshots <date>` unless KeepOnInterrupt is still active.
func (h *SnapshotHandle) Cleanup() error {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	pinFD := h.pinFD
	h.pinFD = -1
	keep := h.keepOnClose
	h.mu.Unlock()

	if keep {
		// Retain both the APFS snapshot and the read-only mount so macOS cannot prune
		// the snapshot before the user resumes the interrupted backup.
		if pinFD >= 0 {
			_ = syscall.Close(pinFD)
		}
		h.msgf("apfs: retaining snapshot %s mounted at %s for resumable backup\n", h.Name, h.MountPoint)
		return nil
	}

	if pinFD >= 0 {
		_ = syscall.Close(pinFD)
	}

	var firstErr error
	if err := unmountSnapshot(h.MountPoint); err != nil {
		firstErr = fmt.Errorf("apfs: unmount %s: %w", h.MountPoint, err)
	}
	_ = os.Remove(h.MountPoint)

	if h.DateStamp != "" {
		if err := deleteLocalSnapshot(h.DateStamp); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("apfs: delete snapshot %s: %w", h.Name, err)
		} else if err == nil {
			h.msgf("apfs: removed local snapshot %s\n", h.Name)
		}
	}

	return firstErr
}

// ResolveSnapshotPath maps a canonical macOS path (e.g. /Users/alice/VM.img or
// /System/Volumes/Data/Users/alice/VM.img) into the read-only mounted APFS snapshot tree.
func (h *SnapshotHandle) ResolveSnapshotPath(logicalPath string) string {
	clean := filepath.Clean(logicalPath)
	vol := filepath.Clean(h.VolumePath)

	if clean == vol {
		return h.MountPoint
	}
	if strings.HasPrefix(clean, vol+"/") {
		rel := strings.TrimPrefix(clean, vol)
		return filepath.Join(h.MountPoint, rel)
	}

	// Normalize macOS root-level symlinks (/var -> /private/var, /tmp -> /private/tmp,
	// /etc -> /private/etc) so targets under those paths resolve inside the APFS snapshot.
	for _, sym := range []string{"/var", "/tmp", "/etc"} {
		if clean == sym || strings.HasPrefix(clean, sym+"/") {
			clean = "/private" + clean
			break
		}
	}

	// Translate macOS 12 APFS Data-volume firmlinks transparently.
	for _, prefix := range defaultFirmlinks {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return filepath.Join(h.MountPoint, clean)
		}
	}

	return clean
}

func createLocalSnapshot(ctx context.Context, volumePath string) (string, string, error) {
	// Ensure trailing slash matches `tmutil localsnapshot /System/Volumes/Data/`
	volArg := strings.TrimRight(volumePath, "/") + "/"
	cmd := exec.CommandContext(ctx, "/usr/bin/tmutil", "localsnapshot", volArg)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("apfs: tmutil localsnapshot %s failed: %w (%s)", volArg, err, strings.TrimSpace(stderr.String()))
	}

	out := stdout.String()
	m := tmutilDateRe.FindStringSubmatch(out)
	if len(m) != 2 {
		return "", "", fmt.Errorf("apfs: unexpected tmutil localsnapshot output: %q", strings.TrimSpace(out))
	}
	dateStamp := m[1]
	snapName := SnapshotPrefix + dateStamp + ".local"
	return snapName, dateStamp, nil
}

// SnapshotExists queries `tmutil listlocalsnapshots <volume>` to verify a resume snapshot is still intact.
func SnapshotExists(ctx context.Context, volumePath, snapName string) (bool, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/tmutil", "listlocalsnapshots", volumePath)
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == snapName {
			return true, nil
		}
	}
	return false, nil
}

func mountAPFSSnapshot(ctx context.Context, snapName, volumePath, mountPoint string) error {
	// macOS 12 Monterey supports `mount_apfs -s <snapshot> -o ro,nobrowse <source> <mountpoint>`
	cmd := exec.CommandContext(ctx, "/sbin/mount_apfs", "-s", snapName, "-o", "ro,nobrowse", volumePath, mountPoint)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("apfs: mount_apfs -s %s %s %s failed: %w (%s)", snapName, volumePath, mountPoint, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func unmountSnapshot(mountPoint string) error {
	cmd := exec.Command("/sbin/umount", mountPoint)
	if out, err := cmd.CombinedOutput(); err != nil {
		// Retry with force only if standard unmount returned EBUSY briefly
		cmdForce := exec.Command("/sbin/umount", "-f", mountPoint)
		if out2, err2 := cmdForce.CombinedOutput(); err2 != nil {
			return fmt.Errorf("umount failed: %v (%s); force failed: %v (%s)", err, strings.TrimSpace(string(out)), err2, strings.TrimSpace(string(out2)))
		}
	}
	return nil
}

func deleteLocalSnapshot(dateStamp string) error {
	cmd := exec.Command("/usr/bin/tmutil", "deletelocalsnapshots", dateStamp)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tmutil deletelocalsnapshots %s: %w (%s)", dateStamp, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isMounted(mountPoint string) bool {
	var st, parentSt syscall.Stat_t
	if err := syscall.Stat(mountPoint, &st); err != nil {
		return false
	}
	if err := syscall.Stat(filepath.Dir(mountPoint), &parentSt); err != nil {
		return false
	}
	return st.Dev != parentSt.Dev
}

// SnapshotFS wraps restic's fs.Local so the archiver reads from the mounted APFS
// local snapshot while recording original canonical paths in the restic tree.
type SnapshotFS struct {
	fs.FS
	Handle *SnapshotHandle
}

// NewSnapshotFS creates a read-only snapshot-backed fs.FS overlay.
func NewSnapshotFS(base fs.FS, handle *SnapshotHandle) *SnapshotFS {
	return &SnapshotFS{FS: base, Handle: handle}
}

func (s *SnapshotFS) OpenFile(name string, flag int, metadataOnly bool) (fs.File, error) {
	return s.FS.OpenFile(s.Handle.ResolveSnapshotPath(name), flag, metadataOnly)
}

func (s *SnapshotFS) Lstat(name string) (*fs.ExtendedFileInfo, error) {
	return s.FS.Lstat(s.Handle.ResolveSnapshotPath(name))
}

// LocalSnapshotInfo describes an APFS local snapshot and whether restic currently has it mounted.
type LocalSnapshotInfo struct {
	Name       string `json:"name"`
	DateStamp  string `json:"date_stamp"`
	VolumePath string `json:"volume_path"`
	MountPoint string `json:"mount_point,omitempty"`
	Mounted    bool   `json:"mounted"`
}

// ListLocalSnapshots enumerates APFS local snapshots on volumePath and checks whether
// restic left a read-only mount under mountBaseDir (default /var/run/restic-apfs).
func ListLocalSnapshots(ctx context.Context, volumePath, mountBaseDir string) ([]LocalSnapshotInfo, error) {
	if volumePath == "" {
		volumePath = DefaultDataVolume
	}
	if mountBaseDir == "" {
		mountBaseDir = "/var/run/restic-apfs"
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/tmutil", "listlocalsnapshots", volumePath)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("apfs: tmutil listlocalsnapshots %s failed: %w", volumePath, err)
	}

	var list []LocalSnapshotInfo
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, SnapshotPrefix) {
			continue
		}
		var stamp string
		if m := tmutilDateRe.FindStringSubmatch(line); len(m) == 2 {
			stamp = m[1]
		}
		info := LocalSnapshotInfo{
			Name:       line,
			DateStamp:  stamp,
			VolumePath: volumePath,
		}
		if stamp != "" {
			for _, base := range []string{mountBaseDir, os.TempDir()} {
				mp := filepath.Join(base, "snap-"+stamp)
				if isMounted(mp) {
					info.MountPoint = mp
					info.Mounted = true
					break
				}
			}
		}
		list = append(list, info)
	}
	return list, nil
}

// CleanupOrphanedSnapshots unmounts any restic-managed read-only APFS snapshot mounts
// and optionally deletes the matching APFS local snapshots via `tmutil deletelocalsnapshots`.
func CleanupOrphanedSnapshots(ctx context.Context, volumePath, mountBaseDir string, deleteSnapshots bool) ([]string, error) {
	list, err := ListLocalSnapshots(ctx, volumePath, mountBaseDir)
	if err != nil {
		return nil, err
	}
	var cleaned []string
	var firstErr error
	for _, info := range list {
		if !info.Mounted && !deleteSnapshots {
			continue
		}
		if info.Mounted && info.MountPoint != "" {
			if uErr := unmountSnapshot(info.MountPoint); uErr != nil && firstErr == nil {
				firstErr = fmt.Errorf("apfs: unmount %s: %w", info.MountPoint, uErr)
				continue
			}
			_ = os.Remove(info.MountPoint)
		}
		if deleteSnapshots && info.DateStamp != "" {
			if dErr := deleteLocalSnapshot(info.DateStamp); dErr != nil && firstErr == nil {
				firstErr = fmt.Errorf("apfs: delete %s: %w", info.Name, dErr)
				continue
			}
		}
		cleaned = append(cleaned, info.Name)
	}
	return cleaned, firstErr
}

