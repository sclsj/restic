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
	"golang.org/x/sys/unix"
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
	deviceID    uint64
	sourceDeviceID uint64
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
			cfg.MountBaseDir = fallbackMountBase()
		}
	}
	if err := ensurePrivateMountBase(cfg.MountBaseDir); err != nil {
		return nil, err
	}
	var sourceFS syscall.Statfs_t
	if err := syscall.Statfs(cfg.VolumePath, &sourceFS); err != nil {
		return nil, fmt.Errorf("apfs: stat source volume: %w", err)
	}
	sourceRoot, err := filepath.EvalSymlinks(cfg.VolumePath)
	if err != nil {
		return nil, err
	}
	kernelRoot, err := filepath.EvalSymlinks(statfsString(sourceFS.Mntonname[:]))
	if err != nil || sourceRoot != kernelRoot || statfsString(sourceFS.Fstypename[:]) != "apfs" {
		return nil, fmt.Errorf("apfs: source must be an APFS volume mount root")
	}
	sourceName := statfsString(sourceFS.Mntfromname[:])
	if !strings.HasPrefix(sourceName, "/dev/") || strings.Contains(sourceName, "@") {
		return nil, fmt.Errorf("apfs: source is not an identifiable live APFS volume")
	}
	var sourceStat syscall.Stat_t
	if err := syscall.Stat(cfg.VolumePath, &sourceStat); err != nil {
		return nil, err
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

	if dateStamp == "" || snapName != SnapshotPrefix+dateStamp+".local" {
		return nil, fmt.Errorf("apfs: unsupported snapshot identity %q", snapName)
	}
	mountPoint := filepath.Join(cfg.MountBaseDir, "snap-"+dateStamp)
	if err := os.MkdirAll(mountPoint, 0700); err != nil {
		return nil, fmt.Errorf("apfs: mkdir mount point %q: %w", mountPoint, err)
	}

	fi, err := os.Lstat(mountPoint)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("apfs: unsafe snapshot mount point %q", mountPoint)
	}
	mountPoint, err = filepath.EvalSymlinks(mountPoint)
	if err != nil {
		return nil, err
	}
	mountedByUs := false
	if !isMounted(mountPoint) {
		if err := mountAPFSSnapshot(ctx, snapName, cfg.VolumePath, mountPoint); err != nil {
			_ = os.Remove(mountPoint)
			return nil, err
		}
		mountedByUs = true
	}

	// Open a read-only directory FD on the mount root. On macOS 12 APFS, a mounted
	// snapshot with an open VFS vnode reference returns EBUSY to both `diskspaced`
	// low-space thinning and `tmutil thinlocalsnapshots`, preventing automatic pruning.
	pinFD, err := syscall.Open(mountPoint, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if mountedByUs { _ = unmountSnapshot(mountPoint) }
		return nil, fmt.Errorf("apfs: failed to acquire kernel pin fd on %q: %w", mountPoint, err)
	}

	var mountedFS syscall.Statfs_t
	if err := syscall.Fstatfs(pinFD, &mountedFS); err == nil {
		err = verifySnapshotMount(mountedFS, mountPoint, snapName, sourceName)
		if err != nil {
			_ = syscall.Close(pinFD)
			if mountedByUs { _ = unmountSnapshot(mountPoint) }
			return nil, err
		}
	} else {
		_ = syscall.Close(pinFD)
		if mountedByUs { _ = unmountSnapshot(mountPoint) }
		return nil, err
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(pinFD, &st); err != nil {
		_ = syscall.Close(pinFD)
		if mountedByUs { _ = unmountSnapshot(mountPoint) }
		return nil, err
	}
	if st.Dev == sourceStat.Dev {
		_ = syscall.Close(pinFD)
		if mountedByUs { _ = unmountSnapshot(mountPoint) }
		return nil, fmt.Errorf("apfs: snapshot device is not distinct from live source")
	}
	handle := &SnapshotHandle{
		deviceID:    uint64(st.Dev),
		sourceDeviceID: uint64(sourceStat.Dev),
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

func fallbackMountBase() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("restic-apfs-%d", os.Geteuid()))
}

func ensurePrivateMountBase(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("apfs: mount base %q must be a private directory owned by the current user", dir)
	}
	return nil
}

func statfsString(s []int8) string {
	b := make([]byte, 0, len(s))
	for _, c := range s {
		if c == 0 {
			break
		}
		b = append(b, byte(c))
	}
	return string(b)
}

func verifySnapshotMount(st syscall.Statfs_t, mountPoint, snapName, sourceName string) error {
	actualMount, err := filepath.EvalSymlinks(statfsString(st.Mntonname[:]))
	if err != nil || actualMount != mountPoint ||
		statfsString(st.Fstypename[:]) != "apfs" || st.Flags&unix.MNT_RDONLY == 0 ||
		statfsString(st.Mntfromname[:]) != snapName+"@"+sourceName {
		return fmt.Errorf("apfs: mount %q is not the expected read-only snapshot %q of %q", mountPoint, snapName, sourceName)
	}
	return nil
}

func (h *SnapshotHandle) DeviceID() uint64 { return h.deviceID }

// MarkCompleted allows Cleanup to unmount the completed snapshot.
func (h *SnapshotHandle) MarkCompleted() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keepOnClose = false
}

// Cleanup releases the directory pin. macOS manages snapshot retention.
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

	if err := unmountSnapshot(h.MountPoint); err != nil {
		return err
	}
	return os.Remove(h.MountPoint)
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
	if vol != DefaultDataVolume {
		return clean
	}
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
		return fmt.Errorf("umount %s: %w (%s)", mountPoint, err, strings.TrimSpace(string(out)))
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

// resolveChecked must never turn an uncovered path into a live filesystem read.
// Resolve symlinks within the immutable tree before handing a path to fs.Local;
// the last symlink is retained when callers ask to archive the link itself.
func (s *SnapshotFS) resolveChecked(name string, noFollow bool) (string, error) {
	abs, err := s.FS.Abs(name)
	if err != nil {
		return "", err
	}
	h := s.Handle
	if h.deviceID == 0 || h.sourceDeviceID == 0 {
		return "", fmt.Errorf("apfs: snapshot device identity is missing")
	}
	mapped := h.ResolveSnapshotPath(abs)
	// Resolve the mount root, including macOS's /var and /tmp aliases.
	root, err := filepath.EvalSymlinks(h.MountPoint)
	if err != nil {
		return "", err
	}
	inside := func(p, base string) bool {
		rel, err := filepath.Rel(base, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if !inside(mapped, h.MountPoint) {
		return "", fmt.Errorf("apfs: source %q is outside the selected snapshot volume", abs)
	}
	// A live mount may cover a directory in the snapshot's backing volume.
	// Reject rather than accidentally back up the hidden mountpoint directory.
	live := abs
	if h.VolumePath == DefaultDataVolume {
		for _, alias := range []string{"/tmp", "/var", "/etc"} {
			if live == alias || strings.HasPrefix(live, alias+"/") {
				live = "/private"+live
				break
			}
		}
	}
	var liveStat syscall.Stat_t
	if err := syscall.Lstat(live, &liveStat); err == nil {
		if uint64(liveStat.Dev) != h.sourceDeviceID {
			return "", fmt.Errorf("apfs: source %q is on a different volume", abs)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("apfs: cannot verify source volume for %q: %w", abs, err)
	}
	var resolved string
	if mapped == h.MountPoint {
		resolved = root
	} else if noFollow {
		parent, err := filepath.EvalSymlinks(filepath.Dir(mapped))
		if err != nil {
			return "", err
		}
		resolved = filepath.Join(parent, filepath.Base(mapped))
	} else {
		resolved, err = filepath.EvalSymlinks(mapped)
		if err != nil {
			return "", err
		}
	}
	if !inside(resolved, root) {
		return "", fmt.Errorf("apfs: source %q escapes its snapshot through a symlink", abs)
	}
	return resolved, nil
}

type snapshotFile struct {
	fs.File
	deviceID uint64
}

func (f *snapshotFile) Stat() (*fs.ExtendedFileInfo, error) {
	fi, err := f.File.Stat()
	if err != nil {
		return nil, err
	}
	if fi.DeviceID != f.deviceID {
		return nil, fmt.Errorf("apfs: opened file belongs to a different device")
	}
	return fi, nil
}

func (f *snapshotFile) MakeReadable() error {
	if err := f.File.MakeReadable(); err != nil {
		return err
	}
	_, err := f.Stat()
	return err
}

// Preserve access to the underlying descriptor for immutable extent queries.
func (f *snapshotFile) OSFile() *os.File {
	if provider, ok := f.File.(interface{ OSFile() *os.File }); ok {
		return provider.OSFile()
	}
	return nil
}

func (s *SnapshotFS) OpenFile(name string, flag int, metadataOnly bool) (fs.File, error) {
	resolved, err := s.resolveChecked(name, flag&fs.O_NOFOLLOW != 0)
	if err != nil {
		return nil, err
	}
	file, err := s.FS.OpenFile(resolved, flag, metadataOnly)
	if err != nil {
		return nil, err
	}
	checked := &snapshotFile{File:file, deviceID:s.Handle.deviceID}
	if _, err := checked.Stat(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return checked, nil
}

func (s *SnapshotFS) Lstat(name string) (*fs.ExtendedFileInfo, error) {
	resolved, err := s.resolveChecked(name, true)
	if err != nil {
		return nil, err
	}
	fi, err := s.FS.Lstat(resolved)
	if err != nil {
		return nil, err
	}
	if fi.DeviceID != s.Handle.deviceID {
		return nil, fmt.Errorf("apfs: source %q is not on the snapshot device", name)
	}
	return fi, nil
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
			for _, base := range []string{mountBaseDir, fallbackMountBase()} {
				mp := filepath.Join(base, "snap-"+stamp)
				if isMounted(mp) {
					// Never infer ownership from a timestamp alone. Verify the
					// mount is the exact expected snapshot of this volume.
					var mountedFS, liveFS syscall.Statfs_t
					canonical, err := filepath.EvalSymlinks(mp)
					if err != nil || syscall.Statfs(mp, &mountedFS) != nil || syscall.Statfs(volumePath, &liveFS) != nil ||
						verifySnapshotMount(mountedFS, canonical, info.Name, statfsString(liveFS.Mntfromname[:])) != nil {
						continue
					}
					info.MountPoint = canonical
					info.Mounted = true
					break
				}
			}
		}
		list = append(list, info)
	}
	return list, nil
}

// CleanupOrphanedSnapshots attempts a normal unmount. An active backup holds its
// pin until completion, so the kernel rejects unmounting a busy snapshot.
func CleanupOrphanedSnapshots(ctx context.Context, volumePath, mountBaseDir string) ([]string, error) {
	list, err := ListLocalSnapshots(ctx, volumePath, mountBaseDir)
	if err != nil {
		return nil, err
	}
	var cleaned []string
	for _, info := range list {
		if !info.Mounted {
			continue
		}
		if err := unmountSnapshot(info.MountPoint); err != nil {
			return cleaned, err
		}
		if err := os.Remove(info.MountPoint); err != nil {
			return cleaned, err
		}
		cleaned = append(cleaned, info.Name)
	}
	return cleaned, nil
}
