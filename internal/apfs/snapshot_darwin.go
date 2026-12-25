//go:build darwin

package apfs

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/restic/restic/internal/lockfile"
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
	ExistingUUID    string // required when resuming a snapshot
	ExistingName    string // Optional: re-mount an existing snapshot when resuming an interrupted backup
	BorrowExisting  bool // Comparison only. Leave a pre-existing mount with its owner.
	KeepOnInterrupt bool   // Preserve snapshot on SIGINT/network drop so backup remains resumable
	MessageHandler  func(msg string, args ...any)
}

// SnapshotHandle represents a live, mounted, read-only macOS 12 APFS local snapshot.
type SnapshotHandle struct {
	UUID       string // persistent APFS snapshot identity
	Name       string // e.g. com.apple.TimeMachine.2026-12-09-191502.local
	DateStamp  string // e.g. 2026-12-09-191502
	VolumePath string // e.g. /System/Volumes/Data
	MountPoint string // e.g. /tmp/restic-apfs-<stamp>
	CreatedAt  time.Time

	mu          sync.Mutex
	deviceID    uint64
	sourceDeviceID uint64
	sourceMount    sourceMountIdentity
	mountLock   *os.File
	pinFD       int // Read-only mount reference held during traversal
	closed      bool
	keepOnClose bool
	borrowed    bool
	msgf        func(msg string, args ...any)
}

// CreateOrResumeSnapshot creates a fresh APFS local snapshot via
// `tmutil localsnapshot` (or attaches to ExistingName on resume),
// mounts it read-only via `mount_apfs -s`, and keeps a directory descriptor open.
// A busy mount helps resist unmounts. macOS controls snapshot retention.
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
	before, err := listSnapshotUUIDs(ctx, sourceName)
	if err != nil { return nil, err }
	if cfg.ExistingName != "" {
		if err := verifyPersistentSnapshot(before, cfg.ExistingName, cfg.ExistingUUID); err != nil { return nil, err }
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
	after, err := listSnapshotUUIDs(ctx, sourceName)
	if err != nil { return nil, err }
	snapshotUUID := after[snapName]
	if cfg.ExistingName != "" {
		if err := verifyPersistentSnapshot(after, snapName, cfg.ExistingUUID); err != nil { return nil, err }
	} else {
		if snapshotUUID == "" || before[snapName] != "" {
			return nil, fmt.Errorf("apfs: could not establish that %q is a newly created snapshot", snapName)
		}
		for _, oldUUID := range before {
			if oldUUID == snapshotUUID { return nil, fmt.Errorf("apfs: snapshot UUID predates this backup") }
		}
	}
	// Use the persistent UUID in the mount directory, not only the timestamp.
	// The same lock protects mounting, pin acquisition, use and cleanup.
	mountPoint := filepath.Join(cfg.MountBaseDir, snapshotMountName(dateStamp, snapshotUUID))
	mountLock, err := lockfile.Acquire(mountPoint+".lock")
	if err != nil { return nil, err }
	keepLock := false
	defer func(){if !keepLock {_=mountLock.Close()}}()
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
	if isMounted(mountPoint) && cfg.ExistingName == "" {
		return nil, fmt.Errorf("apfs: refusing pre-existing mount for newly created snapshot")
	}
	if !isMounted(mountPoint) {
		if err := mountAPFSSnapshot(ctx, snapName, cfg.VolumePath, mountPoint); err != nil {
			_ = os.Remove(mountPoint)
			return nil, err
		}
		mountedByUs = true
	}

	// Hold the verified mount while reading. A descriptor does not guarantee
	// that the UUID will still be listed when the next process starts.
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
	// Recheck after obtaining the kernel pin; do not trust a name that could
	// have referred to a different snapshot before mounting.
	pinned, err := listSnapshotUUIDs(ctx, sourceName)
	if err == nil { err = verifyPersistentSnapshot(pinned, snapName, snapshotUUID) }
	if err != nil {
		_ = syscall.Close(pinFD)
		if mountedByUs { _ = unmountSnapshot(mountPoint) }
		return nil, err
	}
	handle := &SnapshotHandle{
		UUID: snapshotUUID,
		mountLock: mountLock,
		deviceID:    uint64(st.Dev),
		sourceDeviceID: uint64(sourceStat.Dev),
		sourceMount:    mountIdentity(&sourceFS),
		Name:        snapName,
		DateStamp:   dateStamp,
		VolumePath:  cfg.VolumePath,
		MountPoint:  mountPoint,
		CreatedAt:   time.Now(),
		pinFD:       pinFD,
		keepOnClose: cfg.KeepOnInterrupt,
		borrowed:    cfg.BorrowExisting && !mountedByUs,
		msgf:        msgf,
	}

	keepLock = true
	debug.Log("apfs: mounted and pinned %s at %s (fd=%d)", snapName, mountPoint, pinFD)
	return handle, nil
}

// diskutil emits a plist; use Apple's plutil to decode it without relying
// on human-readable output formatting. Unrecognized formats fail closed.
func listSnapshotUUIDs(ctx context.Context, volume string) (map[string]string, error) {
	out, err := snapshotInventory(ctx, volume)
	if err != nil { return nil, err }
	return parseSnapshotUUIDs(out)
}

func snapshotInventory(ctx context.Context, volume string) ([]byte, error) {
	raw, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", "apfs", "listSnapshots", "-plist", volume).Output()
	if err != nil { return nil, fmt.Errorf("apfs: list snapshot UUIDs: %w", err) }
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	cmd.Stdin = bytes.NewReader(raw)
	out, err := cmd.Output()
	if err != nil { return nil, fmt.Errorf("apfs: decode snapshot plist: %w", err) }
	return out, nil
}

var snapshotUUIDPattern = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

func parseSnapshotUUIDs(raw []byte) (map[string]string, error) {
	var payload struct {
		Snapshots *[]struct {
			Name string `json:"SnapshotName"`
			UUID string `json:"SnapshotUUID"`
		} `json:"Snapshots"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil { return nil, err }
	if payload.Snapshots == nil { return nil, fmt.Errorf("apfs: missing snapshot list") }
	result := make(map[string]string)
	seen := make(map[string]bool)
	for _, entry := range *payload.Snapshots {
		id := strings.ToUpper(entry.UUID)
		if entry.Name == "" || !snapshotUUIDPattern.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" || result[entry.Name] != "" || seen[id] {
			return nil, fmt.Errorf("apfs: invalid or ambiguous snapshot identity")
		}
		result[entry.Name] = id
		seen[id] = true
	}
	return result, nil
}

func verifyPersistentSnapshot(snapshots map[string]string, name, expectedUUID string) error {
	if !snapshotUUIDPattern.MatchString(expectedUUID) || expectedUUID == "00000000-0000-0000-0000-000000000000" {
		return fmt.Errorf("apfs: invalid expected UUID for snapshot %q", name)
	}
	if strings.EqualFold(snapshots[name], expectedUUID) {
		return nil
	}
	for _, id := range snapshots {
		if strings.EqualFold(id, expectedUUID) {
			return fmt.Errorf("apfs: snapshot %q renamed: expected UUID now listed under a different name", name)
		}
	}
	if snapshots[name] == "" {
		return fmt.Errorf("apfs: snapshot %q missing from inventory", name)
	}
	return fmt.Errorf("apfs: snapshot %q UUID mismatch", name)
}

func snapshotMountName(stamp, uuid string) string {
	return "snap-"+stamp+"-"+strings.ToUpper(uuid)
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
	var mountErr error
	if !h.keepOnClose && !h.borrowed {
		mountErr = h.checkMountLocked()
	}
	h.closed = true
	pinFD := h.pinFD
	h.pinFD = -1
	keep := h.keepOnClose || h.borrowed
	mountLock := h.mountLock
	h.mountLock = nil
	h.mu.Unlock()
	if mountLock != nil { defer mountLock.Close() }

	if keep {
		// Leave the mount in place. Always verify persistent identity on reuse.
		if pinFD >= 0 {
			_ = syscall.Close(pinFD)
		}
		h.msgf("apfs: leaving snapshot %s mounted at %s\n", h.Name, h.MountPoint)
		return nil
	}

	if pinFD >= 0 {
		_ = syscall.Close(pinFD)
	}

	if mountErr != nil {
		return fmt.Errorf("apfs: refusing to unmount unverified source: %w", mountErr)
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
	// The documented localsnapshot verb takes no mount-point argument. It
	// may create snapshots of multiple Time Machine source volumes. We
	// independently require a newly created UUID on the requested volume.
	cmd := exec.CommandContext(ctx, "/usr/bin/tmutil", "localsnapshot")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("apfs: tmutil localsnapshot failed for requested source %s: %w (stdout=%q stderr=%q); check Time Machine source eligibility and Full Disk Access", volumePath, err, strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String()))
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
// When opening a file, keep the generation samples only for this individual open.
func (s *SnapshotFS) resolveChecked(name string, noFollow bool, file *snapshotFile, sampleLive bool) (string, error) {
	abs, err := s.FS.Abs(name)
	if err != nil {
		return "", err
	}
	h := s.Handle
	if h.deviceID == 0 || h.sourceDeviceID == 0 {
		return "", fmt.Errorf("apfs: snapshot device identity is missing")
	}
	mapped := h.ResolveSnapshotPath(abs)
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
	// The same no-follow lookup supplies the live device, object ID and generation.
	// Keep the original mount checks for absent, denied and ambiguous names.
	if file != nil && noFollow && sampleLive {
		file.live = sampleGeneration(live)
	}
	if file == nil || file.live.device != h.sourceDeviceID {
		var liveStat syscall.Stat_t
		err = syscall.Lstat(live, &liveStat)
		if err := h.verifyLiveVolume(live, uint64(liveStat.Dev), err); err != nil {
			return "", fmt.Errorf("apfs: cannot verify source volume for %q: %w", abs, err)
		}
	}

	// FSOPT_NOFOLLOW_ANY rejects intermediate symlinks in the kernel. With
	// FSOPT_NOFOLLOW the final link can still be archived as a link. Retain
	// the original resolver for paths that need links resolved or lack attributes.
	if noFollow && filepath.IsAbs(mapped) {
		sample := sampleGeneration(mapped)
		if sample.device == h.deviceID && sample.inode != 0 {
			if file != nil {
				file.frozen = sample
			}
			return mapped, nil
		}
	}
	// Resolve the mount root, including macOS's /var and /tmp aliases.
	root, err := filepath.EvalSymlinks(h.MountPoint)
	if err != nil {
		return "", err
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
	live, frozen generationSample
	deviceID uint64
	archiveDeviceID uint64
}

// ArchiveDeviceID is the backing source volume device, not the transient
// read-only snapshot mount device. Only the archiver uses this for stored
// metadata; Stat, Lstat, and descriptor verification retain raw st_dev.
func (f *snapshotFile) ArchiveDeviceID() uint64 {return f.archiveDeviceID}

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

// ArchiveOnlyAncestor reports whether a path is a structural ancestor of the
// selected volume rather than a directory inside that snapshot. Only callers
// creating synthetic archive directories (never actual source leaves) may
// use this information. No live metadata is needed.
func (s *SnapshotFS) ArchiveOnlyAncestor(name string) bool {
	abs, err := s.FS.Abs(name)
	if err != nil { return false }
	abs = filepath.Clean(abs)
	vol := filepath.Clean(s.Handle.VolumePath)
	if abs == vol { return false }
	rel, err := filepath.Rel(abs, vol)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		s.Handle.ResolveSnapshotPath(abs) == abs
}

// MetadataPath resolves metadata-only platform filters against the immutable
// source. Never pass a live pathname to a snapshot-specific exclusion filter.
func (s *SnapshotFS) MetadataPath(name string) (string, error) {
	// Keep the pre-existing live Lstat validation for exclusions. A successful
	// no-follow-any identity query already establishes the frozen device,
	// so the additional Lstat formerly issued for metadata-only filters
	// is redundant. Do not cache live or frozen samples across calls.
	checked := &snapshotFile{deviceID: s.Handle.deviceID, archiveDeviceID: s.Handle.sourceDeviceID}
	p, err := s.resolveChecked(name, true, checked, false)
	if err != nil {
		return "", err
	}
	if checked.frozen.device == s.Handle.deviceID && checked.frozen.inode != 0 {
		return p, nil
	}
	// Ambiguous, missing, symlinked or unsupported lookup: retain the
	// existing independent check of the resolved path before filtering.
	fi, err := s.FS.Lstat(p)
	if err != nil {
		return "", err
	}
	if fi.DeviceID != s.Handle.deviceID {
		return "", fmt.Errorf("apfs: metadata outside snapshot")
	}
	return p, nil
}

func (s *SnapshotFS) OpenFile(name string, flag int, metadataOnly bool) (fs.File, error) {
	checked := &snapshotFile{deviceID: s.Handle.deviceID, archiveDeviceID: s.Handle.sourceDeviceID}
	resolved, err := s.resolveChecked(name, flag&fs.O_NOFOLLOW != 0, checked, true)
	if err != nil {
		return nil, err
	}
	file, err := s.FS.OpenFile(resolved, flag, metadataOnly)
	if err != nil {
		return nil, err
	}
	checked.File = file
	if _, err := checked.Stat(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return checked, nil
}

func (s *SnapshotFS) Lstat(name string) (*fs.ExtendedFileInfo, error) {
	resolved, err := s.resolveChecked(name, true, nil, false)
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
	UUID string `json:"uuid,omitempty"`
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

	ids, err := listSnapshotUUIDs(ctx, volumePath)
	if err != nil { return nil, err }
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
			UUID:       ids[line],
			Name:       line,
			DateStamp:  stamp,
			VolumePath: volumePath,
		}
		if stamp != "" && info.UUID != "" {
			for _, base := range []string{mountBaseDir, fallbackMountBase()} {
				mp := filepath.Join(base, snapshotMountName(stamp,info.UUID))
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
		removed, err := cleanupVerifiedMount(ctx,info)
		if err != nil { return cleaned,err }
		if removed { cleaned=append(cleaned,info.Name) }
	}
	return cleaned, nil
}

func cleanupVerifiedMount(ctx context.Context, info LocalSnapshotInfo) (bool,error) {
	if info.UUID=="" || filepath.Base(info.MountPoint)!=snapshotMountName(info.DateStamp,info.UUID) {return false,nil}
	if err:=ensurePrivateMountBase(filepath.Dir(info.MountPoint));err!=nil {return false,err}
	lock,err:=lockfile.Acquire(info.MountPoint+".lock")
	if err!=nil {return false,nil} // active or unprovable ownership: do not unmount
	defer lock.Close()
	if !isMounted(info.MountPoint) {return false,nil}
	ids,err:=listSnapshotUUIDs(ctx,info.VolumePath)
	if err!=nil {return false,err}
	if err:=verifyPersistentSnapshot(ids,info.Name,info.UUID);err!=nil {return false,err}
	var mounted,live syscall.Statfs_t
	if err:=syscall.Statfs(info.MountPoint,&mounted);err!=nil {return false,err}
	if err:=syscall.Statfs(info.VolumePath,&live);err!=nil {return false,err}
	if err:=verifySnapshotMount(mounted,info.MountPoint,info.Name,statfsString(live.Mntfromname[:]));err!=nil {return false,err}
	if err:=unmountSnapshot(info.MountPoint);err!=nil {return false,err}
	return true,os.Remove(info.MountPoint)
}
