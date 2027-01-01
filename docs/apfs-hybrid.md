# Selective APFS backups with native changes, FSEvents and sampled writers

This experiment uses the normal restic archiver, local publication, encrypted parent index and a separate cache per method. The [hosted CLI overlay](../packaging/macos/hybrid/overlay.py) keeps experimental signal collection and borrowed snapshots out of ordinary builds. The [workflow](../.github/workflows/macos-hybrid.yml) runs only on the research branch in the fork. It uses synthetic files on disposable Apple silicon runners.

## Result

**Use indexed replication for the two measured workloads.** The hybrid avoided a full source walk on both profiles but took 1.42× and 2.56× as long. It also has a demonstrated silent failure if a live writer is outside the sampled process set. Keep this branch experimental.

| [Paired profiles on macOS 26.7.3](https://github.com/sclsj/restic/actions/runs/53167640904) | Files at B | Hybrid | Indexed replication | Forced reference | Hybrid / indexed |
|---|---:|---:|---:|---:|---:|
| [Short interval](https://github.com/sclsj/restic/actions/runs/53167640904/job/164642217003) | 9,073,474 | 635.013 s | 447.509 s | 3,048.773 s | 1.42× |
| [Long interval](https://github.com/sclsj/restic/actions/runs/53167640904/job/164642217349) | 9,276,947 | 1,614.045 s | 630.683 s | 2,969.757 s | 2.56× |

These are single trials on local storage. The short profile ran hybrid first. The long profile ran indexed first. Both methods published the same root tree, file count and logical size as the forced archive on each frozen pair. Each method independently restored the same 18 paths per profile, including hard links and examples of five edit categories. The independent verifier compared bytes and metadata to the frozen source. No full nine-million-file restore was attempted.

| Profile and method | Source opens | Directory reads | Names listed | Untouched subtree accesses | CLI CPU seconds | Sampled process reads, decimal GB |
|---|---:|---:|---:|---:|---:|---:|
| Short hybrid | 444,901 | 72,431 | 2,549,734 | 0 | 531 | 39.49 |
| Short indexed | 487 | 230 | 204,651 | 0 | 299 | 17.77 |
| Short forced | 10,701,667 | 1,315,386 | 10,701,663 | 8,321 | 3,709 | 290.43 |
| Long hybrid | 3,977,679 | 572,971 | 5,215,085 | 0 | 1,742 | 135.61 |
| Long indexed | 469,276 | 105,080 | 884,121 | 0 | 504 | 47.24 |
| Long forced | 10,974,913 | 1,361,135 | 10,974,909 | 8,321 | 3,650 | 298.27 |

The hybrid made 95.84% and 63.76% fewer opens than the forced reader. The short profile had 372,213 unchanged hard-link names. The hybrid revisited them all, processing 372,467 files versus 254 for indexed replication. Planning took 217 versus 221 seconds, then archiving took 400 versus 208 seconds. The long profile saw two event-history compactions. Its hybrid plan took 205 seconds versus 265 seconds for indexed replication, but archiving took 1,389 versus 349 seconds. The hybrid processed 3,328,680 files versus 341,460. These measurements show the combined cost of conservative traversal. They do not isolate the exact contribution of each overlapping signal.

## Paired correctness runs

The 40 accepted comparisons comprise 38 small transitions across ARM64 macOS 15.8.3 (24H241) and 26.7.3 (25G342) plus the two large profiles. All three ordinary methods agreed on each full tree. Each small transition had three complete restores and three repository checks. This gives 114 full restores and six large-profile sample restores. The deliberately incomplete publications are separate controls. The table reports total wall seconds for each suite on a single job, including every transition of a chain. H is hybrid and I is indexed replication.

| Suite | Transitions per OS | 15 H | 15 I | 26 H | 26 I |
|---|---:|---:|---:|---:|---:|
| [722 applied mutations](https://github.com/sclsj/restic/actions/runs/53183754983) | 1 | 48.89 | 41.66 | 37.90 | 26.76 |
| [Clone, fork, alias and boundary stress](https://github.com/sclsj/restic/actions/runs/53183754983) | 1 | 52.14 | 58.24 | 24.54 | 29.88 |
| [32 writer processes](https://github.com/sclsj/restic/actions/runs/53183754983) | 1 | 24.45 | 30.73 | 46.63 | 51.45 |
| [81 extended cases plus compression](https://github.com/sclsj/restic/actions/runs/53167798279) | 3 | 120.37 | 114.52 | 120.89 | 109.21 |
| [Rolling changes](https://github.com/sclsj/restic/actions/runs/53183754983) | 8 | 303.59 | 304.90 | 267.32 | 265.35 |
| [Selection rules](https://github.com/sclsj/restic/actions/runs/53179884619) | 3 | 65.17 | 61.22 | 127.75 | 128.76 |
| [2 TiB sparse](https://github.com/sclsj/restic/actions/runs/53179734430) | 1 | 37.52 | 38.22 | 36.22 | 36.86 |
| [Full sampling in the omission experiment](https://github.com/sclsj/restic/actions/runs/53181570999) | 1 | 60.51 | 62.33 | 21.97 | 31.90 |

On these small selections, the forced archive often took only a few seconds because it avoided the volume-wide queries. Timing differences between jobs include runner variation. These are comparisons within a job. The two large profiles used revision `96e6e8f5`, before the root metadata change. They had zero untouched-subtree accesses, so neither exercised the broad root invalidation that was subsequently changed. The final matrix and eight-step tests used `ca4832d2`. Earlier tests used the exact revisions linked by their respective runs.

## A missing process can silently lose data

The [live omission control](https://github.com/sclsj/restic/actions/runs/53181570999) gave the same outcome on [macOS 15](https://github.com/sclsj/restic/actions/runs/53181570999/job/164686265504) and [macOS 26](https://github.com/sclsj/restic/actions/runs/53181570999/job/164686265944). The registered process list included the parent and 32 children. We repeated both kernel samples with just the children. The parent held 120 dirty single-link mappings, one file per stationary directory. We preserved the original APFS pair, baseline, journal cursor and parent index, and kept all mappings open. Each run replayed the device journal at its own collection time.

| Writer coverage | Stale synthetic files on 15 | Stale synthetic files on 26 |
|---|---:|---:|
| Hybrid, all registered processes | 0 / 120 | 0 / 120 |
| Indexed replication | 0 / 120 | 0 / 120 |
| Hybrid, one deliberately unregistered live process | 120 / 120 | 120 / 120 |
| Hybrid, same omission but replay after closing mappings in a separate trial | 0 / 120 | 0 / 120 |

The omitted process is fault injection. All file writes, snapshots, device replays, native comparisons and restored bytes are real. In both failing trials the backup published successfully. The archive passed its internal restore verification and repository check. Reading the restored bytes against frozen B found that all 120 retained A's data. An integrity check can prove an archive is consistent with what was saved while still missing a source edit. The [earlier control](https://github.com/sclsj/restic/actions/runs/53179734430) closed the mappings before the partial-sample comparison. The resulting extra chance for event delivery makes that a different experiment. Neither comparison measures the frequency of missed processes on a real Mac.

## Detecting unintended full traversal

The [first rolling test](https://github.com/sclsj/restic/actions/runs/53179651964) rejected the third transition on both systems. Although the restored contents matched, the hybrid issued 9,916 opens and 303 directory reads, the same as the forced reference. All 8,321 untouched entries were reached. The indexed control opened 118 paths. This is a full source walk despite the CLI reporting a selective run.

Device history sets the recursive field on every returned event as a precaution. The [instrumented rerun](https://github.com/sclsj/restic/actions/runs/53180956753) showed a directory inode metadata event at the selection boundary with raw flags `0x20400`. The [final hybrid-specific rule](../internal/fsevents/hybrid.go) handles only that exact flag combination by relisting the root, rereading direct files and keeping descendant invalidations from all three signals. A recursive request, compaction, rename or other unresolved notification covering the selection aborts. Existing FSEvents-only modes retain their original behavior. The exception assumes that deeper edits can be identified separately and remains experimental.

Both intermediate jobs stopped reporting after the indexed publication of the fourth increment. GitHub recorded lost runner communication for [15](https://github.com/sclsj/restic/actions/runs/53180956753/job/164684335706) and [26](https://github.com/sclsj/restic/actions/runs/53180956753/job/164684336092). The cause is unknown. A [queued duplicate](https://github.com/sclsj/restic/actions/runs/53182840900) was cancelled before starting. The [completed run](https://github.com/sclsj/restic/actions/runs/53183754983) kept all mutations, all 129 untouched directories and every restore check, reduced only the added untouched files, and advanced the device cursor without generating extra journal padding on every step. On the third transition each hybrid opened 648 paths versus 2,236 for the forced reference. Both systems completed all eight comparisons. No interrupted, failed or cancelled result contributes to the timing tables. The [initial sizing failure](https://github.com/sclsj/restic/actions/runs/53167206245) on macOS 15 was resolved by separating the small fixture's free-space check from full profile generation.

## How a file is selected

1. The seed reads everything. It records previous paths for inode and stream IDs, prior hard-link names, exclusion dependencies, xattrs, resource forks and tracked or compressed owners. Both competitors start with the same index, including the extra alias records. The indexed control uses its normal replication receipts and fork checks. Building the common seed and copying the index into each test repository are outside the incremental timings.
2. The [sampler](../packaging/macos/hybrid/writers.c) queries the fixture process and its registered child PIDs just before and after snapshot creation. It records writable file descriptors and **all** visible file mappings on the source device, including read-only mappings, with full-width inode IDs. It checks process start times, capacity limits, iterator progress and terminal status. Losing a registered PID or a required query aborts the experiment. An unknown PID cannot trigger that check.
3. The [hybrid CLI](../packaging/macos/hybrid/lab.go.txt) checks the endpoint UUIDs, selected root and volume. It replays the Data device journal from a device cursor saved before the prior snapshot. The initial cursor must pass a separately observed setup marker outside the selection. It requires history overlap, a completed replay and a consistent store. The normal FSEvents backup mode is disabled because this experiment calls the history reader directly. Replay runs through collection time and can conservatively include changes after the snapshot. A separate native APFS query compares the old and new pins. The hybrid never requests the replication delta.
4. The [planner](../internal/archiver/hybrid.go) looks up native and sampled IDs in the old index. It revisits every known alias, dependency and unresolved metadata owner, marks ancestors and vetoes reuse for dirty event paths or covered subtrees. Reached directories are relisted. A reused subtree contributes its previous tree ID. No expected mutation list or verification manifest enters planning. Old postings are retained conservatively, so high churn can increase future work.
5. Each method publishes into its own clone. An invalid plan or attempted rebuild fails the benchmark. Each successful backup must name the pinned source, use the expected parent, restore correctly and pass `restic check`. The forced backup reads the entire frozen selection separately. Root tree IDs, file counts and logical bytes must agree before a result is accepted. In a chain, each method advances with its own previously published snapshot. Test repositories are disposable, including the intentionally damaged control.

## What the timers and access counts mean

Each time runs through CLI exit and publication. The hybrid includes both process samples. Shared fixture setup, cursor preparation, APFS capture and mounts, repository cloning, restores, verification and the separate forced reference are excluded. Measurements include comparison acquisition and encrypted index loading and installation. The Data volume queries can process unrelated VM activity. The methods run sequentially, so filesystem cache state and background work vary. Both use four Go processors, a 3 GiB Go memory target and local storage. Results describe these workloads and runner builds. A machine-wide writer census would have different cost and coverage.

The [filesystem probe](../packaging/macos/hybrid/overlay.py) counts calls at the frozen source boundary independently of the planner. The five numbers in each receipt are OpenFile calls, Lstat calls, Readdirnames calls, names returned and OpenFile or Lstat calls at or below the untouched subtree. These are API counts, including directory opens, and do not measure individual storage reads. The untouched subtree has 129 directories and 8,192 files. The eight-step rerun has 512 files across the same 129 directories to limit repeated writes on the hosted VM. Each incremental must make zero opens or stats there and perform fewer directory reads, enumerate fewer names and make fewer combined opens and stats than the forced reference. The seed and reference must both reach the subtree. The test requires actual skipped directories even for quiet deltas. Index processing and volume-wide native comparison still cost time.

## Counterexamples exercised

| Suite | What the independent checks cover |
|---|---|
| [Mutation](../packaging/macos/hybrid/cases.py) | Pinned seed 9127, 722 applied operations out of 723 attempted per build. The [witness set](../packaging/macos/hybrid/verify.py) checks changed bytes for all 71 historical paths including 26 with equal inode, size, mtime and ctime. Includes closed hole punches, restored mtime, open and detached mappings, read-only survivors, an edit between samples and committed SQLite WAL and SHM changes. SQLite recovery is checked in a private copy. |
| Stress | Plain, shared and split clone mappings, outside aliases, swapped and replaced names, orphaned mappings, exclusion removal, two pressure cohorts, resource forks including one changed byte among 65 owners, holes, shrink and refill boundaries, inline and external xattrs. |
| [Workers](../packaging/macos/hybrid/workers.py) | 32 processes with held, mapped, aliased, closed, transient, protection-downgraded and reader-only cases. The 224 changed names include aliases. Also 32 unchanged mapped controls and 120 single-link mapped files with quiet ancestors and independently verified equal stat fields. These are synthetic analogues. They do not identify the cause of any change on a personal Mac. |
| [Extended](../packaging/macos/hybrid/extended.py) | 81 historical cases across three deltas plus 15 logical paths for compression, expansion, replacement, cloning and hard links. Includes asynchronous and vectored writes, clone and directory operations, ACLs, named forks and writes after unlink or move. Verified 79, 51 and 10 changed cases and 5, 11 and 0 stat-silent cases respectively on both builds. Compressed seeds are expanded before restoring B. Physical compression layout is outside this comparison. |
| [Rolling](../packaging/macos/hybrid/rolling_cases.py) | Eight deltas through a quiet generation and recreation of a learned fork. Includes writes through saved directory descriptors after a rename, a checkpointed WAL, split mappings over three writes, a replaced alias, pressure on successive snapshots, 16 same-shaped directory swaps, 16 subtree replacements and 24 alias swaps. |
| [Policy](../packaging/macos/hybrid/policy.py) | Revealing and hiding files by size, Time Machine attributes, cache signatures and marker headers. Writes through a filtered alias use the alternate Data spelling. The verification filter derives inclusion from the frozen fixture independently. |
| [Sparse](../packaging/macos/hybrid/sparse.py) | 64 sparse disks of 32 GiB each, all-hole control, four hole punches, four truncate-and-regrow edits and boundary writes. Sparse restore uses an independent byte comparison that skips only holes reported by both sides. |
| [Missing writer](../packaging/macos/hybrid/negative.py) | A second hybrid publication deliberately omits one process from both samples while keeping all 32 children, native comparison and actual device history. Compare restored bytes to both endpoints on an isolated clone. This diagnoses a coverage gap separately from the complete-sample timing. |

The historical sets overlap. Name exchange returned errno 45 and resource-fork hole punching returned errno 25 on both builds. Neither operation counts as successful coverage. The independent [restore verifier](../packaging/macos/hybrid/verify.py) checks selected names, contents, both directions of link topology, symlink targets, FIFO type, mode, ownership, ACLs, flags, xattrs including resource forks, birth time and mtime. It does not require atime or ctime restoration. The large profiles compare full root IDs and restore selected witnesses. A shared restic bug can survive agreement between methods.

## Reproduction

The workflow selects jobs by commit message on the test branch. Use `[matrix]` for mutation, stress and workers, `[extended]`, `[rolling]`, `[policy]`, `[controls]` for sparse and omitted-writer cases, `[omitted]` to repeat only the live missing-writer test, and `[scale]` for both full profiles. The push must touch a workflow or experiment input covered by the path filters. Historical fixtures are pinned to `7c7a0a6a` and `3d9a6a0b`. The runner creates a separate local APFS state volume. Never run the hosted setup against a personal volume.

The [receipts](apfs-hybrid-receipts.jsonl) contain one row per accepted transition. Keys in the methods object follow execution order. CPU and sampled process I/O cover the CLI alone. The Python sampler is included only in the hybrid wall time. The [reducer](../packaging/macos/hybrid/report.py) accepts a full job log or the benchmark log from the job artifact. Run from the repository root with the numerical job ID in JOB.

```sh
gh api "repos/sclsj/restic/actions/jobs/$JOB/logs" | python3 -B packaging/macos/hybrid/report.py "$JOB"
python3 -B packaging/macos/hybrid/report.py check < docs/apfs-hybrid-receipts.jsonl
go test -short ./internal/archiver ./internal/apfs ./internal/fsevents
python3 -B -m unittest discover -s packaging/macos/hybrid/verify_tests
python3 -B -m unittest discover -s packaging/macos/hybrid/writers_tests
```
