package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/sync/errgroup"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/debug"
	"github.com/restic/restic/internal/errors"
	"github.com/restic/restic/internal/filter"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/global"
	"github.com/restic/restic/internal/macos"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	"github.com/restic/restic/internal/textfile"
	"github.com/restic/restic/internal/ui"
	"github.com/restic/restic/internal/ui/backup"
)

func newBackupCommand(globalOptions *global.Options) *cobra.Command {
	var opts BackupOptions

	cmd := &cobra.Command{
		Use:   "backup [flags] [FILE/DIR] ...",
		Short: "Create a new backup of files and/or directories",
		Long: `
The "backup" command creates a new snapshot and saves the files and directories
given as the arguments.

EXIT STATUS
===========

Exit status is 0 if the command was successful.
Exit status is 1 if there was a fatal error (no snapshot created).
Exit status is 3 if some source data could not be read (incomplete snapshot created).
Exit status is 10 if the repository does not exist.
Exit status is 11 if the repository is already locked.
Exit status is 12 if the password is incorrect.
`,
		PreRunE: func(_ *cobra.Command, _ []string) error {
			return opts.Finalize()
		},
		GroupID:           cmdGroupDefault,
		DisableAutoGenTag: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runBackup(cmd.Context(), opts, *globalOptions, globalOptions.Term, args)
		},
	}

	opts.AddFlags(cmd.Flags())
	return cmd
}

// BackupOptions bundles all options for the backup command.
type BackupOptions struct {
	filter.ExcludePatternOptions

	Parent            string
	GroupBy           data.SnapshotGroupByOptions
	Force             bool
	ExcludeOtherFS    bool
	ExcludeIfPresent  []string
	ExcludeCaches     bool
	ExcludeLargerThan string
	ExcludeCloudFiles bool
	Stdin             bool
	StdinFilename     string
	StdinCommand      bool
	Tags              data.TagLists
	Host              string
	FilesFrom         []string
	FilesFromVerbatim []string
	FilesFromRaw      []string
	TimeStamp         string
	WithAtime         bool
	IgnoreInode       bool
	IgnoreCtime       bool
	UseFsSnapshot     bool
	DryRun            bool
	ReadConcurrency   uint
	NoScan            bool
	SkipIfUnchanged   bool

	// macOS 12 APFS, FSEvents, Resumable Backup & Storage Profile options
	APFSSnapshotVolume    string
	KeepAPFSSnapshotOnErr bool
	UseFSEvents           bool
	FSEventsBootstrap     bool
	FSEventsBootstrapWAL  string
	DisableMetadataCache bool
	IndexCacheSizeMiB uint32
	FSEventsSocket        string
	FSEventsAutoStart     bool
	Resume                bool
	ResumeJournalPath     string
	RequireResume         bool
	APFSSparse            bool
	APFSCloneDedupe       bool
	APFSSnapshotDiff      bool
	APFSNativeDiff        bool
	APFSReplicationDiff   bool
	APFSIndexed           bool
	StorageProfile        string
	ExcludeTMExcluded     bool
	PreventSleep          bool
	PauseOnBattery        bool
	KeychainService       string
	Notify                bool

	// The implicit cache exclusion is part of the effective selection.
	cacheExclusionBase string
	readConcurrencyFlag *pflag.Flag
}

func (opts *BackupOptions) AddFlags(f *pflag.FlagSet) {
	f.StringVar(&opts.Parent, "parent", "", "use this parent `snapshot` (default: latest snapshot in the group determined by --group-by and not newer than the timestamp determined by --time)")
	opts.GroupBy = data.SnapshotGroupByOptions{Host: true, Path: true}
	f.VarP(&opts.GroupBy, "group-by", "g", "`group` snapshots by host, paths and/or tags, separated by comma (disable grouping with '')")
	f.BoolVarP(&opts.Force, "force", "f", false, `force re-reading the source files/directories (overrides the "parent" flag)`)

	opts.ExcludePatternOptions.Add(f)

	f.BoolVarP(&opts.ExcludeOtherFS, "one-file-system", "x", false, "exclude other file systems, don't cross filesystem boundaries and subvolumes")
	f.StringArrayVar(&opts.ExcludeIfPresent, "exclude-if-present", nil, "takes `filename[:header]`, exclude contents of directories containing filename (except filename itself) if header of that file is as provided (can be specified multiple times)")
	f.BoolVar(&opts.ExcludeCaches, "exclude-caches", false, `excludes cache directories that are marked with a CACHEDIR.TAG file. See https://bford.info/cachedir/ for the Cache Directory Tagging Standard`)
	f.StringVar(&opts.ExcludeLargerThan, "exclude-larger-than", "", "max `size` of the files to be backed up (allowed suffixes: k/K, m/M, g/G, t/T)")
	f.BoolVar(&opts.Stdin, "stdin", false, "read backup from stdin")
	f.StringVar(&opts.StdinFilename, "stdin-filename", "stdin", "`filename` to use when reading from stdin")
	f.BoolVar(&opts.StdinCommand, "stdin-from-command", false, "interpret arguments as command to execute and store its stdout")
	f.Var(&opts.Tags, "tag", "add `tags` for the new snapshot in the format `tag[,tag,...]` (can be specified multiple times)")
	f.UintVar(&opts.ReadConcurrency, "read-concurrency", 0, "read `n` files concurrently (default: $RESTIC_READ_CONCURRENCY or 2)")
	f.StringVarP(&opts.Host, "host", "H", "", "set the `hostname` for the snapshot manually (default: $RESTIC_HOST). To prevent an expensive rescan use the \"parent\" flag")
	f.StringVar(&opts.Host, "hostname", "", "set the `hostname` for the snapshot manually")
	err := f.MarkDeprecated("hostname", "use --host")
	if err != nil {
		// MarkDeprecated only returns an error when the flag could not be found
		panic(err)
	}
	f.StringArrayVar(&opts.FilesFrom, "files-from", nil, "read the files to backup from `file` (can be combined with file args; can be specified multiple times)")
	f.StringArrayVar(&opts.FilesFromVerbatim, "files-from-verbatim", nil, "read the files to backup from `file` (can be combined with file args; can be specified multiple times)")
	f.StringArrayVar(&opts.FilesFromRaw, "files-from-raw", nil, "read the files to backup from `file` (can be combined with file args; can be specified multiple times)")
	f.StringVar(&opts.TimeStamp, "time", "", "`time` of the backup (ex. '2012-11-01 22:08:41') (default: now)")
	f.BoolVar(&opts.WithAtime, "with-atime", false, "store the atime for all files and directories")
	f.BoolVar(&opts.IgnoreInode, "ignore-inode", false, "ignore inode number and ctime changes when checking for modified files (default: $RESTIC_IGNORE_INODE or false)")
	f.BoolVar(&opts.IgnoreCtime, "ignore-ctime", false, "ignore ctime changes when checking for modified files (default: $RESTIC_IGNORE_CTIME or false)")
	f.BoolVarP(&opts.DryRun, "dry-run", "n", false, "do not upload or write any data, just show what would be done")
	f.BoolVar(&opts.NoScan, "no-scan", false, "do not run scanner to estimate size of backup")
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		f.BoolVar(&opts.UseFsSnapshot, "use-fs-snapshot", false, "use filesystem snapshot (Windows VSS or macOS 12 APFS tmutil localsnapshot)")
		f.BoolVar(&opts.ExcludeCloudFiles, "exclude-cloud-files", false, "excludes online-only cloud files (such as OneDrive, iCloud drive, …)")
	}
	if runtime.GOOS == "darwin" {
		f.StringVar(&opts.APFSSnapshotVolume, "apfs-snapshot-volume", apfs.DefaultDataVolume, "APFS volume for tmutil localsnapshot (default: /System/Volumes/Data)")
		f.BoolVar(&opts.KeepAPFSSnapshotOnErr, "keep-apfs-snapshot-on-error", true, "retain pinned APFS snapshot on interruption so --resume can continue without restarting")
		f.BoolVar(&opts.UseFSEvents, "use-fsevents", false, "accelerate incremental backups with FSEvents (open or mapped writes may be reported late, use --force for a full reread)")
		f.BoolVar(&opts.FSEventsBootstrap, "fsevents-bootstrap", false, "on the first Data volume scan, trust matching parent file metadata while walking every directory")
		f.StringVar(&opts.FSEventsBootstrapWAL, "fsevents-bootstrap-wal", "", "use historical Data events to veto individual file reuse during --fsevents-bootstrap (requires explicit --parent and --resume=false)")
		f.BoolVar(&opts.DisableMetadataCache, "no-apfs-metadata-cache", false, "disable encrypted backup tree, summary and reference caches")
		f.StringVar(&opts.FSEventsSocket, "fsevents-socket", fsevents.DefaultUserSocketPath(), "Unix domain socket path for restic fseventsd")
		f.BoolVar(&opts.FSEventsAutoStart, "fsevents-autostart", true, "automatically start a detached restic fseventsd background daemon if not running when --use-fsevents is enabled")
		f.BoolVar(&opts.APFSSparse, "apfs-sparse", true, "skip APFS sparse zero holes via SEEK_DATA/SEEK_HOLE without hashing or uploading zeros")
		f.BoolVar(&opts.APFSCloneDedupe, "apfs-clone-dedupe", true, "reuse chunk IDs for APFS clone extents after logical SHA-256 verification")
		f.BoolVar(&opts.APFSIndexed, "apfs-indexed-replication", false, "independent indexed APFS backup (ARM64 builds 21G651 (Monterey pilot), 24H241/25G342 only, dedicated mount or Data with explicit mount/cache exclusions, --resume=false, private API reads volume-wide changes)")
		f.BoolVar(&opts.APFSReplicationDiff, "apfs-replication-diff", false, "experimental APFS stream checks during a guarded full walk, optionally with --apfs-native-diff (private, reads volume-wide changes)")
		f.BoolVar(&opts.APFSNativeDiff, "apfs-native-diff", false, "use experimental native APFS change IDs during a full directory walk on supported macOS builds")
		f.BoolVar(&opts.APFSSnapshotDiff,"apfs-snapshot-diff",false,"compare prior and current APFS snapshots locally when event history cannot certify changes; cache authenticated repository trees locally")
		f.BoolVar(&opts.ExcludeTMExcluded, "exclude-tm-excluded", true, "honor macOS Time Machine exclusion xattrs (com.apple.metadata:com_apple_backup_excludeItem)")
		f.BoolVar(&opts.PreventSleep, "prevent-sleep", true, "acquire IOKit IOPMAssertion to prevent macOS idle sleep during backup")
		f.BoolVar(&opts.PauseOnBattery, "pause-on-battery", false, "defer or pause scheduled backup when Mac is running on battery power")
		f.StringVar(&opts.KeychainService, "keychain-service", "", "read repository password from macOS Keychain service name")
		f.BoolVar(&opts.Notify, "notify", false, "send a macOS Notification Center alert when backup finishes or fails")
	}
	f.BoolVar(&opts.Resume, "resume", true, "resume interrupted full or incremental backups using the local WAL checkpoint journal")
	f.BoolVar(&opts.RequireResume, "require-resume", false, "require a compatible APFS checkpoint and retain its journal and mounted snapshot even after success")
	f.StringVar(&opts.ResumeJournalPath, "resume-journal", "", "override path to resumable backup checkpoint WAL")
	f.Uint32Var(&opts.IndexCacheSizeMiB, "index-cache-size", 0, "replace cached JSON indexes with up to `MiB` of encrypted binary indexes (0 disables)")
	f.StringVar(&opts.StorageProfile, "storage-profile", "auto", "optimize pack size, workers, and retry backoff for measured remote profile (auto|box|onedriveb|none)")
	f.BoolVar(&opts.SkipIfUnchanged, "skip-if-unchanged", false, "skip snapshot creation if identical to parent snapshot")

	opts.readConcurrencyFlag = f.Lookup("read-concurrency")

	// parse read inode and ctime from env, on error the default value will be used
	opts.IgnoreInode, _ = strconv.ParseBool(os.Getenv("RESTIC_IGNORE_INODE"))
	opts.IgnoreCtime, _ = strconv.ParseBool(os.Getenv("RESTIC_IGNORE_CTIME"))

	// parse host from env, if not exists or empty the default value will be used
	if host := os.Getenv("RESTIC_HOST"); host != "" {
		opts.Host = host
	}
}

func (opts *BackupOptions) Finalize() error {
	if envVal := os.Getenv("RESTIC_READ_CONCURRENCY"); envVal != "" && !opts.readConcurrencyFlag.Changed {
		n, err := strconv.ParseUint(envVal, 10, 32)
		if err != nil {
			return errors.Fatalf("invalid value for RESTIC_READ_CONCURRENCY %q: %v", envVal, err)
		}
		opts.ReadConcurrency = uint(n)
	}
	if opts.Host == "" {
		hostname, err := os.Hostname()
		if err != nil {
			debug.Log("os.Hostname() returned err: %v", err)
			return nil
		}
		opts.Host = hostname
	}
	return nil
}

var backupFSTestHook func(fs fs.FS) fs.FS

// ErrInvalidSourceData is used to report an incomplete backup
var ErrInvalidSourceData = errors.New("at least one source file could not be read")

// ErrNoSourceData is used to report that no source data was found
var ErrNoSourceData = errors.Fatal("all source directories/files do not exist")

// filterExisting returns the items that exist and can be accessed. It returns
// ErrNoSourceData if none remain, or ErrInvalidSourceData if some were skipped.
func filterExisting(items []string, warnf func(msg string, args ...any)) (result []string, err error) {
	for _, item := range items {
		_, err := fs.Lstat(item)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				warnf("%v does not exist, skipping\n", ui.Quote(item))
			} else {
				warnf("%v cannot be accessed, skipping\n", ui.Quote(item))
			}
			continue
		}

		result = append(result, item)
	}

	if len(result) == 0 {
		return nil, ErrNoSourceData
	} else if len(result) < len(items) {
		return result, ErrInvalidSourceData
	}

	return result, nil
}

// readLines reads all lines from the named file and returns them as a
// string slice.
//
// If filename is empty, readPatternsFromFile returns an empty slice.
// If filename is a dash (-), readPatternsFromFile will read the lines from the
// standard input.
func readLines(filename string, stdin io.ReadCloser) ([]string, error) {
	if filename == "" {
		return nil, nil
	}

	var (
		data []byte
		err  error
	)

	if filename == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = textfile.Read(filename)
	}

	if err != nil {
		return nil, err
	}

	var lines []string

	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

// readFilenamesFromFileRaw reads a list of filenames from the given file,
// or stdin if filename is "-". Each filename is terminated by a zero byte,
// which is stripped off.
func readFilenamesFromFileRaw(filename string, stdin io.ReadCloser) (names []string, err error) {
	f := stdin
	if filename != "-" {
		if f, err = os.Open(filename); err != nil {
			return nil, err
		}
	}

	names, err = readFilenamesRaw(f)
	if err != nil {
		// ignore subsequent errors
		_ = f.Close()
		return nil, err
	}

	err = f.Close()
	if err != nil {
		return nil, err
	}

	return names, nil
}

func readFilenamesRaw(r io.Reader) (names []string, err error) {
	br := bufio.NewReader(r)
	for {
		name, err := br.ReadString(0)
		switch err {
		case nil:
		case io.EOF:
			if name == "" {
				return names, nil
			}
			return nil, errors.Fatal("--files-from-raw: trailing zero byte missing")
		default:
			return nil, err
		}

		name = name[:len(name)-1]
		if name == "" {
			// The empty filename is never valid. Handle this now to
			// prevent downstream code from erroneously backing up
			// filepath.Clean("") == ".".
			return nil, errors.Fatal("--files-from-raw: empty filename in listing")
		}
		names = append(names, name)
	}
}

func (opts BackupOptions) canResume() bool {
	return runtime.GOOS == "darwin" && opts.UseFsSnapshot && opts.Resume && !opts.DryRun && !opts.Stdin && !opts.StdinCommand
}

// Check returns an error when an invalid combination of options was set.
func (opts BackupOptions) Check(gopts global.Options, args []string) error {
	if opts.APFSIndexed {
		if err := checkIndexedOptions(opts, args); err != nil {
			return err
		}
	}
	if opts.APFSReplicationDiff {
		if validateNativeOptions(opts) != nil || runtime.GOOS != "darwin" {
			return errors.Fatal("--apfs-replication-diff requires --use-fs-snapshot --one-file-system and strict Data volume identity, optionally with --apfs-native-diff")
		}
	}
	if opts.APFSNativeDiff {
		if err := validateNativeOptions(opts); err != nil {
			return err
		}
		if err := apfs.NativeSupported(); err != nil {
			return errors.Fatal(err.Error())
		}
	}
	if opts.FSEventsBootstrapWAL != "" && (!opts.FSEventsBootstrap || opts.Resume || opts.ResumeJournalPath != "" || opts.APFSSnapshotDiff || opts.Parent == "" || opts.Parent == "latest" || !useDataEvents(opts, args, "") || len(opts.FilesFrom)+len(opts.FilesFromRaw)+len(opts.FilesFromVerbatim) != 0) {
		return errors.Fatal("--fsevents-bootstrap-wal requires --fsevents-bootstrap, explicit --parent ID, --resume=false and only the Data volume without snapshot diff")
	}
	if opts.FSEventsBootstrap && (!opts.UseFSEvents || !opts.UseFsSnapshot || !opts.ExcludeOtherFS || opts.IgnoreInode || opts.IgnoreCtime || opts.Force || opts.WithAtime || opts.RequireResume) {
		return errors.Fatal("--fsevents-bootstrap requires --use-fsevents --use-fs-snapshot --one-file-system and strict file identity checks without --force, --with-atime or --require-resume")
	}
	if opts.RequireResume && !opts.canResume() {
		return errors.Fatal("--require-resume needs an APFS snapshot backup with --resume enabled and without --dry-run")
	}
	if opts.APFSSnapshotDiff && (!opts.UseFsSnapshot || opts.Stdin || opts.StdinCommand) {
		return errors.Fatal("--apfs-snapshot-diff requires an APFS filesystem snapshot and file or directory targets")
	}
	if gopts.Password == "" && !gopts.InsecureNoPassword {
		if opts.Stdin {
			return errors.Fatal("cannot read both password and data from stdin")
		}

		filesFrom := append(append(opts.FilesFrom, opts.FilesFromVerbatim...), opts.FilesFromRaw...)
		if slices.Contains(filesFrom, "-") {
			return errors.Fatal("unable to read password from stdin when data is to be read from stdin, use --password-file or $RESTIC_PASSWORD")
		}
	}

	if opts.Stdin || opts.StdinCommand {
		if len(opts.FilesFrom) > 0 {
			return errors.Fatal("--stdin and --files-from cannot be used together")
		}
		if len(opts.FilesFromVerbatim) > 0 {
			return errors.Fatal("--stdin and --files-from-verbatim cannot be used together")
		}
		if len(opts.FilesFromRaw) > 0 {
			return errors.Fatal("--stdin and --files-from-raw cannot be used together")
		}

		if len(args) > 0 && !opts.StdinCommand {
			return errors.Fatal("--stdin was specified and files/dirs were listed as arguments")
		}
	}

	return nil
}

// collectRejectByNameFuncs returns a list of all functions which may reject data
// from being saved in a snapshot based on path only
func collectRejectByNameFuncs(opts BackupOptions, repo *repository.Repository, warnf func(msg string, args ...any)) (fs []archiver.RejectByNameFunc, err error) {
	// exclude restic cache
	if repo.Cache() != nil {
		f, err := rejectResticCache(repo)
		if err != nil {
			return nil, err
		}

		fs = append(fs, f)
	}

	fsPatterns, err := opts.ExcludePatternOptions.CollectPatterns(warnf)
	if err != nil {
		return nil, err
	}
	for _, pat := range fsPatterns {
		fs = append(fs, archiver.RejectByNameFunc(pat))
	}

	return fs, nil
}

// collectRejectFuncs returns a list of all functions which may reject data
// from being saved in a snapshot based on path and file info
func collectRejectFuncs(opts BackupOptions, targets []string, source fs.FS, warnf func(msg string, args ...any), coverage *fsevents.DataCoverage) (funcs []archiver.RejectFunc, err error) {
	// allowed devices
	if opts.ExcludeOtherFS && !opts.Stdin && !opts.StdinCommand {
		f, err := archiver.RejectByDevice(targets, source)
		if err != nil {
			return nil, err
		}
		funcs = append(funcs, f)
	}

	if len(opts.ExcludeLargerThan) != 0 && !opts.Stdin && !opts.StdinCommand {
		maxSize, err := ui.ParseBytes(opts.ExcludeLargerThan)
		if err != nil {
			return nil, err
		}

		f, err := archiver.RejectBySize(maxSize)
		if err != nil {
			return nil, err
		}
		funcs = append(funcs, f)
	}

	if opts.ExcludeCloudFiles && !opts.Stdin && !opts.StdinCommand {
		f, err := archiver.RejectCloudFiles(warnf)
		if err != nil {
			return nil, err
		}
		funcs = append(funcs, func(item string, fi *fs.ExtendedFileInfo, source fs.FS) bool {
			rejected := f(item, fi, source)
			if rejected {
				coverage.RecheckParent(item)
			}
			return rejected
		})
	}

	if opts.ExcludeCaches {
		opts.ExcludeIfPresent = append(opts.ExcludeIfPresent, "CACHEDIR.TAG:Signature: 8a477f597d28d172789f06886806bc55")
	}

	markerFilter := archiver.RejectIfPresentObserved
	if _, ok := source.(*apfs.SnapshotFS); ok {
		markerFilter = archiver.RejectIfPresentOnSnapshot
	}
	for _, spec := range opts.ExcludeIfPresent {
		f, err := markerFilter(spec, warnf, coverage.RecheckCache)
		if err != nil {
			return nil, err
		}

		funcs = append(funcs, f)
	}

	return funcs, nil
}

// collectTargets returns a list of target files/dirs from several sources.
func collectTargets(opts BackupOptions, args []string, warnf func(msg string, args ...any), stdin io.ReadCloser) (targets []string, err error) {
	if opts.Stdin || opts.StdinCommand {
		return nil, nil
	}

	for _, file := range opts.FilesFrom {
		fromfile, err := readLines(file, stdin)
		if err != nil {
			return nil, err
		}

		// expand wildcards
		for _, line := range fromfile {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' { // '#' marks a comment.
				continue
			}

			var expanded []string
			expanded, err := filepath.Glob(line)
			if err != nil {
				return nil, fmt.Errorf("pattern: %q: %w", line, err)
			}
			if len(expanded) == 0 {
				warnf("pattern %q does not match any files, skipping\n", line)
			}
			targets = append(targets, expanded...)
		}
	}

	for _, file := range opts.FilesFromVerbatim {
		fromfile, err := readLines(file, stdin)
		if err != nil {
			return nil, err
		}
		for _, line := range fromfile {
			if line == "" {
				continue
			}
			targets = append(targets, line)
		}
	}

	for _, file := range opts.FilesFromRaw {
		fromfile, err := readFilenamesFromFileRaw(file, stdin)
		if err != nil {
			return nil, err
		}
		targets = append(targets, fromfile...)
	}

	// Merge args into files-from so we can reuse the normal args checks
	// and have the ability to use both files-from and args at the same time.
	targets = append(targets, args...)
	if len(targets) == 0 && !opts.Stdin {
		return nil, errors.Fatal("nothing to backup, please specify source files/dirs")
	}

	return filterExisting(targets, warnf)
}

// parent returns the ID of the parent snapshot. If there is none, nil is
// returned.
func findParentSnapshot(ctx context.Context, repo restic.ListerLoaderUnpacked, opts BackupOptions, targets []string, timeStampLimit time.Time) (*data.Snapshot, error) {
	if opts.Force {
		return nil, nil
	}

	snName := opts.Parent
	if snName == "" {
		snName = "latest"
	}
	f := data.SnapshotFilter{TimestampLimit: timeStampLimit}
	if opts.GroupBy.Host {
		f.Hosts = []string{opts.Host}
	}
	if opts.GroupBy.Path {
		f.Paths = targets
	}
	if opts.GroupBy.Tag {
		f.Tags = []data.TagList{opts.Tags.Flatten()}
	}

	sn, _, err := f.FindLatest(ctx, repo, repo, snName)
	// Snapshot not found is ok if no explicit parent was set
	if opts.Parent == "" && errors.Is(err, data.ErrNoSnapshotFound) {
		err = nil
	}
	return sn, err
}

func runBackup(ctx context.Context, opts BackupOptions, gopts global.Options, term ui.Terminal, args []string) error {
	// Use the same explicit environment override for source state as for the
	// ordinary repository cache. An explicit --cache-dir still wins.
	if gopts.CacheDir == "" { gopts.CacheDir = cache.EnvDir() }
	var vsscfg fs.VSSConfig
	var err error

	var printer backup.ProgressPrinter
	if gopts.JSON {
		printer = backup.NewJSONProgress(term, gopts.Verbosity)
	} else {
		printer = backup.NewTextProgress(term, gopts.Verbosity)
	}
	if runtime.GOOS == "windows" {
		if vsscfg, err = fs.ParseVSSConfig(gopts.Extended); err != nil {
			return err
		}
	}

	err = opts.Check(gopts, args)
	if err != nil {
		return err
	}

	var success atomic.Bool
	success.Store(true)
	targets, err := collectTargets(opts, args, printer.E, term.InputRaw())
	if err != nil {
		if errors.Is(err, ErrInvalidSourceData) {
			success.Store(false)
		} else {
			return err
		}
	}

	timeStamp := time.Now()
	backupStart := timeStamp
	if opts.TimeStamp != "" {
		timeStamp, err = ui.ParseTime(opts.TimeStamp)
		if err != nil {
			return errors.Fatalf("error in time option: %v", err)
		}
	}

	// Resolve empirical Box / OneDriveB storage profile BEFORE opening the repository so
	// target pack size (32 MiB for Box, 64 MiB for OneDriveB) is applied to repository.New().
	storageProfile, pErr := repository.ResolveStorageProfile(opts.StorageProfile, gopts.Repo)
	if pErr != nil {
		return pErr
	}
	if storageProfile != nil && gopts.PackSize == 0 {
		gopts.PackSize = storageProfile.PackSizeMiB
	}

	// macOS Keychain password lookup before opening repository.
	if runtime.GOOS == "darwin" && opts.KeychainService != "" && gopts.Password == "" {
		pw, kErr := macos.LookupKeychainPassword(opts.KeychainService, "")
		if kErr != nil {
			return kErr
		}
		gopts.Password = pw
	}

	if gopts.Verbosity >= 2 && !gopts.JSON {
		printer.P("open repository")
	}

	ctx, repo, unlock, err := openWithAppendLock(ctx, gopts, opts.DryRun, printer)
	if err != nil {
		return err
	}
	defer unlock()
	if repo.Cache()!=nil {opts.cacheExclusionBase=repo.Cache().BaseDir()}
	if runtime.GOOS == "darwin" && opts.UseFsSnapshot && (opts.APFSSnapshotDiff || opts.APFSNativeDiff || opts.APFSReplicationDiff || opts.APFSIndexed || opts.UseFSEvents) && !opts.DryRun && !opts.DisableMetadataCache {
		if err := repo.EnableBackupTreeCache(); err != nil {
			printer.E("warning: local metadata cache unavailable: %v", err)
		}
		defer repo.CloseBackupTreeCache()
	}

	progressReporter := backup.NewProgress(printer, gopts.Quiet, gopts.JSON, term.CanUpdateStatus())
	defer progressReporter.Done()

	// Resolve --exclude-file / --iexclude-file contents once so filtering and FSEvents
	// selection fingerprinting operate on the exact same effective exclusion list.
	if err := opts.ExcludePatternOptions.ResolveFiles(); err != nil {
		return err
	}

	// rejectByNameFuncs collect functions that can reject items from the backup based on path only
	rejectByNameFuncs, err := collectRejectByNameFuncs(opts, repo, printer.E)
	if err != nil {
		return err
	}

	var indexed *indexedCLI
	if opts.APFSIndexed {
		if !success.Load() || len(targets) != 1 || targets[0] != args[0] {
			return errors.Fatal("indexed replication requires one complete canonical target")
		}
		reportIndexed := func(format string, args ...any) {
			if gopts.JSON {
				term.Print(ui.ToJSONString(map[string]string{
					"message_type": "apfs_indexed",
					"message":      strings.TrimSpace(fmt.Sprintf(format, args...)),
				}))
			} else if strings.HasPrefix(format, "indexed mode=") || strings.HasPrefix(format, "indexed committed ") || strings.HasPrefix(format, "indexed delta ") {
				printer.P(format, args...)
			} else {
				printer.E(format, args...)
			}
		}
		indexed, err = openIndexedCLI(repo, opts, targets, archiver.CombineRejectByNames(rejectByNameFuncs), reportIndexed)
		if err != nil {
			return err
		}
		defer indexed.close()
	}

	var parentSnapshot *data.Snapshot
	if !opts.Stdin {
		parentSnapshot, err = findParentSnapshot(ctx, repo, opts, targets, timeStamp)
		if err != nil {
			return err
		}

		if !gopts.JSON {
			if parentSnapshot != nil {
				printer.P("using parent snapshot %v\n", parentSnapshot.ID().Str())
			} else {
				printer.P("no parent snapshot found, will read all files\n")
			}
		}
	}

	var historicalHeader archiver.ResumeHeader
	if opts.FSEventsBootstrapWAL != "" {
		historicalHeader, err = archiver.ReadLegacyHeader(opts.FSEventsBootstrapWAL)
		if err != nil {
			return err
		}
		if !canBootstrapParent(opts, targets, parentSnapshot) || !strings.HasPrefix(parentSnapshot.ID().String(), opts.Parent) ||
			!historicalScopeMatches(historicalHeader, repo.Config().ID.String(), computeBackupSelectionFingerprint(opts, canonicalizeFSEventsTargets(targets), targets...), opts.Excludes, parentSnapshot) {
			return errors.Fatal("legacy WAL does not match the requested repository, backup selection or parent scope")
		}
	}

	if !gopts.JSON {
		printer.V("load index files")
	}

	if opts.IndexCacheSizeMiB > 0 && !opts.DryRun && repo.Cache() != nil {
		stats, loadErr := repo.LoadBackupIndex(ctx, printer, int64(opts.IndexCacheSizeMiB)<<20)
		if loadErr != nil {
			return loadErr
		}
		if stats.Warning != nil {
			printer.E("warning: compact index cache: %v\n", stats.Warning)
		}
		if !gopts.JSON {
			printer.V("compact index cache: %d hits, %d misses, %d stored, %.2f MiB", stats.Hits, stats.Misses, stats.Stored, float64(stats.Bytes)/(1<<20))
		}
	} else if err = repo.LoadIndex(ctx, printer); err != nil {
		return err
	}

	if storageProfile != nil && !gopts.JSON {
		printer.P("storage profile %q active: pack=%d MiB, put-workers=%d, get-workers=%d, coalesce-gap=%d KiB\n",
			storageProfile.Name, gopts.PackSize, storageProfile.UploadWorkers, storageProfile.DownloadWorkers, storageProfile.CoalesceMaxGapKiB)
	}

	// macOS 12 native preflight checks: battery guard, TCC Full Disk Access, and IOKit sleep assertion.
	if runtime.GOOS == "darwin" {
		if opts.PauseOnBattery && macos.IsOnBattery() {
			return errors.Fatal("backup deferred: Mac is currently running on battery power (--pause-on-battery)")
		}
		if ok, hint := macos.CheckFullDiskAccess(); !ok && !gopts.JSON {
			printer.E("Warning: %s\n", hint)
		}
		if opts.PreventSleep {
			if assertion, aErr := macos.PreventIdleSleep("restic macOS 12 backup in progress"); aErr == nil {
				defer assertion.Release()
			}
		}
	}

	// Open or resume crash-safe WAL checkpoint journal bound to an immutable APFS snapshot.
	// On a live mutable filesystem (--use-fs-snapshot=false), journal reuse is disabled so
	// post-interruption edits can never be silently discarded.
	var resumeJournal *archiver.ResumeJournal
	var resumeSnapName string
	var resumeSnapUUID string
	if opts.canResume() {
		repoIDStr := repo.Config().ID.String()
		selection := computeBackupSelectionFingerprint(opts, canonicalizeFSEventsTargets(targets), targets...)
		jPath := opts.ResumeJournalPath
		if jPath == "" {
			cache, err := os.UserCacheDir()
			if err != nil { return err }
			jPath = filepath.Join(cache, "restic", "resume", repoIDStr+"-"+selection+".wal")
		}
		openJournal := archiver.OpenResumeJournal
		if opts.RequireResume {
			openJournal = archiver.OpenExistingResumeJournal
		}
		if j, resumed, jErr := openJournal(jPath, archiver.ResumeHeader{
			RepoID:     repoIDStr,
			Selection:  selection,
			VolumePath: opts.APFSSnapshotVolume,
		}); jErr == nil {
			resumeJournal = j
			if resumed {
				resumeSnapName = j.Header.APFSSnapshotName
				resumeSnapUUID = j.Header.APFSSnapshotUUID
				if !gopts.JSON && j.Header.DirectoryStore == "" {
					printer.P("resume: restored checkpoint journal (%d files, %d packs committed, snapshot=%s)\n",
						j.FileCount(), len(j.Packs), resumeSnapName)
				}
			}
			defer func() {
				if resumeJournal != nil {
					if err := resumeJournal.FlushAndKeep(); err != nil {
						printer.E("warning: unable to flush resume checkpoint: %v\n", err)
					}
				}
			}()
		} else {
			return fmt.Errorf("unable to safely acquire resume journal: %w", jErr)
		}
	}

	targetFS := fs.NewLocal()
	var apfsHandle *apfs.SnapshotHandle
	var dataCoverage *fsevents.DataCoverage
	var dataBaseline fsevents.DataBaseline
	var bootstrapParent bool
	var bootstrapInvalidations *fsevents.DirtyPathIndex
	dataEvents := useDataEvents(opts, targets, resumeSnapName)
	var apfsCursorBound uint64
	var apfsCursorVolumeUUID string
	if runtime.GOOS == "darwin" && opts.UseFsSnapshot && !opts.Stdin && !opts.StdinCommand {
		// Capture a conservative FSEvents EventID BEFORE creating a fresh APFS snapshot so
		// the cursor saved on backup completion can never advance past the snapshot's state.
		var preSnapCursor uint64
		var preSnapVolUUID string
		if resumeSnapName == "" {
			if dataEvents {
				preSnapCursor = fsevents.DataEventID()
			} else {
				preSnapCursor = fsevents.GetCurrentEventID()
			}
			volProbe := opts.APFSSnapshotVolume
			if volProbe == "" && len(targets) > 0 {
				volProbe = targets[0]
			}
			if volProbe != "" {
				preSnapVolUUID, _ = fsevents.GetVolumeUUID(volProbe)
			}
		}

		apfsHandle, err = apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{
			VolumePath:      opts.APFSSnapshotVolume,
			ExistingName:    resumeSnapName,
			ExistingUUID:    resumeSnapUUID,
			KeepOnInterrupt: !opts.APFSIndexed && (opts.RequireResume || opts.KeepAPFSSnapshotOnErr),
			MessageHandler: func(msg string, args ...any) {
				if !gopts.JSON {
					printer.P(msg, args...)
				}
			},
		})
		if err != nil {
			return err
		}
		defer func() { _ = apfsHandle.Cleanup() }()

		if resumeSnapName != "" && resumeJournal != nil {
			// Resuming a pinned snapshot: use the EventID captured before that snapshot was
			// originally created (0 if absent, which suppresses saving a newer cursor).
			apfsCursorBound = resumeJournal.Header.FSEventsCursor
			apfsCursorVolumeUUID = resumeJournal.Header.FSEventsVolumeUUID
			// A parent selected before remounting this old source can be newer.
			// Avoid all parent reuse (including stat-based reuse) on resume.
			parentSnapshot = nil
		} else {
			apfsCursorBound = preSnapCursor
			apfsCursorVolumeUUID = preSnapVolUUID
			if resumeJournal != nil {
				if resumeJournal.Header.APFSSnapshotName == "" {
					if err := resumeJournal.SetAPFSSnapshotIdentity(apfsHandle.Name, apfsHandle.UUID); err != nil { return err }
				}
				if preSnapCursor > 0 {
					if err := resumeJournal.SetFSEventsBoundary(preSnapCursor, preSnapVolUUID); err != nil { return err }
				}
			}
		}
		if resumeJournal != nil {
			if err := resumeJournal.BindSnapshot(apfsHandle.Name, apfsHandle.UUID, apfsHandle.DeviceID()); err != nil { return err }
			if err := resumeJournal.EnableDirectoryCheckpoints(repo.Key(), resumeSnapName != ""); err != nil {
				return fmt.Errorf("cannot open directory checkpoints: %w", err)
			}
			if resumeJournal.HasDirectoryCheckpoints() && !gopts.JSON {
				if resumeSnapName != "" {
					printer.P("resume: restored checkpoint journal (authenticated directory checkpoints, snapshot=%s)\n", resumeSnapName)
				} else {
					printer.P("resume: authenticated directory checkpoints enabled\n")
				}
			}
		}
		view := apfs.NewSnapshotFS(targetFS, apfsHandle)
		view.CollectOwners = (opts.APFSIndexed || opts.APFSReplicationDiff) && resumeSnapName == ""
		targetFS = view
	}
	if runtime.GOOS == "windows" && opts.UseFsSnapshot {
		if err = fs.HasSufficientPrivilegesForVSS(); err != nil {
			return err
		}

		errorHandler := func(item string, err error) {
			_ = progressReporter.Error(item, err)
		}

		messageHandler := func(msg string, args ...any) {
			if !gopts.JSON {
				printer.P(msg, args...)
			}
		}

		localVss := fs.NewLocalVss(errorHandler, messageHandler, vsscfg)
		defer localVss.DeleteSnapshots()
		targetFS = localVss
	}

	// macOS FSEvents 4-mode incremental planning:
	//   1) live running restic fseventsd daemon (fine-grained file events)
	//   2) restarted/interrupted fseventsd recovery (uncommitted cursor / post-reboot HistoryDone)
	//   3) direct macOS /.fseventsd on-disk replay (coarse folder-level, anchored to a certified parent cursor)
	//   4) safe full stat-based scan fallback (UUID mismatch, wrapped/dropped events, stale snapshot, or --force)
	var fseventsClient *fsevents.Client
	var fseventsCursorPath string
	var fseventsPlan fsevents.ResolveResult
	var fseventsDirtyIndex *fsevents.DirtyPathIndex
	var fseventsSelection string
	var fseventsTargets []string
	var fseventsCoverageOK bool
	var snapshotDiffPath,snapshotDiffSelection,snapshotDiffVolume string
	var snapshotDiffTargets []string
	if runtime.GOOS == "darwin" && opts.UseFSEvents && !opts.Stdin && !opts.StdinCommand {
		canonicalTargets := canonicalizeFSEventsTargets(targets)
		fseventsTargets = canonicalTargets
		var coverageErr error
		if dataEvents {
			if apfsHandle == nil || apfsHandle.VolumePath != apfs.DefaultDataVolume || !slices.Equal(canonicalTargets, targets) {
				coverageErr = fmt.Errorf("unverified Data snapshot root")
			} else {
				dataCoverage, coverageErr = fsevents.InspectDataVolume()
			}
		} else {
			coverageErr = fsevents.ValidateSourceCoverage(canonicalTargets)
		}
		fseventsCoverageOK = coverageErr == nil
		if coverageErr != nil && !gopts.JSON { printer.P("fsevents: source coverage unavailable: %v\n",coverageErr) }
		fseventsSelection = computeBackupSelectionFingerprint(opts, canonicalTargets, targets...)
		repoIDStr := repo.Config().ID.String()
		cursorDir := gopts.CacheDir
		if cursorDir == "" {
			cache, cacheErr := os.UserCacheDir()
			if cacheErr != nil { return cacheErr }
			cursorDir = filepath.Join(cache, "restic", "fsevents")
		}
		fseventsCursorPath = filepath.Join(cursorDir, "restic-fsevents-cursor-"+repoIDStr+"-"+fseventsSelection+".json")
		var savedCursor fsevents.CursorState
		var missingBaseline bool
		if dataEvents {
			fseventsCursorPath = filepath.Join(cursorDir, "restic-data-events-"+repoIDStr+"-"+fseventsSelection+".enc")
			raw := repo.LoadDataBaseline(fseventsCursorPath, fseventsSelection)
			if opts.FSEventsBootstrap && raw == nil {
				_, err := os.Lstat(fseventsCursorPath)
				missingBaseline = os.IsNotExist(err)
			}
			if err := json.Unmarshal(raw, &dataBaseline); err != nil {
				dataBaseline = fsevents.DataBaseline{}
			}
		} else {
			fseventsClient = fsevents.NewClient(opts.FSEventsSocket)
			savedCursor = fsevents.LoadCursorState(fseventsCursorPath)
		}

		var parentID string
		var parentTime time.Time
		if parentSnapshot != nil {
			if parentSnapshot.ID() != nil {
				parentID = parentSnapshot.ID().String()
			}
			parentTime = parentSnapshot.Time
		}

		unsupportedPolicy := !dataEvents && (opts.ExcludeCloudFiles || len(opts.ExcludeIfPresent) > 0 || opts.ExcludeCaches)
		request := fsevents.ResolveRequest{
			Targets:           canonicalTargets,
			Selection:         fseventsSelection,
			HasParentSnapshot: parentSnapshot != nil,
			ParentSnapshotID:  parentID,
			ParentSnapshotAt:  parentTime,
			ForceFullScan:     opts.Force || resumeSnapName != "" || opts.WithAtime || !fseventsCoverageOK || unsupportedPolicy,
			SnapshotSource:    apfsHandle != nil,
			SourceBoundary:    apfsCursorBound,
			SourceVolumeUUID:  apfsCursorVolumeUUID,
			SavedCursor:       savedCursor,
			AllowMetadataUpgrade: apfsHandle != nil && opts.FSEventsBootstrapWAL == "" && strictParentScope(opts, canonicalTargets, parentSnapshot),
		}
		if dataEvents {
			fseventsPlan = dataCoverage.ResolveDataVolume(ctx, request, dataBaseline, opts.ExcludeCaches)
			if (fseventsPlan.DirtyIndex != nil || fseventsPlan.ParentInvalidations != nil) && !dataCoverage.Unchanged(fseventsPlan.VolumeUUID) {
				fseventsCoverageOK = false
				apfsCursorBound = 0
			}
		} else {
			fseventsPlan = fsevents.ResolveIncrementalPlan(ctx, request, fsevents.DefaultResolverDeps(fseventsClient))
		}
		if apfsHandle != nil && (resumeSnapName != "" || apfsCursorVolumeUUID == "" || apfsCursorVolumeUUID != fseventsPlan.VolumeUUID) {
			// Never certify resumed or unidentifiable immutable sources.
			apfsCursorBound = 0
		}
		fsevents.ClampCursorForAPFSSnapshot(&fseventsPlan, apfsCursorBound, apfsHandle != nil)
		if !fseventsCoverageOK || unsupportedPolicy {
			// Dynamic policies or cross-volume sources cannot establish a
			// certified baseline without a stronger coverage proof.
			fseventsPlan.NextCursor=0
			fseventsPlan.ShouldCommitID=0
		}
		fseventsDirtyIndex = fseventsPlan.DirtyIndex
		if fseventsPlan.ParentInvalidations != nil {
			bootstrapParent = true
			bootstrapInvalidations = fseventsPlan.ParentInvalidations
		}
		if dataEvents && missingBaseline && fseventsCoverageOK && fseventsPlan.NextCursor != 0 &&
			fseventsDirtyIndex == nil && canBootstrapParent(opts, targets, parentSnapshot) {
			bootstrapParent = true
			fseventsPlan.Mode = fsevents.ModeParentScan
			fseventsPlan.Reason = "walking all directories and comparing individual files with the selected parent"
		}

		if opts.FSEventsBootstrapWAL != "" {
			if !bootstrapParent || historicalHeader.FSEventsVolumeUUID != fseventsPlan.VolumeUUID {
				return errors.Fatal("historical migration requires a matching volume and an eligible first parent scan")
			}
			bootstrapInvalidations, err = fsevents.HistoricalInvalidations(ctx, historicalHeader.StartedAt, fseventsPlan.VolumeUUID, apfsCursorBound)
			if err != nil {
				return fmt.Errorf("historical migration unavailable: %w", err)
			}
			if !dataCoverage.Unchanged(fseventsPlan.VolumeUUID) {
				return errors.Fatal("Data volume changed during historical replay")
			}
			fseventsPlan.Reason += fmt.Sprintf(", historical replay invalidated %d paths", bootstrapInvalidations.EntryCount())
		}

		if !gopts.JSON {
			printer.P("fsevents [%s]: %s\n", fseventsPlan.Mode, fseventsPlan.Reason)
		}
		if fseventsDirtyIndex != nil || bootstrapParent {
			const warning = "Open or memory-mapped files may have stale contents even after successful FSEvents replay or a metadata scan. For a directory walk disable --use-fsevents, --apfs-snapshot-diff and bootstrap options. For a full content reread start a new backup with --force --resume=false and no bootstrap options."
			if gopts.JSON {
				term.Error(ui.ToJSONString(map[string]string{"message_type": "warning", "message": warning}))
			} else {
				printer.E("warning: %s\n", warning)
			}
		}

		// If daemon wasn't running and --fsevents-autostart is enabled, start a detached
		// background daemon so subsequent incremental backups receive fine-grained file events.
		if !dataEvents && !fseventsPlan.UsedDaemon && opts.FSEventsAutoStart && !opts.DryRun {
			if started, sErr := fsevents.EnsureDaemonRunning(ctx, opts.FSEventsSocket, fsevents.DefaultUserJournalPath(), canonicalTargets); sErr == nil && started && !gopts.JSON {
				printer.P("fsevents: auto-started background daemon on %s (use `restic fseventsd install` for persistent launchd survival across reboots)\n", opts.FSEventsSocket)
			}
		}
	}

	var replication *replicationBackup
	var owners *apfs.OwnerIndex
	var native *nativeBackup
	var nativeChanged func(uint64) bool
	if opts.APFSReplicationDiff {
		if apfsHandle == nil { return errors.Fatal("replication requires an APFS snapshot") }
		if resumeSnapName == "" && !opts.DryRun {
			var reason error
			replication, reason = prepareReplication(ctx, opts, repo, apfsHandle, apfsCursorVolumeUUID, targets, parentSnapshot)
			if reason != nil {
				if err := apfsHandle.ValidateSource(ctx); err != nil { return err }
				printer.E("replication fallback: forced reread (%v)\n", reason)
			}
			if replication != nil {
				owners = replication.owners
				defer owners.Abort()
				if replication.changes != nil {
					if replication.native != nil {
						nativeChanged = replication.native.Contains
						if !gopts.JSON {
							printer.P("replication: same-pair native comparison, %d IDs in %d pages\n", replication.native.Count(), replication.native.Pages)
						}
					}
					if !gopts.JSON { printer.P("replication: guarded walk, %d IDs, %d stream bytes\n", replication.changes.Count(), replication.changes.Bytes) }
				} else if reason == nil && !gopts.JSON { printer.P("replication: full seed read\n") }
			}
		} else {
			printer.E("replication fallback: no parent reuse or mapping publication on resume or dry run\n")
		}
	}
	// Combined mode uses one authenticated parent and one borrowed APFS pair.
	if opts.APFSNativeDiff && !opts.APFSReplicationDiff && apfsHandle != nil && resumeSnapName == "" {
		var nativeChanges *apfs.NativeChanges
		native, nativeChanges, err = prepareNativeBackup(ctx, opts, repo, apfsHandle, apfsCursorVolumeUUID, targets, parentSnapshot)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if e := apfsHandle.ValidateSource(ctx); e != nil {
				return e
			}
			printer.E("warning: native APFS comparison unavailable, full read required (%v)\n", err)
		}
		if nativeChanges != nil {
			nativeChanged = nativeChanges.Contains
		}
		if !gopts.JSON {
			if nativeChanges == nil {
				printer.P("apfs [native]: full read required\n")
			} else {
				printer.P("apfs [native]: full directory walk, %d changed IDs in %d pages\n", nativeChanges.Count(), nativeChanges.Pages)
			}
		}
	}

	// A local APFS diff is a fallback, not a replacement for certified event history.
	// It can establish clean paths without downloading repository trees to compare
	// source metadata. Previous repository references are still checked by archiver.
	if apfsHandle!=nil && opts.APFSSnapshotDiff && resumeSnapName=="" && !opts.WithAtime && !opts.ExcludeCloudFiles && len(opts.ExcludeIfPresent)==0 && !opts.ExcludeCaches {
		snapshotDiffTargets=canonicalizeFSEventsTargets(targets)
		if fsevents.ValidateSourceCoverage(snapshotDiffTargets)==nil {
			snapshotDiffVolume=apfsCursorVolumeUUID
			snapshotDiffSelection=computeBackupSelectionFingerprint(opts,snapshotDiffTargets,targets...)
			cacheDir:=gopts.CacheDir
			if cacheDir=="" {if c,e:=os.UserCacheDir();e==nil{cacheDir=filepath.Join(c,"restic","apfs-diff")}}
			if cacheDir!="" && snapshotDiffVolume!="" {
				snapshotDiffPath=filepath.Join(cacheDir,"restic-apfs-diff-"+repo.Config().ID.String()+"-"+snapshotDiffSelection+".enc")
				if !opts.Force && !bootstrapParent && fseventsDirtyIndex==nil && parentSnapshot!=nil && parentSnapshot.ID()!=nil {
					var base fsevents.CursorState
					if err:=json.Unmarshal(repo.LoadAPFSDiffBaseline(snapshotDiffPath,snapshotDiffSelection),&base);err!=nil {base=fsevents.CursorState{}}
					if apfs.SnapshotDiffBaselineMatches(base,parentSnapshot.ID().String(),snapshotDiffSelection,snapshotDiffVolume) && base.APFSSnapshotUUID!=apfsHandle.UUID {
						old,e:=apfs.CreateOrResumeSnapshot(ctx,apfs.SnapshotConfig{VolumePath:apfsHandle.VolumePath,ExistingName:base.APFSSnapshotName,ExistingUUID:base.APFSSnapshotUUID, BorrowExisting:true})
						if e==nil {
							entries,diffErr:=apfs.CompareSnapshotViews(ctx,apfs.NewSnapshotFS(fs.NewLocal(),old),targetFS,targets,opts.WithAtime,archiver.CombineRejectByNames(rejectByNameFuncs))
							if diffErr == nil {
								diffErr = old.ValidateSource(ctx)
							}
							if closeErr:=old.Cleanup();closeErr!=nil {printer.E("warning: old APFS snapshot unmount: %v",closeErr)}
							if diffErr==nil && fsevents.ValidateSourceCoverage(snapshotDiffTargets)==nil {
								fseventsDirtyIndex=fsevents.NewDirtyPathIndex(entries)
								if !gopts.JSON {printer.P("apfs [snapshot-diff]: compared two local immutable snapshots (%d dirty entries)\n",len(entries))}
							}else if !gopts.JSON{printer.P("apfs: local diff unavailable, full read required (%v)\n",diffErr)}
						}else if !gopts.JSON{printer.P("apfs: previous snapshot unavailable, full read required (%v)\n",e)}
					}
				}
			}
		}
	}

	if opts.Stdin || opts.StdinCommand {
		if !gopts.JSON {
			printer.V("read data from stdin")
		}
		filename := path.Join("/", opts.StdinFilename)
		source := term.InputRaw()
		if opts.StdinCommand {
			source, err = fs.NewCommandReader(ctx, args, printer.E)
			if err != nil {
				return err
			}
		}
		targetFS, err = fs.NewReader(filename, source, fs.ReaderOptions{
			ModTime: timeStamp,
			Mode:    0644,
		})
		if err != nil {
			return fmt.Errorf("failed to backup from stdin: %w", err)
		}
		targets = []string{filename}
	}

	if backupFSTestHook != nil {
		targetFS = backupFSTestHook(targetFS)
	}

	// rejectFuncs collect functions that can reject items from the backup based on path and file info
	filterWarning := printer.E
	if indexed != nil {
		filterWarning = indexed.markerWarning
		if opts.ExcludeTMExcluded || opts.ExcludeCloudFiles {
			rejectByNameFuncs = append(rejectByNameFuncs, indexed.checkTM)
		}
	}
	rejectFuncs, err := collectRejectFuncs(opts, targets, targetFS, filterWarning, dataCoverage)
	if err != nil {
		return err
	}

	if indexed == nil {
		rejectByNameFuncs = appendMacFilters(rejectByNameFuncs, opts, targetFS, dataCoverage)
	}

	selectByNameFilter := archiver.CombineRejectByNames(rejectByNameFuncs)
	selectFilter := archiver.CombineRejects(rejectFuncs)

	wg, wgCtx := errgroup.WithContext(ctx)
	cancelCtx, cancel := context.WithCancel(wgCtx)
	defer cancel()

	if !opts.APFSIndexed && !opts.NoScan && fseventsDirtyIndex == nil && !(resumeSnapName != "" && resumeJournal.HasDirectoryCheckpoints()) {
		sc := archiver.NewScanner(targetFS)
		sc.SelectByName = selectByNameFilter
		sc.Select = selectFilter
		sc.Error = printer.ScannerError
		sc.Result = progressReporter.ReportTotal

		if !gopts.JSON {
			printer.V("start scan on %v", ui.QuoteSlice(targets))
		}
		wg.Go(func() error { return sc.Scan(cancelCtx, targets) })
	}

	var apfsCloneCache *apfs.CloneExtentCache
	if apfsHandle != nil && opts.APFSCloneDedupe && !opts.APFSIndexed {
		apfsCloneCache = apfs.NewCloneExtentCache()
		apfsCloneCache.SnapshotDevice = apfsHandle.DeviceID()
	}

	var referenceCache *archiver.ReferenceCache
	if apfsHandle != nil && !opts.DryRun && !opts.DisableMetadataCache && repo.Cache() != nil &&
		(resumeJournal.HasDirectoryCheckpoints() || repo.BackupSubtreeSummaryEnabled()) {
		var cacheErr error
		referenceCache, cacheErr = archiver.OpenReferenceCache(repo.Cache().BaseDir(), repo.Config(), repo.Key(), repo)
		if cacheErr != nil {
			printer.E("warning: reference cache unavailable: %v", cacheErr)
		} else if referenceCache != nil {
			defer func() {
				if err := referenceCache.Close(); err != nil {
					printer.E("warning: unable to save reference cache: %v", err)
				}
			}()
		}
	}

	arch := archiver.New(repo, targetFS, archiver.Options{
		ReadConcurrency:    opts.ReadConcurrency,
		// Extent maps can race allocation changes on a mutable source.
		APFSSparse:         apfsHandle != nil && opts.APFSSparse,
		APFSCloneCache:     apfsCloneCache,
		ResumeJournal:      resumeJournal,
		ReferenceCache:     referenceCache,
		FSEventsDirtyIndex: fseventsDirtyIndex,
		NativeChanged:      nativeChanged,
		ReplicationOwners:  owners,
		BootstrapParent:    bootstrapParent,
		BootstrapInvalidations: bootstrapInvalidations,
		ForceReadFiles:     opts.APFSIndexed || forceAPFSRead(opts, nativeChanged, replication) || (!bootstrapParent && runtime.GOOS == "darwin" && (opts.UseFSEvents || (apfsHandle != nil && opts.APFSSnapshotDiff)) && fseventsDirtyIndex == nil),
	})
	arch.SelectByName = selectByNameFilter
	arch.Select = selectFilter
	arch.WithAtime = opts.WithAtime

	arch.Error = func(item string, err error) error {
		success.Store(false)
		reterr := progressReporter.Error(item, err)
		// If we receive a fatal error during the execution of the snapshot,
		// we abort the snapshot.
		if reterr == nil && (opts.APFSIndexed || errors.IsFatal(err)) {
			reterr = err
		}
		return reterr
	}
	arch.CompleteItem = progressReporter.CompleteItem
	arch.StartFile = progressReporter.StartFile
	arch.CompleteBlob = progressReporter.CompleteBlob
	arch.CompleteSubtree = progressReporter.CompleteSubtree
	arch.ExcludedItem = progressReporter.ExcludedItem

	if opts.IgnoreInode {
		// --ignore-inode implies --ignore-ctime: on FUSE, the ctime is not
		// reliable either.
		arch.ChangeIgnoreFlags |= archiver.ChangeIgnoreCtime | archiver.ChangeIgnoreInode
	}
	if opts.IgnoreCtime {
		arch.ChangeIgnoreFlags |= archiver.ChangeIgnoreCtime
	}

	snapshotOpts := archiver.SnapshotOptions{
		Excludes:        opts.Excludes,
		Tags:            opts.Tags.Flatten(),
		BackupStart:     backupStart,
		Time:            timeStamp,
		Hostname:        opts.Host,
		ParentSnapshot:  parentSnapshot,
		ProgramVersion:  "restic " + global.Version,
		SkipIfUnchanged: opts.SkipIfUnchanged,
	}
	if apfsHandle != nil {
		snapshotOpts.ValidateSource = apfsHandle.ValidateSource
	}

	if !gopts.JSON {
		printer.V("start backup on %v", ui.QuoteSlice(targets))
	}
	var id restic.ID
	var summary *archiver.Summary
	if indexed != nil {
		id, summary, err = indexed.run(ctx, arch, targets, snapshotOpts, apfsHandle, apfsCursorVolumeUUID)
	} else {
		_, id, summary, err = arch.Snapshot(ctx, targets, snapshotOpts)
	}

	// cleanly shutdown all running goroutines
	cancel()

	// let's see if one returned an error
	werr := wg.Wait()

	// return original error (APFS snapshot and resume WAL stay pinned for next --resume run)
	if err != nil {
		if runtime.GOOS == "darwin" && opts.Notify {
			_ = macos.SendNotification("restic backup interrupted", fmt.Sprintf("Verify the retained snapshot before resuming: %v", err))
		}
		return errors.Fatalf("unable to save snapshot: %v", err)
	}

	// A successful repository publication alone does not establish a complete
	// source. Keep the resume state if workers or source reads failed.
	complete := success.Load() && werr == nil
	// A required checkpoint belongs to the caller. Leave both the WAL and
	// the mount available for verification even after publication.
	if complete && !opts.DryRun && !opts.RequireResume {
		if resumeJournal != nil {
			if err := resumeJournal.CloseAndRemove(); err != nil {
				printer.E("warning: unable to remove completed resume journal: %v",err)
			} else {
				resumeJournal = nil
			}
		}
		if apfsHandle != nil {
			apfsHandle.MarkCompleted()
		}
	}
	if fseventsCursorPath != "" {
		if dataEvents {
			fseventsCoverageOK = fseventsCoverageOK && dataCoverage.Unchanged(fseventsPlan.VolumeUUID)
		} else {
			fseventsCoverageOK = fseventsCoverageOK && fsevents.ValidateSourceCoverage(fseventsTargets) == nil
		}
		publicationID := id
		// A complete unchanged tree still covers a new event window.
		// Refresh its boundary so repeated no-op runs do not replay all
		// events since the last publication or bypass the periodic sweep.
		if dataEvents && parentSnapshot != nil && parentSnapshot.ID() != nil {
			publicationID = snapshotDiffPublicationID(id, *parentSnapshot.ID(), opts.SkipIfUnchanged, complete, opts.DryRun)
		}
		publication := fsevents.Publication{
			SnapshotID:       publicationID.String(),
			SnapshotTime:     timeStamp,
			Selection:        fseventsSelection,
			Plan:             fseventsPlan,
			SourceComplete:   success.Load(),
			WorkersComplete:  werr == nil,
			Published:        !publicationID.IsNull(),
			DryRun:           opts.DryRun,
			CoverageVerified: fseventsCoverageOK,
		}
		commitCtx,cancelCommit:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second)
		defer cancelCommit()
		var prune func(context.Context,uint64)error
		if fseventsClient!=nil {prune=fseventsClient.CommitCursor}
		if err:=fsevents.PublishBaseline(commitCtx,publication,func(cert fsevents.CursorState)error {
			if dataEvents {
				next, err := dataCoverage.Baseline(cert, dataBaseline)
				if err != nil {
					return err
				}
				raw, err := json.Marshal(next)
				if err != nil {
					return err
				}
				if err := repo.StoreDataBaseline(fseventsCursorPath, fseventsSelection, raw); err != nil {
					return err
				}
				if id.IsNull() && !gopts.JSON {
					printer.P("fsevents: refreshed Data history for the unchanged parent\n")
				}
				return nil
			}
			return fsevents.SaveCursorState(fseventsCursorPath, cert)
		}, prune); err != nil {
			printer.E("warning: unable to finalize FSEvents baseline: %v", err)
		}
	}

	if owners != nil && owners.Missing > 0 {
		printer.E("replication fallback: %d missing stream identities, reread affected files and discarded mapping\n", owners.Missing)
	}
	if replication != nil && owners != nil && complete && !opts.DryRun && ctx.Err() == nil && !id.IsNull() && summary != nil {
		files := summary.Files
		if e := replication.publish(ctx, repo, apfsHandle, id, uint64(files.New+files.Changed+files.Unchanged)); e != nil {
			printer.E("warning: replication mapping not saved: %v\n", e)
		}
	}
	if native != nil && complete && !opts.DryRun && ctx.Err() == nil {
		var parentID restic.ID
		if parentSnapshot != nil && parentSnapshot.ID() != nil {
			parentID = *parentSnapshot.ID()
		}
		published := snapshotDiffPublicationID(id, parentID, opts.SkipIfUnchanged, complete, opts.DryRun)
		if !published.IsNull() {
			if err := native.publish(ctx, repo, apfsHandle, published); err != nil {
				printer.E("warning: native APFS baseline not saved: %v\n", err)
			}
		}
	}

	// Bind the actual APFS source to the exact successfully published parent.
	// The OS may purge this source later; that causes a safe fallback.
	if snapshotDiffPath!="" && fsevents.ValidateSourceCoverage(snapshotDiffTargets)==nil {
		var parentID restic.ID
		if parentSnapshot!=nil && parentSnapshot.ID()!=nil {parentID=*parentSnapshot.ID()}
		baselineID:=snapshotDiffPublicationID(id,parentID,opts.SkipIfUnchanged,complete,opts.DryRun)
		if !baselineID.IsNull() {
			state:=fsevents.CursorState{BaselineVersion:fsevents.BaselineVersion,SnapshotID:baselineID.String(),Selection:snapshotDiffSelection,VolumeUUID:snapshotDiffVolume,APFSSnapshotName:apfsHandle.Name,APFSSnapshotUUID:apfsHandle.UUID,UpdatedAt:time.Now().UTC()}
			raw,marshalErr:=json.Marshal(state)
			if marshalErr!=nil {return marshalErr}
			if err:=repo.StoreAPFSDiffBaseline(snapshotDiffPath,snapshotDiffSelection,raw);err!=nil{
				printer.E("warning: unable to save local snapshot baseline: %v",err)
			}else if id.IsNull()&&!gopts.JSON{printer.P("apfs: refreshed local snapshot baseline for unchanged repository tree\n")}
		}
	}

	if bootstrapParent && !gopts.JSON {
		printer.P("fsevents bootstrap: %d files reused after individual metadata and index checks\n", arch.BootstrapFiles())
	}
	if referenceCache != nil && !gopts.JSON {
		hits, checked := referenceCache.Stats()
		printer.P("apfs reference cache: %d summary hits, %d misses\n", hits, checked)
	}
	if hits,misses,bytes,enabled:=repo.BackupTreeCacheStats();enabled&&!gopts.JSON {
		printer.P("apfs tree cache: %d hits, %d misses, %d logical metadata bytes served locally\n",hits,misses,bytes)
		sh, sm := repo.BackupSummaryCacheStats()
		printer.P("apfs summary cache: %d hits, %d misses (512 MiB combined metadata limit)\n", sh, sm)
	}
	if (opts.UseFSEvents || opts.APFSSnapshotDiff || opts.APFSNativeDiff || opts.APFSIndexed || opts.APFSReplicationDiff) && repo.Cache()!=nil && !gopts.JSON {
		s:=repo.Cache().UpstreamReadStats()
		printer.P("repository upstream reads: %d load calls, %d list calls; pack=%d index=%d snapshot=%d other=%d bytes\n",s.LoadCalls,s.ListCalls,s.PackBytes,s.IndexBytes,s.SnapshotBytes,s.OtherBytes)
	}
	// Report finished execution
	progressReporter.Finish(id, summary, opts.DryRun)
	if runtime.GOOS == "darwin" && opts.Notify {
		if complete && !opts.DryRun {
			_ = macos.SendNotification("restic backup complete", fmt.Sprintf("Snapshot %s saved (%d new, %d changed files)", id.Str(), summary.Files.New, summary.Files.Changed))
		} else if !complete {
			_ = macos.SendNotification("restic backup incomplete", "Source or worker errors occurred; no new FSEvents baseline was certified.")
		}
	}
	if !success.Load() {
		return ErrInvalidSourceData
	}

	// Return error if any
	return werr
}

// canonicalizeFSEventsTargets resolves relative backup targets and symlinks to canonical
// absolute paths so daemon watch-root coverage and disk FSEvents replay match real paths.
func canonicalizeFSEventsTargets(targets []string) []string {
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		abs, err := filepath.Abs(t)
		if err != nil {
			out = append(out, t)
			continue
		}
		if realPath, err := filepath.EvalSymlinks(abs); err == nil && realPath != "" {
			out = append(out, realPath)
		} else {
			out = append(out, abs)
		}
	}
	return out
}

// computeBackupSelectionFingerprint hashes all effective backup selection and exclusion
// parameters (after resolving exclude-file contents) so changing any filter invalidates
// FSEvents subtree reuse and forces a fresh traversal.
func computeBackupSelectionFingerprint(opts BackupOptions, canonicalTargets []string, archiveTargets ...string) string {
	sortedCopy := func(in []string) []string {
		cp := append([]string(nil), in...)
		slices.Sort(cp)
		return cp
	}
	payload := struct {
		CacheExclusionBase  string   `json:"cache_exclusion_base"`
		Targets             []string `json:"targets"`
		ArchiveTargets      []string `json:"archive_targets"`
		APFSSparse          bool     `json:"apfs_sparse"`
		APFSReplicationDiff bool     `json:"apfs_replication_diff,omitempty"`
		APFSNativeDiff      bool     `json:"apfs_native_diff,omitempty"`
		UseFsSnapshot       bool     `json:"use_fs_snapshot"`
		APFSSnapshotVolume  string   `json:"apfs_snapshot_volume"`
		WithAtime           bool     `json:"with_atime"`
		IgnoreInode         bool     `json:"ignore_inode"`
		IgnoreCtime         bool     `json:"ignore_ctime"`
		Excludes            []string `json:"excludes"`
		InsensitiveExcludes []string `json:"iexcludes"`
		ExcludeCaches       bool     `json:"exclude_caches"`
		ExcludeIfPresent    []string `json:"exclude_if_present"`
		ExcludeLargerThan   string   `json:"exclude_larger_than"`
		ExcludeOtherFS      bool     `json:"exclude_other_fs"`
		ExcludeTMExcluded   bool     `json:"exclude_tm_excluded"`
		ExcludeCloudFiles   bool     `json:"exclude_cloud_files"`
	}{
		// Input order and lexical archive spelling can affect collision names
		// when several relative and absolute targets map to one archive path.
		CacheExclusionBase: opts.cacheExclusionBase,
		Targets:             append([]string(nil), canonicalTargets...),
		ArchiveTargets:      append([]string(nil), archiveTargets...),
		APFSSparse:          opts.APFSSparse,
		APFSNativeDiff:      opts.APFSNativeDiff,
		APFSReplicationDiff: opts.APFSReplicationDiff,
		UseFsSnapshot:       opts.UseFsSnapshot,
		APFSSnapshotVolume:  opts.APFSSnapshotVolume,
		WithAtime:           opts.WithAtime,
		IgnoreInode:         opts.IgnoreInode,
		IgnoreCtime:         opts.IgnoreCtime,
		// Negated patterns override earlier matches; order is semantic.
		Excludes:            append([]string(nil), opts.Excludes...),
		InsensitiveExcludes: append([]string(nil), opts.InsensitiveExcludes...),
		ExcludeCaches:       opts.ExcludeCaches,
		ExcludeIfPresent:    sortedCopy(opts.ExcludeIfPresent),
		ExcludeLargerThan:   opts.ExcludeLargerThan,
		ExcludeOtherFS:      opts.ExcludeOtherFS,
		ExcludeTMExcluded:   opts.ExcludeTMExcluded,
		ExcludeCloudFiles:   opts.ExcludeCloudFiles,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}


// On successful return, Archiver.Snapshot returns a null ID for a real,
// non-dry-run backup only when SkipIfUnchanged is set and the new root tree
// exactly equals the parent root tree. In that case bind the fresh local
// snapshot to the existing parent, without publishing an extra cloud snapshot.
func snapshotDiffPublicationID(published,parent restic.ID,skipIfUnchanged,complete,dryRun bool)restic.ID{
	if !complete||dryRun{return restic.ID{}}
	if !published.IsNull(){return published}
	if skipIfUnchanged&&!parent.IsNull(){return parent}
	return restic.ID{}
}

// Device history is separate from host cursors and resume identity. Only
// an exact, fresh, one-file-system Data snapshot can use this policy.
func useDataEvents(opts BackupOptions, targets []string, resume string) bool {
	return opts.UseFSEvents && opts.UseFsSnapshot && opts.ExcludeOtherFS &&
		!opts.WithAtime && !opts.Stdin && !opts.StdinCommand && resume == "" &&
		len(opts.ExcludeIfPresent) == 0 && len(targets) == 1 && targets[0] == apfs.DefaultDataVolume &&
		(opts.APFSSnapshotVolume == "" || opts.APFSSnapshotVolume == apfs.DefaultDataVolume)
}

// Require an exact parent scope even if the caller manually selected a
// snapshot or relaxed the usual host/path grouping. Every path is visited.
func canBootstrapParent(opts BackupOptions, targets []string, parent *data.Snapshot) bool {
	return opts.FSEventsBootstrap && useDataEvents(opts, targets, "") && strictParentScope(opts, targets, parent)
}

func strictParentScope(opts BackupOptions, targets []string, parent *data.Snapshot) bool {
	return !opts.Force && !opts.WithAtime && !opts.IgnoreInode && !opts.IgnoreCtime && !opts.RequireResume &&
		parent != nil && parent.Tree != nil && !parent.Tree.IsNull() && parent.ID() != nil &&
		!parent.ID().IsNull() && opts.Host != "" && parent.Hostname == opts.Host && slices.Equal(parent.Paths, targets)
}


// Keep the offline audit and backup on the same snapshot-aware exclusions.
func appendMacFilters(rejectByNameFuncs []archiver.RejectByNameFunc, opts BackupOptions, targetFS fs.FS, dataCoverage *fsevents.DataCoverage) []archiver.RejectByNameFunc {
	if runtime.GOOS != "darwin" || (!opts.ExcludeTMExcluded && !opts.ExcludeCloudFiles) {
		return rejectByNameFuncs
	}
	source, snapshot := targetFS.(interface{ MetadataPath(string) (string, error) })
	rejectByNameFuncs = append(rejectByNameFuncs, func(item string) bool {
		p := item
		if snapshot {
			var err error
			p, err = source.MetadataPath(item)
			if err != nil {
				// A lookup failure must reach the archiver instead of silently excluding the item.
				return false
			}
		}
		rejected := (opts.ExcludeTMExcluded && macos.IsTimeMachineExcludedAt(item, p)) ||
			(opts.ExcludeCloudFiles && macos.IsDatalessCloudPlaceholder(p))
		if rejected {
			dataCoverage.RecheckParent(item)
		}
		return rejected
	})
	return rejectByNameFuncs
}
