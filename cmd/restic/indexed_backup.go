package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/archiver"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	bolt "go.etcd.io/bbolt"
)

// Implemented only on qualified Darwin targets. Each invocation holds the
// directory lock from before parent selection through durable publication.
var indexedPlatform func(*indexedCLI, string) error

type indexedHead struct {
	Parent, Tree, Volume, Name, UUID string
	Image                            [32]byte
	Size                             int64
}

type indexedCLI struct {
	repo                          *repository.Repository
	dir                           *os.File
	scratch                       *indexedScratch
	prior, src                    *apfs.SnapshotHandle
	policy                        archiver.IndexedPolicy
	scope, host, root, volumePath string
	checkMounts                   func() error
	checkTM                       archiver.RejectByNameFunc
	excludeTM, excludeCloud       bool
	log                           func(string, ...any)
	filterErr                     error
}

func checkIndexedOptions(o BackupOptions, args []string) error {
	if indexedPlatform == nil || !o.UseFsSnapshot || !o.ExcludeOtherFS || o.Resume || o.ResumeJournalPath != "" ||
		o.RequireResume || o.WithAtime || o.IgnoreCtime || o.IgnoreInode || o.DryRun || o.SkipIfUnchanged ||
		o.Stdin || o.StdinCommand || o.APFSNativeDiff || o.APFSReplicationDiff ||
		o.UseFSEvents || o.FSEventsBootstrap || o.FSEventsBootstrapWAL != "" || o.APFSSnapshotDiff ||
		len(o.FilesFrom)+len(o.FilesFromVerbatim)+len(o.FilesFromRaw) != 0 || len(args) != 1 ||
		!indexedTarget(o.APFSSnapshotVolume, args[0]) {
		return errors.New("--apfs-indexed-replication needs a supported Mac, one canonical Data, /Users, /private or dedicated APFS directory, --use-fs-snapshot --one-file-system --resume=false and no conflicting strategies")
	}
	return nil
}

func openIndexedCLI(r *repository.Repository, opts BackupOptions, targets []string, static archiver.SelectByNameFunc, log func(string, ...any)) (*indexedCLI, error) {
	if r.Cache() == nil || opts.Host == "" || indexedPlatform == nil {
		return nil, errors.New("indexed replication requires persistent private cache and host identity")
	}
	key := computeBackupSelectionFingerprint(opts, canonicalizeFSEventsTargets(targets), targets...)
	s := &indexedCLI{repo: r, root: targets[0], volumePath: opts.APFSSnapshotVolume, host: opts.Host, log: log,
		scope: "indexed-cli-v1:" + opts.Host + ":" + key}
	s.policy.Static = static
	s.excludeTM, s.excludeCloud = opts.ExcludeTMExcluded, opts.ExcludeCloudFiles
	s.policy.Markers = append([]string(nil), opts.ExcludeIfPresent...)
	if opts.ExcludeCaches {
		s.policy.Markers = append(s.policy.Markers, "CACHEDIR.TAG:Signature: 8a477f597d28d172789f06886806bc55")
	}
	dir := filepath.Join(r.Cache().BaseDir(), "restic-indexed-"+r.Config().ID.String())
	if err := indexedPlatform(s, dir); err != nil {
		return nil, err
	}
	if err := s.clearScratch(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *indexedCLI) markerWarning(format string, args ...any) {
	s.log(format, args...)
	// A nonmatching or short marker is a defined negative result. Never
	// publish after an I/O failure while determining the effective policy.
	if !strings.HasPrefix(format, "invalid signature") && !strings.HasPrefix(format, "invalid (too short)") {
		s.filterErr = fmt.Errorf(format, args...)
	}
}

func (s *indexedCLI) file(base string) string { return filepath.Join(s.dir.Name(), base) }

func (s *indexedCLI) checkDirectory() error {
	locked, err := s.dir.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(s.dir.Name())
	if err != nil || !current.IsDir() || current.Mode().Perm()&0077 != 0 || !os.SameFile(locked, current) {
		return errors.New("indexed cache directory changed during backup")
	}
	return nil
}

func (s *indexedCLI) clearScratch() error {
	s.scratch.close()
	s.scratch = nil
	if err := s.checkDirectory(); err != nil {
		return err
	}
	for _, base := range []string{"work.db", "pending.enc"} {
		if err := os.Remove(s.file(base)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *indexedCLI) close() {
	if err := s.clearScratch(); err != nil {
		s.log("indexed scratch removal failed: %v\n", err)
	}
	_ = s.dir.Close()
}

func (s *indexedCLI) load(ctx context.Context, parent *data.Snapshot, volume string) (*apfs.SnapshotHandle, error) {
	if st, err := os.Lstat(s.file("head.enc")); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("missing or nonregular indexed head")
	}
	var head indexedHead
	if parent == nil || parent.ID() == nil || parent.Tree == nil || parent.Hostname != s.host ||
		len(parent.Paths) != 1 || parent.Paths[0] != s.root ||
		json.Unmarshal(s.repo.LoadAPFSDiffBaseline(s.file("head.enc"), s.scope), &head) != nil ||
		head.Parent != parent.ID().String() || head.Tree != parent.Tree.String() || volume != head.Volume ||
		head.UUID == "" || head.Name == "" || head.UUID == s.src.UUID {
		return nil, errors.New("missing or incompatible authenticated parent, policy or source")
	}
	if st, err := os.Lstat(s.file("index.enc")); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("missing or nonregular indexed image")
	}
	in, err := os.Open(s.file("index.enc"))
	if err != nil {
		return nil, err
	}
	defer in.Close()
	s.scratch, err = newIndexedScratch(s.dir)
	if err != nil {
		return nil, err
	}
	if err := copyIndexedImage(ctx, s.repo.Key(), s.scratch.writer, in, head.Image, head.Size, false); err != nil {
		return nil, err
	}
	return apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{VolumePath: s.src.VolumePath, ExistingName: head.Name, ExistingUUID: head.UUID, BorrowExisting: true})
}

func (s *indexedCLI) install(ctx context.Context, id, tree restic.ID, volume string) error {
	if err := s.checkDirectory(); err != nil {
		return err
	}
	saved, err := data.LoadSnapshot(ctx, s.repo, id)
	if err != nil {
		return err
	}
	if saved.Tree == nil || *saved.Tree != tree || saved.ID() == nil || *saved.ID() != id || saved.Hostname != s.host || len(saved.Paths) != 1 || saved.Paths[0] != s.root {
		return errors.New("published snapshot identity mismatch")
	}
	in := s.scratch.reader
	st, err := in.Stat()
	if err != nil {
		return err
	}
	head := indexedHead{Parent: id.String(), Tree: saved.Tree.String(), Volume: volume, Name: s.src.Name, UUID: s.src.UUID, Size: st.Size()}
	if _, err := rand.Read(head.Image[:]); err != nil {
		return err
	}
	out, err := os.OpenFile(s.file("pending.enc"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	if err := copyIndexedImage(ctx, s.repo.Key(), out, in, head.Image, head.Size, true); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	raw, err := json.Marshal(head)
	if err != nil {
		return err
	}
	if err := s.src.ValidateSource(ctx); err != nil {
		return err
	}
	// A crash between renames leaves a mismatched pair. No combination
	// of the two generations can pass both parent and frame checks.
	if err := os.Rename(s.file("pending.enc"), s.file("index.enc")); err != nil {
		return err
	}
	if err := s.dir.Sync(); err != nil {
		return err
	}
	if err := s.repo.StoreAPFSDiffBaseline(s.file("head.enc"), s.scope, raw); err != nil {
		return err
	}
	if err := s.dir.Sync(); err != nil {
		return err
	}
	s.log("indexed committed parent=%s tree=%s source=%s uuid=%s image_bytes=%d\n", head.Parent, head.Tree, head.Name, head.UUID, head.Size)
	return nil
}

func (s *indexedCLI) run(ctx context.Context, a *archiver.Archiver, targets []string, opts archiver.SnapshotOptions, cur *apfs.SnapshotHandle, volume string) (restic.ID, *archiver.Summary, error) {
	var zero restic.ID
	if cur == nil || cur.VolumePath != s.volumePath || volume == "" || cur.UUID == "" {
		return zero, nil, errors.New("indexed source identity unavailable")
	}
	s.src = cur
	fi, err := a.FS.Lstat(s.root)
	if err != nil || !fi.Mode.IsDir() {
		return zero, nil, errors.New("indexed target is not a frozen directory")
	}
	var old *apfs.SnapshotHandle
	validate := func(ctx context.Context) error {
		if err := s.checkDirectory(); err != nil {
			return err
		}
		if s.filterErr != nil {
			return s.filterErr
		}
		if err := s.checkMounts(); err != nil {
			return err
		}
		if v, err := fsevents.GetVolumeUUID(cur.VolumePath); err != nil || v != volume {
			return errors.New("indexed volume changed")
		}
		if old != nil {
			if err := old.ValidateSource(ctx); err != nil {
				return err
			}
		}
		return cur.ValidateSource(ctx)
	}
	opts.ValidateSource = validate
	if err := validate(ctx); err != nil {
		return zero, nil, err
	}
	var db *bolt.DB
	var pass *archiver.IndexedSession
	closePass := func() error {
		if pass != nil {
			pass.Close()
			pass = nil
		}
		if db != nil {
			d := db
			db = nil
			return d.Close()
		}
		return nil
	}
	defer func() {
		_ = closePass()
		if old != nil {
			if err := old.Cleanup(); err != nil {
				s.log("indexed old snapshot cleanup: %v\n", err)
			}
		}
	}()
	prepare := func(d *apfs.ReplicationChanges) error {
		if d == nil {
			s.scratch, err = newIndexedScratch(s.dir)
			if err != nil {
				return err
			}
		}
		db, err = s.scratch.openDB()
		if err != nil {
			return err
		}
		pass, err = archiver.PrepareIndexedSession(ctx, db, s.root, opts, d, s.policy)
		return err
	}
	start := time.Now()
	mode := "seed"
	if opts.ParentSnapshot != nil {
		mode = "selective"
		old, err = s.load(ctx, opts.ParentSnapshot, volume)
		if err == nil {
			err = validate(ctx)
		}
		if err == nil {
			var changes *apfs.ReplicationChanges
			changes, err = apfs.CompareReplication(apfs.WithIndexedReceipts(ctx), old, cur)
			if err == nil && changes == nil {
				err = errors.New("missing indexed delta")
			}
			if err == nil {
				err = validate(ctx)
			}
			if err == nil {
				s.prior = old
				err = prepare(changes)
			}
			if err == nil {
				s.log("indexed delta ids=%d stream_bytes=%d\n", changes.Count(), changes.Bytes)
			}
		}
		if err != nil {
			mode = "rebuild"
			s.log("indexed fallback: forced full rebuild (%v)\n", err)
			if err := closePass(); err != nil {
				return zero, nil, err
			}
			if old != nil {
				if err := old.Cleanup(); err != nil {
					return zero, nil, err
				}
				old = nil
			}
			if err := s.clearScratch(); err != nil {
				return zero, nil, err
			}
		}
	}
	if mode != "selective" {
		if err := validate(ctx); err != nil {
			return zero, nil, err
		}
		if err := prepare(nil); err != nil {
			return zero, nil, err
		}
	}
	planned := time.Now()
	id, summary, err := pass.Archive(ctx, a, targets, opts)
	if err != nil {
		return id, nil, fmt.Errorf("indexed archive (publication may have occurred, check repository before retry): %w", err)
	}
	stats, tree := pass.Stats(), pass.PublishedTree()
	archived := time.Now()
	if err := closePass(); err != nil {
		return id, nil, fmt.Errorf("published %s, closing index: %w", id.String(), err)
	}
	if err := s.install(ctx, id, tree, volume); err != nil {
		return id, nil, fmt.Errorf("published %s but index installation failed: %w", id.String(), err)
	}
	s.log("indexed mode=%s %s plan=%s archive=%s install=%s\n", mode, stats, planned.Sub(start), archived.Sub(planned), time.Since(archived))
	return id, summary, nil
}
