//go:build darwin && arm64 && cgo

package archiver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/restic/restic/internal/apfs"
	"github.com/restic/restic/internal/backend/cache"
	"github.com/restic/restic/internal/data"
	"github.com/restic/restic/internal/fs"
	"github.com/restic/restic/internal/fsevents"
	"github.com/restic/restic/internal/repository"
	"github.com/restic/restic/internal/restic"
	testenv "github.com/restic/restic/internal/test"
)

func nativeCIOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RESTIC_EPHEMERAL_MAC") != "1" || os.Getuid() != 0 || os.Getenv("NATIVE_PHASE") == "" {
		t.Skip("disposable hosted synthetic source only")
	}
	root, err := os.Getwd()
	workloadOK(t, err)
	if filepath.Dir(root) != "/private/tmp" || !filepath.IsAbs(root) {
		t.Fatalf("invalid test directory %s", root)
	}
}

func TestNativeMixedStep(t *testing.T) {
	nativeCIOnly(t)
	phase := os.Getenv("NATIVE_PHASE")
	if phase == "initial" {
		mixedSource(t)
		return
	}
	editWorkload(t, phase)
}

type matrixSource struct {
	*apfs.SnapshotFS
	raw bool
}

func (s matrixSource) ValidateSource(ctx context.Context) error { return s.Handle.ValidateSource(ctx) }

type unguardedFile struct {
	fs.File
	dev uint64
}

func (f unguardedFile) ArchiveDeviceID() uint64 { return f.dev }
func (f unguardedFile) OSFile() *os.File        { return f.File.(interface{ OSFile() *os.File }).OSFile() }
func (s matrixSource) OpenFile(name string, flag int, metadataOnly bool) (fs.File, error) {
	f, e := s.SnapshotFS.OpenFile(name, flag, metadataOnly)
	if e != nil || !s.raw {
		return f, e
	}
	return unguardedFile{f, f.(interface{ ArchiveDeviceID() uint64 }).ArchiveDeviceID()}, nil
}

// Keep diagnostics outside the measured region. Only the forced and candidate archive trees are used here.
func matrixNodes(t *testing.T, r *repository.Repository, s *data.Snapshot) map[string]*data.Node {
	m := make(map[string]*data.Node)
	collectTreeFiles(t, r, *s.Tree, "", m)
	for _, n := range m {
		n.Subtree = nil
	}
	return m
}

func matrixRestore(t *testing.T, root string, s *data.Snapshot, b *apfs.SnapshotHandle, mode string) {
	dir := t.TempDir()
	tool := filepath.Join(os.Getenv("RUNNER_TEMP"), "matrix-cli")
	cmd := exec.CommandContext(t.Context(), tool, "--no-cache", "-r", filepath.Join(root, "repo"), "restore", s.ID().String(), "--target", dir, "--verify")
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+testenv.TestPassword)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("restore %s: %s: %v", mode, out, err)
	}
	src, err := filepath.Abs("src")
	workloadOK(t, err)
	cmp := exec.CommandContext(t.Context(), os.Getenv("MATRIX_PYTHON"), os.Getenv("MATRIX_VERIFY"), b.ResolveSnapshotPath(src), filepath.Join(dir, "src"), mode)
	cmp.Stdout = os.Stdout
	cmp.Stderr = os.Stderr
	workloadOK(t, cmp.Run())
}

func TestNativeTimedPair(t *testing.T) {
	nativeCIOnly(t)
	ctx := t.Context()
	phase := os.Getenv("NATIVE_PHASE")
	suite := os.Getenv("STRATEGIES")
	selection, _, _ := strings.Cut(suite, "-part")
	wantedModes := strings.Split(selection, "+")
	needExact := suite == "all" || suite == "exact"
	for _, mode := range wantedModes {
		if slices.Contains([]string{"snapshot-diff", "precise", "coarse", "summaries"}, mode) {
			needExact = true
		}
	}
	fmt.Printf("SCOPE phase=%s strategy_group=%s\n", phase, suite)
	mutation := strings.HasPrefix(phase, "mutation") || strings.HasPrefix(phase, "writers")
	mount := func(label string) *apfs.SnapshotHandle {
		name, id := os.Getenv(label+"_NAME"), os.Getenv(label+"_UUID")
		if name == "" || id == "" {
			t.Fatal("missing immutable endpoint")
		}
		h, err := apfs.CreateOrResumeSnapshot(ctx, apfs.SnapshotConfig{ExistingName: name, ExistingUUID: id, BorrowExisting: true, MountBaseDir: os.Getenv("MATRIX_MOUNTS")})
		workloadOK(t, err)
		t.Cleanup(func() { workloadOK(t, h.Cleanup()) })
		return h
	}
	a, b := mount("OLD"), mount("NEW")
	old, frozen := apfs.NewSnapshotFS(fs.NewLocal(), a), apfs.NewSnapshotFS(fs.NewLocal(), b)
	src, err := filepath.Abs("src")
	workloadOK(t, err)
	uuid, err := fsevents.GetVolumeUUID(apfs.DefaultDataVolume)
	workloadOK(t, err)
	parse := func(k string) uint64 { n, e := strconv.ParseUint(os.Getenv(k), 10, 64); workloadOK(t, e); return n }
	base := parse("BASELINE")
	host := parse("HOST_ID")
	liveClient := fsevents.NewClient(os.Getenv("MATRIX_SOCKET"))
	histories := make(map[string]*fsevents.DirtyPathIndex)
	var deviceEvents []fsevents.DirtyEntry
	for _, method := range []string{"live", "disk", "device"} {
		timer := time.Now()
		var resp *fsevents.IPCResponse
		var e error
		switch method {
		case "live":
			resp, e = liveClient.QueryDirtyPathsWithUUID(ctx, host, uuid)
		case "disk":
			resp, e = fsevents.ReplayFromDisk(ctx, []string{src}, host, uuid)
		case "device":
			if base > 0 {
				resp, e = fsevents.ReplayDataVolume(ctx, []string{apfs.DefaultDataVolume}, base, uuid)
			}
		}
		ok := e == nil && resp != nil && resp.HistoryDone && !resp.FullScanRequired && resp.VolumeUUID == uuid
		if ok {
			histories[method] = fsevents.NewDirtyPathIndex(resp.DirtyPaths)
			if method == "device" {
				deviceEvents = resp.DirtyPaths
			}
		}
		reason := ""
		if resp != nil {
			reason = resp.CoverageFailure
		}
		fmt.Printf("HISTORY phase=%s method=%s accepted=%t entries=%d ms=%.3f reason=%q err=%v\n", phase, method, ok, histories[method].EntryCount(), float64(time.Since(timer))/1e6, reason, e)
	}
	history, he := fsevents.HistoricalInvalidations(ctx, time.Unix(int64(parse("OLD_STARTED")), 0), uuid, parse("NEW_BOUND"))
	fmt.Printf("HISTORICAL phase=%s accepted=%t paths=%d err=%v\n", phase, he == nil && history != nil, history.EntryCount(), he)
	var sampled []string
	if raw := os.Getenv("OBSERVED_PATHS"); raw != "" {
		workloadOK(t, json.Unmarshal([]byte(raw), &sampled))
	}
	start := time.Now()
	native, ne := apfs.CompareNative(ctx, a, b)
	fmt.Printf("NATIVE phase=%s ms=%.3f accepted=%t err=%v\n", phase, float64(time.Since(start))/1e6, ne == nil, ne)
	if ne == nil {
		fmt.Printf("RAW phase=%s pages=%d added=%d modified=%d removed=%d\n", phase, native.Pages, native.Added, native.Modified, native.Deleted)
	}
	if (strings.HasPrefix(phase, "scale-10000000") || phase == "legacy-mixed") && slices.Contains(wantedModes, "native") && (ne != nil || native == nil || native.Count() <= 1<<20) {
		t.Fatalf("high-churn run did not exercise a complete over-million native set: %v", ne)
	}
	if ne != nil && !strings.Contains(ne.Error(), "exceeds limits") {
		t.Errorf("native query failed: %v", ne)
	}
	var precise, coarse *fsevents.DirtyPathIndex
	if needExact {
		start = time.Now()
		entries, e := apfs.CompareSnapshotViews(ctx, old, frozen, []string{"src"}, false, matrixSelection(t))
		if e == nil {
			precise = fsevents.NewDirtyPathIndex(entries)
			parents := map[string]bool{}
			var broad []fsevents.DirtyEntry
			for _, v := range entries {
				p := filepath.Dir(v.Path)
				if !parents[p] {
					parents[p] = true
					broad = append(broad, fsevents.DirtyEntry{Path: p, MustScanSubDirs: true})
				}
			}
			coarse = fsevents.NewDirtyPathIndex(broad)
		}
		fmt.Printf("EXACT phase=%s accepted=%t entries=%d ms=%.3f err=%v\n", phase, precise != nil, len(entries), float64(time.Since(start))/1e6, e)
	}
	workloadOK(t, a.ValidateSource(ctx))
	workloadOK(t, b.ValidateSource(ctx))
	r, backend := workloadRepo(t)
	parent, _ := measuredRun(t, r, backend, nil, Options{ForceReadFiles: true, APFSSparse: true}, "seed", phase, matrixSource{old, false})
	modes := []string{"forced"}
	if suite == "all" || suite == "walk" {
		modes = append(modes, "native", "native-raw", "walk", "legacy-stat", "bootstrap", "historical-bootstrap", "clone")
	}
	if suite == "all" || suite == "events" {
		modes = append(modes, "live", "disk", "device", "events-writers", "native-events-writers", "ordinary", "metadata", "cached")
	}
	if suite == "all" || suite == "exact" {
		modes = append(modes, "snapshot-diff", "precise", "coarse", "summaries")
	}
	if suite == "speed" || suite == "active" || suite == "confirm" {
		if native == nil {
			t.Fatal("expected complete native diff")
		}
		variants := []string{"baseline", "kernel", "cached", "merged"}
		if suite == "confirm" {
			variants = []string{"baseline", "merged"}
		}
		if suite == "active" {
			variants = append(variants, "frozen", "two-snapshots")
		}
		for round := 0; round < 3; round++ {
			for _, kind := range []string{"walk", "native"} {
				for j := range variants {
					v := variants[(j+round)%len(variants)]
					modes = append(modes, fmt.Sprintf("speed_%s_%s_%d", kind, v, round))
				}
			}
			if suite == "active" {
				break
			}
		}
	}
	if suite == "shapes" || suite == "filters" || suite == "links" || suite == "widewalk" || suite == "widenative" {
		if native == nil {
			t.Fatal("missing native plan")
		}
		if suite == "filters" {
			for r, order := range [][]string{{"original", "split", "combined"}, {"combined", "split", "original"}} {
				for _, m := range order {
					modes = append(modes, fmt.Sprintf("speed_walk_%s_%d", m, r))
				}
			}
		} else if suite == "widewalk" || suite == "widenative" {
			kind := strings.TrimPrefix(suite, "wide")
			for _, v := range []string{"baseline", "merged"} {
				modes = append(modes, "speed_"+kind+"_"+v+"_0")
			}
		} else {
			for r, order := range [][]string{{"baseline", "cached", "merged"}, {"merged", "cached", "baseline"}} {
				for _, kind := range []string{"walk", "native"} {
					for _, v := range order {
						modes = append(modes, fmt.Sprintf("speed_%s_%s_%d", kind, v, r))
					}
					if kind == "native" {
						modes = append(modes, fmt.Sprintf("speed_native_links_%d", r))
					}
				}
				if suite == "links" {
					break
				}
			}
		}
	}
	if len(modes) == 1 {
		if selection == "" {
			t.Fatal("missing strategy group")
		}
		modes = append(modes, wantedModes...)
	}
	var oracle restic.ID
	var oracleRepo *repository.Repository
	outer := t
	compactOracle := phase == "legacy-append" || phase == "legacy-large"
	var forcedNodes map[string]*data.Node
	var forcedHashes map[string]string
	for _, mode := range modes {
		if !t.Run(mode, func(t *testing.T) {
			owner := t
			if mode == "forced" && !compactOracle {
				owner = outer
			}
			fork, storage := growthFork(owner, backend)
			o := Options{APFSSparse: true}
			raw := false
			fallback := false
			use := func(idx *fsevents.DirtyPathIndex) {
				if idx == nil {
					fallback = true
					o.ForceReadFiles = true
				} else {
					o.FSEventsDirtyIndex = idx
				}
			}
			isSpeed := strings.HasPrefix(mode, "speed_")
			view := apfs.NewSnapshotFS(fs.NewLocal(), b)
			if isSpeed {
				v := strings.Split(mode, "_")
				if v[1] == "native" {
					o.NativeChanged = native.Contains
				}
				view.BenchMode = v[2]
				if v[2] == "links" || v[2] == "split" || v[2] == "combined" {
					view.BenchMode = "merged"
				}
				o.BenchLinks = v[2] == "links"
				view.BenchOld = a
			} else {
				switch mode {
				case "forced":
					o.ForceReadFiles = true
				case "walk", "clone":
				case "legacy-stat":
					raw = true
				case "native", "native-raw":
					if native != nil {
						o.NativeChanged = native.Contains
					} else {
						fallback = true
						o.ForceReadFiles = true
					}
					raw = mode == "native-raw"
				case "bootstrap":
					o.BootstrapParent = true
				case "historical-bootstrap":
					if he == nil && history != nil {
						o.BootstrapParent = true
						o.BootstrapInvalidations = history
					} else {
						fallback = true
						o.ForceReadFiles = true
					}
				case "live", "disk", "device":
					use(histories[mode])
				case "events-writers", "native-events-writers":
					if histories["device"] == nil || (mode == "native-events-writers" && native == nil) {
						use(nil)
						break
					}
					entries := slices.Clone(deviceEvents)
					for _, p := range sampled {
						entries = append(entries, fsevents.DirtyEntry{Path: p})
					}
					if mode == "native-events-writers" {
						// Every name must be visited to check IDs. Events and sampled writers add path vetoes.
						o.BootstrapParent = true
						o.NativeChanged = native.Contains
						o.BootstrapInvalidations = fsevents.NewDirtyPathIndex(entries)
					} else {
						use(fsevents.NewDirtyPathIndex(entries))
					}
				case "ordinary", "metadata", "cached":
					use(histories["device"])
				case "snapshot-diff", "precise", "summaries":
					use(precise)
				case "coarse":
					use(coarse)
				default:
					t.Fatal("unknown mode")
				}
			}
			if mode == "clone" || mode == "ordinary" || mode == "metadata" || mode == "cached" || mode == "summaries" || mode == "precise" || mode == "coarse" {
				o.APFSCloneCache = apfs.NewCloneExtentCache()
				o.APFSCloneCache.SnapshotDevice = b.DeviceID()
			}
			if mode == "ordinary" || mode == "metadata" || mode == "cached" || mode == "summaries" {
				base := filepath.Join(storage.root, "cache")
				c, e := cache.New(fork.Config().ID.String(), base)
				workloadOK(t, e)
				fork.UseCache(c, t.Logf)
				if mode != "ordinary" {
					workloadOK(t, fork.EnableBackupTreeCache())
					defer fork.CloseBackupTreeCache()
				}
				if mode == "cached" || mode == "summaries" {
					o.ReferenceCache, e = OpenReferenceCache(base, fork.Config(), fork.Key(), fork)
					workloadOK(t, e)
					if o.ReferenceCache == nil {
						t.Fatal("missing reference cache")
					}
					defer o.ReferenceCache.Close()
				}
			}
			snap, _ := measuredRun(t, fork, storage, parent, o, mode, phase, matrixSource{view, raw})
			if mode == "forced" {
				oracle = *snap.Tree
				if compactOracle {
					forcedNodes = matrixNodes(t, fork, snap)
					forcedHashes = make(map[string]string)
					for name, n := range forcedNodes {
						if n.Type == data.NodeTypeFile && n.Size > 1<<20 {
							forcedHashes[name] = matrixDigest(t, fork, n)
						}
					}
					fmt.Printf("ORACLE compact files=%d dense=%d\n", len(forcedNodes), len(forcedHashes))
					if len(forcedHashes) != 8 {
						t.Fatal("missing dense controls")
					}
				} else {
					oracleRepo = fork
				}
				if mutation {
					for p, n := range matrixNodes(t, fork, snap) {
						if native != nil {
							flagged := native.Contains(n.Inode)
							fmt.Printf("OBJECT %q native=%t\n", p, flagged)
						}
					}
				}
			}
			if oracle.IsNull() {
				t.Fatal("missing forced control")
			}
			var bad []string
			diff, layout := 0, 0
			if compactOracle {
				if *snap.Tree != oracle {
					got := matrixNodes(t, fork, snap)
					for name, before := range forcedNodes {
						after := got[name]
						delete(got, name)
						if after == nil {
							bad = append(bad, name)
							continue
						}
						left := *before
						if hash, ok := forcedHashes[name]; ok && after.Type == data.NodeTypeFile && !slices.Equal(before.Content, after.Content) && matrixDigest(t, fork, after) == hash {
							left.Content = nil
							after.Content = nil
							layout++
						}
						if !left.Equals(*after) {
							bad = append(bad, name)
						}
					}
					for name := range got {
						bad = append(bad, name)
					}
					slices.Sort(bad)
					diff = len(bad)
					if len(bad) > 512 {
						bad = bad[:512]
					}
				}
			} else {
				bad, diff, layout = compareMatrixTrees(t, oracleRepo, fork, oracle, *snap.Tree)
			}
			equal := diff == 0
			fmt.Printf("RESULT phase=%s mode=%s equal=%t fallback=%t tree_equal=%t rechunked=%d differences=%d tree=%s diff=%q\n", phase, mode, equal, fallback, *snap.Tree == oracle, layout, diff, snap.Tree.String(), bad)
			if mutation {
				matrixRestore(t, storage.root, snap, b, mode)
			}
			if isSpeed && !equal && view.BenchMode != "frozen" && view.BenchMode != "two-snapshots" {
				t.Errorf("speed variant changed archive %s", mode)
			}
			if !equal && (mode == "native" || mode == "walk" || mode == "bootstrap" || mode == "historical-bootstrap" || mode == "snapshot-diff" || mode == "clone" || mode == "native-events-writers") {
				t.Errorf("candidate mismatch %s", mode)
			}
			if mode == "native" && mutation {
				repository.TestCheckRepo(t, fork)
			}
		}) && mode == "forced" {
			t.Fatal("forced oracle failed")
		}
		if compactOracle {
			workloadOK(t, b.ValidateSource(ctx))
		}
	}
	workloadOK(t, a.ValidateSource(ctx))
	workloadOK(t, b.ValidateSource(ctx))
	fmt.Printf("FINISHED phase=%s modes=%d failed=%v\n", phase, len(modes), t.Failed())
}

// Extent chunking can encode the same file using different blob boundaries.
// Only load mismatching trees. Reassemble the divergent streams independently and compare metadata too.
func compareMatrixTrees(t *testing.T, left, right *repository.Repository, a, b restic.ID) ([]string, int, int) {
	var examples []string
	different, rechunked := 0, 0
	report := func(p string) {
		different++
		if len(examples) < 512 {
			examples = append(examples, p)
		}
	}
	var visit func(string, restic.ID, restic.ID)
	visit = func(prefix string, x, y restic.ID) {
		if x == y {
			return
		}
		prior := map[string]*data.Node{}
		first, e := data.LoadTree(t.Context(), left, x)
		workloadOK(t, e)
		for item := range first {
			workloadOK(t, item.Error)
			prior[item.Node.Name] = item.Node
		}
		second, e := data.LoadTree(t.Context(), right, y)
		workloadOK(t, e)
		for item := range second {
			workloadOK(t, item.Error)
			n := item.Node
			p := prefix + "/" + n.Name
			o := prior[n.Name]
			delete(prior, n.Name)
			if o == nil {
				report(p)
				continue
			}
			if o.Subtree != nil && n.Subtree != nil {
				visit(p, *o.Subtree, *n.Subtree)
				o.Subtree = nil
				n.Subtree = nil
			}
			if o.Type == data.NodeTypeFile && n.Type == o.Type && o.Size == n.Size && !slices.Equal(o.Content, n.Content) {
				if matrixDigest(t, left, o) == matrixDigest(t, right, n) {
					rechunked++
					o.Content = nil
					n.Content = nil
				}
			}
			if !o.Equals(*n) || o.Error != n.Error {
				report(p)
			}
		}
		for name := range prior {
			report(prefix + "/" + name)
		}
	}
	visit("", a, b)
	slices.Sort(examples)
	return examples, different, rechunked
}

func matrixDigest(t *testing.T, r *repository.Repository, n *data.Node) string {
	hash := sha256.New()
	var length uint64
	for _, id := range n.Content {
		raw, e := r.LoadBlob(t.Context(), restic.BlobHandle{Type: restic.DataBlob, ID: id}, nil)
		workloadOK(t, e)
		if restic.Hash(raw) != id {
			t.Fatal("incorrect data ID")
		}
		hash.Write(raw)
		length += uint64(len(raw))
	}
	if length != n.Size {
		t.Fatalf("content length %d expected %d", length, n.Size)
	}
	return string(hash.Sum(nil))
}
