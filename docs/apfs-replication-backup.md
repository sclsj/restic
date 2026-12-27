# APFS replication in the restic archiver

27 December 2026 · Experimental work on [a branch](https://github.com/sclsj/restic/tree/test/apfs-replication-stable3-20261227) rooted at [Stable 2 candidate 93aaf308](https://github.com/sclsj/restic/commit/93aaf3088e1984797d4bf9e8ee6331d33bd308b5). No production change.

## Recommendation

Keep the guarded walk as the default. Keep replication experimental as an additional check for silent writes. Do not offer a promise of complete verification based on this interface. The private generator supplied useful evidence even when both existing incremental strategies agreed on stale bytes under fault injection. Its work still includes scanning unrelated filesystem records, reading changed payloads for the volume and walking the selected tree. There is no proven safe directory-skip rule.

## Four-way results

**All 164 standard method results on 41 frozen pairs across 22 jobs had identical published tree IDs within their pair. No fallback was counted.** This includes repeated gates and builds. Of those results, 108 also had separate restore and Darwin metadata verification. The deliberately broken controls below are excluded. No large profile was rerun to improve a timing.

The table gives seconds for discovery through archive publication and mapping commit. The last four columns are specific to replication. Discovery is already included in the replication time. Join is in **milliseconds**. Each row links to machine-readable excerpts containing the build, counters and tree IDs. The [TSV](../packaging/macos/replication/measurements.tsv) includes all phases, including quiet, rewrite, append, writer transitions and additional seeds.

| Fixture | Walk s | Native s | Replication s | Forced s | Discovery s | Join ms | Positive names | File starts |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| [Short, 9,065,282](../packaging/macos/replication/evidence/160909555996.txt) | 2270.30 | 2651.20 | 2556.96 | 3698.01 | 217.04 | 242.834 | 254 | 372467 |
| [Long, 9,268,755](../packaging/macos/replication/evidence/160909556015.txt) | 1894.14 | 2552.66 | 2385.61 | 3168.40 | 203.66 | 382.877 | 341460 | 710340 |
| [Short warm](../packaging/macos/replication/evidence/160909555970.txt) | 1758.61 | 1989.42 | 2257.46 | 2439.39 | 138.51 | 210.061 | 0 | 372217 |
| [Long warm](../packaging/macos/replication/evidence/160909555997.txt) | 1889.08 | 2238.94 | 2045.12 | 3138.16 | 206.14 | 337.684 | 0 | 371866 |
| [10M, 1M edits](../packaging/macos/replication/evidence/160909555967.txt) | 789.53 | 918.15 | 1232.74 | 1314.16 | 178.73 | 0.772 | 1000000 | 1000000 |
| [2M parallel](../packaging/macos/replication/evidence/160901344873.txt) | 130.71 | 167.66 | 187.23 | 244.96 | 38.09 | 0.494 | 224 | 224 |
| [Reduced long](../packaging/macos/replication/evidence/160901344764.txt) | 167.86 | 203.15 | 213.21 | 209.04 | 62.36 | 4.751 | 341460 | 391586 |
| [Reduced short](../packaging/macos/replication/evidence/160901344865.txt) | 26.01 | 63.13 | 57.29 | 35.79 | 25.52 | 16.002 | 254 | 49509 |
| [2 TiB rewrite](../packaging/macos/replication/evidence/160901344811.txt) | 5.37 | 40.28 | 32.34 | 3.79 | 28.83 | 6.961 | 8 | 8 |
| [Growth short](../packaging/macos/replication/evidence/160901344817.txt) | 3.68 | 44.84 | 44.38 | 3.94 | 41.27 | 0.644 | 2 | 2 |
| [Growth long](../packaging/macos/replication/evidence/160901344772.txt) | 1.06 | 32.60 | 39.05 | 1.69 | 37.79 | 7.45 | 10 | 10 |
| [Open writers](../packaging/macos/replication/evidence/160901344841.txt) | 0.07 | 34.47 | 22.58 | 0.07 | 22.52 | 0.757 | 15 | 15 |
| [Mutations 9127](../packaging/macos/replication/evidence/160902780080.txt) | 0.46 | 36.22 | 32.99 | 0.69 | 32.55 | 18.678 | 710 | 720 |
| [Split clone](../packaging/macos/replication/evidence/160901344822.txt) | 0.12 | 52.00 | 43.17 | 0.12 | 43.07 | 0.588 | 8 | 8 |

The next table adds the measured B capture, mount and repository fork/open time in seconds. The final column compares replication to walk on the discovery-through-commit times above. All five are fresh controls in the [same run](https://github.com/sclsj/restic/actions/runs/52038868315), on 25G342.

| Fixture | Walk with prep | Native with prep | Replication with prep | Forced with prep | Extra time vs walk before prep |
|---|---:|---:|---:|---:|---:|
| Short, 9,065,282 | 2298.38 | 2681.32 | 2586.40 | 3726.00 | 12.6% |
| Long, 9,268,755 | 1897.88 | 2559.15 | 2389.93 | 3175.61 | 25.9% |
| Short warm | 1794.30 | 2024.34 | 2293.01 | 2474.71 | 28.4% |
| Long warm | 1893.42 | 2244.36 | 2049.66 | 3143.97 | 8.3% |
| 10M, 1M edits | 809.70 | 936.20 | 1250.98 | 1335.22 | 56.1% |

Selected replication resource counters use decimal MB. Driver counts include other activity in the VM. The process high water through the replication phase in these jobs was 2.34–3.03 GB, including previous work.

| Fixture | Stream MB | Payload MB | Next map MB | Opens | CPU s | Driver read MB | Driver write MB | Backend sent MB | Backend received MB |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| Short, 9,065,282 | 278.61 | 277.22 | 111.98 | 10693343 | 2056.05 | 40910.72 | 350.67 | 52.23 | 1046.38 |
| Long, 9,268,755 | 15018.16 | 14897.02 | 164.17 | 10966589 | 2029.99 | 68964.19 | 3335.63 | 1545.54 | 1051.92 |
| Short warm | 191.11 | 189.49 | 112.04 | 10693343 | 1883.74 | 39316.77 | 334.88 | 0.00 | 1045.57 |
| Long warm | 212.82 | 212.75 | 162.13 | 10966589 | 1617.61 | 38833.54 | 243.09 | 0.00 | 1080.24 |
| 10M, 1M edits | 2637.82 | 2400.14 | 3.20 | 10101001 | 1194.68 | 16235.08 | 1257.22 | 426.70 | 588.86 |

Replication beat native on three of the four full-size profile runs. The walk was faster on all four, as well as the ten-million-file scale test. Every method still made 10,693,343 opens on short and 10,966,589 on long. A reverse lookup speedup cannot eliminate the full scan by itself.

* **Few changes.** Replication hit 254 selected names on short, exactly as many as the walk started reading. Native and replication each started 372,467. Their single-link restriction remains important under missing-ID faults. The stream alone took 217 seconds. In the two-million-file parallel case, all three guarded modes started 224 files. The walk still finished 56.5 seconds before replication.
* **Many changes.** On long the stream included 14.90 GB of write payload and the matrix observed 341,460 selected hits. Each of native and replication started 710,340 files. Replication read 68.96 GB at the driver, compared with 27.87 GB for walk, 54.21 GB for native and 300.11 GB forced. All four sent about 1.55 GB to their local backend. On the ten-million-file run all three incrementals started one million files. Replication paid another 178.73 seconds to acquire the stream and 1,054.01 seconds archiving.
* **Quiet pairs.** Neither full warm stream hit a selected name. The walk started zero file reads. Replication and native each started 372,217 on short and 371,866 on long. Replication still drained 191.11 and 212.82 MB respectively. The source device handles more than the selected paths. The archive counts alone would understate discovery I/O.
* **What coverage means.** Equal hit and walk counts do not establish set equality or completeness. Only the independently compared trees, restored subsets and fault controls support the correctness claims here. The old reverse join added zero unique IDs on the five large runs. It added owners on the adversarial split fixture. Keeping the join is a conservative defense for that ambiguity. No independently proven speed gain is attributed to it on ordinary files.

## Prototype

The new [backup option](../cmd/restic/cmd_backup.go) is `--apfs-replication-diff`. It requires `--use-fs-snapshot --one-file-system` on the Data volume with strict inode and ctime checks. It rejects simultaneous native, FSEvents, bootstrap and snapshot-diff methods. The flag defaults to off. Repository trees, packs and snapshots retain the existing format. The local selection fingerprint has a separate opt-in field omitted for all older modes. No previous cache or checkpoint is converted.

1. On a full read, collect the frozen stream identifier in the [same no-follow getattrlist](../internal/apfs/generation_probe_darwin.go) as device, inode and generation. The live and frozen samples remain separate. A missing clone attribute cannot be interpreted as an identity mapping. The existing walk calls [Observe](../internal/apfs/replication_owners.go) for each selected regular name, after exclusions. No second APFS source pass or replica is needed.
2. The published restic tree is the inode-to-path index. A local sidecar records exceptions to stream ID = inode, plus each linked name. Each row is 32 bytes, comprising a 64-bit stream, 64-bit inode and 128-bit SHA-256 path prefix digest. A digest is a path fingerprint, never a way to recover a name or authorize reuse. Plaintext paths and payloads are absent. Numeric IDs and digests are visible to the local cache owner. The index is a sequential file, with a 256 KiB buffer and a 33,554,432-row cap. During replacement the old and staged files may coexist. Updating it rebuilds the sparse exception list during traversal. There is no second enumerator, random-write database, or assumption that old names persist.
3. [Publication](../cmd/restic/replication_backup.go) requires a real, non-null published restic ID, complete source processing, no worker failure, fresh source validation, volume confirmation and the observed file count matching the archive summary. A temporary file is flushed, synced and renamed. The existing repository-key-authenticated local baseline stores its digest and counts **last**, scoped to repository, mode, selection, host, parent snapshot and APFS volume and snapshot identities. A crash between renames can lose availability of the old mapping. A digest mismatch then forces a reread. A killed process can leave an unused temporary file. A no-op without a newly published ID does not advance the mapping. The previous view remains subject to macOS retention.
4. On the next run, borrow the exact previous APFS view and revalidate the mounted devices, UUIDs and ordered transaction IDs before and after the [private source stream](../internal/apfs/replication_darwin.go). No ASR target is allocated. The [bounded decoder](../internal/apfs/replication.go) checks UUIDs, framing, length, CRC32C, endpoint order at the driver boundary and EOF. It keeps positive IDs from keys, directory entries, private stream associations, writes, deleted ranges and holes. It discards data after the integrity calculation. Limits include a 4 MiB input buffer, a little over 1 MiB per record, 128 GiB of wire data and 8,388,608 candidate IDs before final compaction. Slice growth, temporary join results, restic and system memory are extra. An unrecognized operation, bad checksum or exceeded limit discards the plan.
5. Join the changed IDs to the previous sidecar in one sequential pass, accepting extra invalidations only after validating the whole file. Resolve both current inode and current stream in the ordinary archive walk. This removes the earlier [two-endpoint pathname query loop](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/apfs-source-stream.md). It also covers a previously split clone when the only delta is a write under its unchanged, non-inode stream ID. The old reverse association and the independently obtained current ID are deliberately redundant. A shared stream can cause extra reads. Alias names and renamed descendants are visited, not inferred from a directory event.
6. [The archiver](../internal/archiver/archiver.go) uses an affirmative hit only to veto reuse. It keeps strict single-link, stat, per-open generation and repository blob checks. It walks all directories. Missing per-file identity forces a read and blocks publication of the new mapping. Failed preparation, missing or corrupted baselines, vanished old snapshots, unsupported builds or unavailable private APIs trigger an explicit forced read. An invalid current source still aborts. Existing verified WAL resume may reuse its own checkpoints, with no fresh parent reuse and no mapping promotion. There is no replication-specific checkpoint format.

A hole, regrowth, SQLite file, renamed file, metadata-only edit or replacement is archived through restic's existing file and metadata paths. Positive events force ordinary content reads even if the stream already delivered the data. The prototype cannot use arbitrary write bytes as complete final file contents. Reusing those bytes directly would require proving ownership, EOF, zero-fill, clone sharing, xattr forks, old chunk identity, selection and ordered range semantics. No raw stream is written to disk or uploaded. Stream data from outside the selected root still passes through memory.

## What the correctness tests establish

The [first multi-build gate](https://github.com/sclsj/restic/actions/runs/52037618857) exercised both 24H241 and 25G342 on disposable ARM64 machines. Seed 9127 applied 722 of 723 operations. Only name exchange was unsupported. Each of the four methods published and reloaded its result. Each restore matched frozen B on bytes, link groups, targets, ownership, mode, ACLs, flags, xattrs, birth time and mtime. SQLite integrity and committed rows were checked on a disposable copy. Atime and ctime are outside this restore guarantee. The [post-restore witness list](../packaging/macos/replication/verify.py) was checked separately against A and B. All 71 historical Time Machine witnesses actually changed, including all 26 silent witnesses. The planner received no list of expected edits.

| Separate fault injection | Walk differences | Native differences | Replication differences |
|---|---:|---:|---:|
| [24H241, seed 9127](https://github.com/sclsj/restic/actions/runs/52037618857/job/160899800803) | 26 | 26 | 0 |
| [25G342, seed 9127, optimized](https://github.com/sclsj/restic/actions/runs/52038868315/job/160902780080) | 26 | 26 | 0 |
| [24H241, split and shared clones](https://github.com/sclsj/restic/actions/runs/52037618857/job/160899800830) | 6 | 4 | 0 |

The test wrapper removes the generation veto and supplies an empty native change function only in the diagnostic runs. These comparisons use published trees and the real A→B stream. The normal guarded methods passed with their guards enabled. Independent A/B comparison confirmed five clone fixture changes. One extra name was a hard link. The prior mapping supplied three additional owner IDs on 24H241. With the ordinary strict link veto, two alias differences disappear even without a native ID.

**The independent signal has a limit.** The [all-silent test](../internal/archiver/replication_silent_test.go) also supplies an empty replication set and deliberately serves different parent bytes while all other observations stay fixed. All three incrementals then published the stale bytes. This reproduces the information loss in the [original test](https://github.com/sclsj/restic/actions/runs/51961484443), not a claim that APFS produced that combination. Frozen data cannot certify unflushed changes that have not reached the snapshot. The [prior repeated-mapping experiment](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/apfs-source-stream.md) found exactly that visibility boundary.

The [actual CLI recovery run](https://github.com/sclsj/restic/actions/runs/52038614102/job/160901836694) performed a seed, incremental, verified restore and hard-link comparison, corrupted the owner file, observed a forced read, reused the rebuilt baseline, changed the exclusion selection and observed another forced read. The final repository read-data check passed. Neither fallback is included in performance results. [Unit tests](../internal/apfs/replication_test.go) exercise short inputs, corrupt frames, cancellation, wrong counts, missing identity, truncation and incomplete joins. No claim of exhaustively testing inode reuse, all firmlink combinations, encrypted/compressed volume variants, forced publication failure during every filesystem operation, adversarial cache writers or snapshot loss at every race boundary is made.

The [restart test on 25G342](https://github.com/sclsj/restic/actions/runs/52055605152/job/160956579481) used a [Go build overlay](../packaging/macos/replication/restart.sh) only on the disposable runner. An injected failure immediately before saving the restic snapshot left one published snapshot and both original mapping files byte-identical. After the live file changed, a normal restart restored the previous frozen bytes and hard-link group from the pinned checkpoint. Resume explicitly declined fresh parent reuse and left the mapping alone. The new parent therefore caused a forced read on the next run. Removing the borrowed snapshot from the **in-memory inventory** also caused a forced read. No system snapshot was deleted by the injection. Each rebuilt backup restored correctly. A final ordinary stream incremental and a repository read-data check passed. See the [diagnostic excerpt](../packaging/macos/replication/evidence/restart-160956579481.txt). These are separate from the timed matrix.

## Cost of the ownership index

The [one-million-observation microbenchmark](../packaging/macos/replication/evidence/recovery-160901836694.txt) isolates the sidecar. Inputs are synthetic stream and inode pairs supplied by the test. Each column includes sync and rename where applicable. One sample per distribution on 24H241. The first sync on the empty file alone cost 50.3 ms.

| Exception fraction | Rows | Disk bytes | Seed ms | Join ms | Maintenance ms | Rebuild ms |
|---|---:|---:|---:|---:|---:|---:|
| 0% | 0 | 0 | 93.63 | 0.07 | 59.67 | 37.78 |
| 1% | 10,000 | 320,000 | 42.78 | 1.06 | 61.13 | 45.23 |
| 100% | 1,000,000 | 32,000,000 | 164.30 | 40.84 | 203.24 | 140.93 |

This excludes filesystem sampling and the cost of a full backup to recover a lost baseline. The real seed and archive timings include observation, path hashing, buffering and the frozen attribute lookup. Stage and manifest overhead are outside the matrix. Recovery is expensive because an untrusted baseline triggers content reads. Keeping the full guarded traversal makes rebuilding a sequential sidecar straightforward. There is no separate journal of per-change updates. No incremental-update speedup is claimed.

In the reduced long profile, joining 50,126 old exceptions took 4.75 ms, with 1,699,584 B committed for B. The previous 103.64 s two-endpoint path loop is absent. This join only adds old owner IDs. The actual names still come from the archive walk, which cost 150.84 s including file reads and repository work. The earlier standalone source experiment used different endpoints and file lengths. Subtracting its time from these results would overstate the benefit. The primary savings established here are elimination of the separate lookup pass, bounded streaming without a second volume, and a measured small sidecar. Neither payload reuse nor a complete incremental namespace index was established.

## Apple interfaces and possible shortcuts

The [hosted inspection](https://github.com/sclsj/restic/actions/runs/52054940855) used [a read-only decoder](../packaging/macos/replication/interfaces.py). It walks the export trie of the mapped private APFS framework, decodes direct ARM64 branches and references to constant option keys, locates backupd through its launch daemon, checks symbol-stub calls in tools and searches the installed SDK. It does not invoke the candidate purge, restore or other maintenance interfaces.

| ARM64 build | Framework exports | ASR direct Prepare / Read sites | Prepare references to alignment / CRC, image-relative |
|---|---:|---|---|
| [24H241](../packaging/macos/replication/evidence/interfaces-160954449020.txt) | 139 | 0x10002dbb4 / 0x10002dd14 | 0x29e6c / 0x29eac |
| [25G342](../packaging/macos/replication/evidence/interfaces-160954448618.txt) | 158 | 0x10002da88 / 0x10002dbe8 | 0x29858 / 0x29898 |

* ASR calls `APFSStreamCreatePrepare`, `Read`, `EstimateProgress` and `Finish` in code. The first, second and fourth are the private functions exercised directly in this experiment. CRC-checked output tied to both UUIDs establishes actual use. The matching search in `/System/Library/CoreServices/TimeMachine/backupd` found no such direct stub calls. A static search cannot exclude helpers, indirect calls or unexamined code.
* The two creation keys observed are `com.apple.apfs.stream.create.read.alignment` and `com.apple.apfs.stream.create.embed.crc`. The skip-snapshot key is on the restore side. Read reaches an internal flush routine. The [Monterey trace](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/apfs-replication-investigation.md) follows the private user client to a record merge that can compare equal keys and read changed payload. Neither progress nor fingerprinting provides a file list. No demonstrated way to ask for just metadata, changed ranges without data, or one selected subtree emerged.
* On 25G342 the additional private `APFSPurgeExtentIteratorIterate` calls `iterate_purge` at +0x2f0b0, then gets and sets purgeable-extents state. Creation references urgency, options and batch size. The saved cursor includes atime. This supports a purgeable-space interpretation. There is no demonstrated snapshot-pair input or arbitrary write coverage. The free-extent histogram and capture preallocation exports provide no evidence of such a query either.
* Apple's [on-disk APFS reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=110) describes a snapshot extent delta tree identifier. The presence of an on-disk object does not supply userspace access semantics, complete pathname coverage or a supported interface for resolving its owners on a mounted volume. Apple's [volume replication presentation](https://developer.apple.com/videos/play/wwdc2019/710/?time=1331) describes the scope of serialization. The hosted images did not have a separate kernel extension at the historical path. This investigation cannot rule out another kernel facility.
* [Darwin extended attributes in getattrlist](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/sys/attr.h#L513-L523) and [their VFS handling](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_attrlist.c#L2274-L2282) provide a forward observation for a known file. Equating `ATTR_CMNEXT_CLONEID` with the private data stream is empirical. The [Time Machine trace](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/time-machine-incremental-investigation.md) shows a private next-sibling APFS control and `fsgetpath_ext` loop for a **known inode**. One stream can have multiple owning inodes. An old link ID can also be gone at B. A single parent ID or `openbyid_np` cannot enumerate those owners. `F_LOG2PHYS_EXT` on open files provided useful corroboration for changed physical mappings in the earlier controlled experiment. It requires locating those files first.

Only macOS ARM64 builds 24H241 and 25G342 with cgo can attempt the private stream. The exact production target, ARM64 Monterey 12.6.7 (21G651), has static evidence only and remains outside the allowlist. No local backup, snapshot or native test was requested for this phase.

## How the measurements were made

[Small gates](https://github.com/sclsj/restic/actions/runs/52037618857), [intermediate groups](https://github.com/sclsj/restic/actions/runs/52038438315) and the [final matrix](https://github.com/sclsj/restic/actions/runs/52038868315) ran on disposable GitHub-hosted ARM64 machines. The [driver](../packaging/macos/replication/run.sh) builds the real CLI before importing the test harness and synthetic [generator revision](https://github.com/sclsj/restic/tree/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles) used for Stable 2 regression. The [test harness](../packaging/macos/replication/strategy.go.txt) uses actual mounted A and B, the same file selection and sparse processing, and fresh local repository forks from one published A. No method-specific prewarmed repository cache. These are archiver backups, including repository writes and snapshot publication. The separate CLI tests include baseline authentication, checkpoint and command-line behavior.

The seed walks A and records owners. Native discovery is performed before the seed and replication discovery afterward, against the same frozen pair. Archive order is forced, walk, native, replication. No deliberate OS cache flush. Each warm **pair** has two different snapshot UUIDs with no further intentional fixture change. Large warm jobs regenerate the post-mutation fixture on separate machines. They measure logical quiescence, not a repeated CLI invocation in the same process. Runner load, non-fixture volume activity and kernel caching can influence times. Each number is one observation. The intermediate group used a redundant inode lookup removed for the final matrix. Comparisons between builds or different workloads are descriptive.

See the [complete measurement table](../packaging/macos/replication/measurements.tsv) and [per-job excerpts](../packaging/macos/replication/evidence/).

* `total_ms` sums discovery, reverse join, archive and owner commit. The archive timer surrounds `Archiver.Snapshot` including selection, traversal, current owner observation, data reads, chunking, tree construction, writes and publication. `load_calls_ms` and `save_calls_ms` are cumulative backend durations inside it, potentially overlapping. Do not add them again. Traffic and operation counts cover those backend calls, excluding validation and fork creation.
* `with_prep_ms` adds the new endpoint capture, shared pair mount and that method's repository fork/open/index setup. This is an additive estimate from measured stages, not an independently timed CLI process. Creation of snapshot A, the initial seed, fixture mutation, ancillary diagnostics, teardown and verification are outside both incremental totals. The logs retain the separate snapshot times, seed cost and mapping sizes. Timing a common two-view mount charges some setup the walk would ordinarily avoid.
* `cpu_ms` sums user and system time for the same stages as `total_ms`. `peak_to_date_B` is process-wide macOS maximum RSS so far, including earlier phases within that test process. It is unsuitable for ranking isolated incremental memory. `task_*_B` uses process disk counters. `driver_*_B` measures the block storage driver deltas around those stages including unrelated VM activity. Neither reports isolated physical host SSD traffic. A blank means unavailable. The earliest gates lack driver and backend timing counters.
* `opens` counts archiver filesystem opens including directories and metadata. `file_starts` counts file content callbacks, including available sparse optimizations. These are not counts of device syscalls. `positive_names` counts selected names hit by a stream or inode ID, including conservative positives. A hit need not represent a changed file. The difference between this and file starts includes the existing guards, including single-link restrictions.
* `repo_alloc_B` sums allocated file blocks in that fork after publishing. It can count shared APFS blocks. Old and staged mapping sizes bound the two normal sidecar files before filesystem rounding. There is no stream spool or replica volume. Peak system scratch, snapshot pinning cost, orphan staging files after a hard kill, and transient storage internal to APFS are unmeasured.

### Verification and reproduction

The harness reloads every published snapshot, checks parent and tree and compares with the forced result. Restores are separate from timed backups. Seed 571, seed 9127, small controls, clone, open-writer, 10,000-file parallel, sparse and growth tests include restore checks. The larger directory, volume and scale runs use the forced published tree as oracle. Their agreement cannot detect a bug common to all four methods.

The [sparse verifier](../packaging/macos/replication/sparse.py) compares bytes over the union of reported data extents on source and restore and checks logical lengths. The five 2 TiB phases cover 64 files, 2,199,023,255,552 logical bytes and 11,403,264 bytes compared per side per restore. Both sides report holes over the remaining intervals. This checks logical zero behavior subject to the filesystem's extent reporting. It does not force the disk to transfer 2 TiB of zeros or require identical physical layouts. Metadata verification runs separately.

The [matrix workflow](../.github/workflows/replication-matrix.yml) is scoped to this experimental branch and changes to its stage file. Each stage checks prior successful jobs. Its large jobs depend on both fresh gates, use independent runners, disable fail-fast and retain partial logs on failure. The [evidence workflow](../.github/workflows/replication-evidence.yml) rebuilds the TSV from checked-in rows on Linux and compares it byte for byte. It does not launch a Mac benchmark. To audit a retained job on a disposable runner with repository access, use the reducer as follows.

```sh
gh api repos/sclsj/restic/actions/jobs/160909555967/logs |
  node packaging/macos/replication/report.mjs select > selected.txt
diff -u packaging/macos/replication/evidence/160909555967.txt selected.txt
node packaging/macos/replication/report.mjs > rebuilt.tsv
diff -u packaging/macos/replication/measurements.tsv rebuilt.tsv
```

## Decision for Stable 3 and the eventual Monterey handoff

Replication supplies independent **positive** evidence in the tested failure class. The absence of a record has no demonstrated completeness guarantee across OS versions, stream types, owners and namespace operations. A perfect map of A cannot supply a missing B record. The safe cost model is volume comparison and payload transfer **plus** a guarded traversal and ordinary reads. Even a perfect positive lookup would leave the traversal. Exposing unselected volume data to a privileged process is an additional cost for selective backups.

Keep the guarded walk for ordinary incrementals. Use the existing guarded native option where separately justified. For higher assurance use a forced reread of the frozen source and compare a verified restore, including metadata and links. Keep this stream code as a research diagnostic, disabled by default. Reconsider only with evidence of a complete, independently validated and cheaper change feed, or a requirement for an explicitly more expensive additional check. Do not enable directory skipping on negative evidence.

For a single eventual 21G651 lab handoff, first verify the framework and record ABI against the exact build on an isolated synthetic volume. Repeat the split/alias and forced-suppression cases, corrupt and remove the index, interrupt publication, verify the old checkpoint, exercise the real selection and volume boundaries, compare frozen bytes and restored metadata, and measure on a representative synthetic corpus. Adding an OS build to the allowlist requires a separate decision. There is no Monterey runtime result in this report.
