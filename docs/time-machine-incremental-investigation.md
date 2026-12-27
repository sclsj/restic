# What Monterey Time Machine can tell us about incremental restic backups

**27 December follow-up.** [APFS can emit source-only changed ranges](apfs-source-stream.md) without a replica. Split clones exposed an ownership gap, and unrelated volume activity incurred measurable costs. These tests do not establish that Time Machine uses that interface.

**Decision, 26 December 2026. Keep subtree skipping disabled for this approach.** A quiet mmap change was missed on both hosted builds. Three real Time Machine FSEvents trials across 24H241 and 25G342 restored the same 71 stale files. The separate ASR replication experiment recovered all of its silent-write witnesses but requires whole-volume processing. Apple has a real way to enumerate the hard links of a known APFS inode. The information needed to *select every inode that changed* remains the limiting factor. The two problems have different failure modes. The separate full-restore acceptance test also fails for the existing forced control.

See the [APFS replication investigation](apfs-replication-investigation.md) for the separate extent comparison, data reads and silent-write evidence.

This is a research branch based on [the synthetic matrix at 1381c197](https://github.com/sclsj/restic/tree/1381c1977357842139d591f9c7721e1101b62764), which includes [the guard at 7333082e](https://github.com/sclsj/restic/blob/7333082e189fa44bbe1f8c777eb6eca813b5103a/docs/native-apfs-diff.md). No change to shipped code, branch policy, repository format or production defaults. The hosted checkout gets temporary instrumentation. A result from an intentionally unsafe control must never be published as a real backup.

## What is actually in the binaries

Static evidence is from the arm64e slice of macOS 12.6.7 **21G651**, APFS 1934.141.2. Addresses below are unslid. The disassembly establishes specific calls and possible control flow. It cannot establish which branch executed in any particular backup. The components include Swift functions, Objective-C dispatch and callbacks. I have not recovered a total ordering or ruled out indirect calls.

| Stage | Evidence in backupd |
|---|---|
| Choose the event source | Marker accessors for event ID, event store UUID and snapshot XID at 0x1000d60c4–128. Reference snapshot and XID checks around 0x100109638, event ID at 0x1001097e8, stable snapshot and snapshot inventory near 0x100109e00. Diagnostics for zero event ID and UUID mismatch at 0x100109b20 and 0x100109cb8. Separate normal, catch-up and deep-scan paths. |
| Replay | Selectors for `initWithEventID:device:useFileEvents:` at 0x1000fce10 and 0x1000fd384. Direct calls to `FSEventStreamCreateRelativeToDevice` at 0x100036530 (flags 0x41 or 0x51 and latency 3 s), schedule, start and asynchronous flush at 0x100036558/560/56c. Stop, invalidate and release at 0x10003677c/7a4/7b0. Do not assume restic's stream configuration is identical. |
| Snapshot comparison | `initForMountpoint:earlierSnapshot:laterSnapshot:` at 0x1000fd0c4/264. `TMSnapshotDiffer` method list maps `readEventsWithError:readBlock:` to 0x100035c24 and `enumerateChangesBetweenSnapshots:error:` to 0x10001431c. Reader installs callback 0x100035da4 and sends the enumeration selector at 0x100035cd4. At 0x100014430–474 the enumerator constructs a 1,000-entry request and calls `fsctl` with **0xc0304a10**, the fork's request. At 0x100014498–4d8 it checks kinds 1–3, passes the ID and kind minus one to the block and continues on a full page. The adapter maps these to 0x880, 0x80 and 0x4080 respectively before forwarding. No path or data stream comes back from that request. |
| Resolve and widen | Evidence for a per-inode flag/attempt buffer at 0x100139990 and 0x100139ac4. Removed-file parent injection at 0x1001349d8. Multiple-link check, all-path lookup and per-path exclusion selectors at 0x10013611c/160/3d4. Root device and APFS selection precede a direct call to `TMAllPathsForInode` at 0x10013687c. The one-path call is at 0x10013669c. A separate direct sibling helper call is at 0x1000879e0. |
| Additional inputs | Changed exclusions and missed reservations at 0x1000a12c0/2f4, retry events for failed coordinated reads and inaccessible protected files at 0x1000a5034–058. The second-pass scan has path, sizing and device checks near 0x1000fe2d4–0x1000ff2e8. The attribute change date check at 0x100136afc has diagnostics for future and missing dates at 0x100136c2c/6d40. These are reasons to add or recheck work. The evidence does not establish a second independent census of every unchanged subtree. |
| Copy | The `cloneAndDeltaOperationWithURL:deltaURL:` selector at 0x10014ba50 and the framework constructor at 0x194950c64 describe a copy action for an item already selected. They supply no evidence of volume-wide content discovery. |

The strategy strings at 0x100108260, 0x10010860c and 0x100108a14 distinguish FSEvents, APFS diff and deep scan. The code supports fallback and catch-up. The likely speed rationale is that bounded event replay can be much cheaper than a whole-volume snapshot comparison. This is an inference from the code and timings below. Apple's [backup guidance](https://developer.apple.com/library/archive/documentation/Darwin/Conceptual/FSEvents_ProgGuide/UsingtheFSEventsFramework/UsingtheFSEventsFramework.html) explicitly treats the history as advisory and recommends periodic sweeps. No Apple guarantee of full coverage or invariant choice order was located.

### A real all-alias path

The shared-cache framework is private. [The read-only decoder](../packaging/macos/tm-evidence/inspect21.py) resolves direct branches through Mach-O symbol and indirect-stub tables. In the arm64e cache, `TMAllPathsForInode` at 0x194990d00 calls `TMSiblingLinkPathsForInode` at 0x194990d74. There is a count-dependent fallback to `TMPathForInode` at 0x194990dc4. The sibling helper's APFS arm assembles **0xc0084a0a** and calls `fsctl` at 0x194990b14. It loads the returned 64-bit ID, tests zero at 0x194990b50, calls `TMPathForInode` at 0x194990b5c, and loops back at 0x194990b8c. A different 32-bit request is on the other branch. `TMPathForInode` calls `fsgetpath_ext` at 0x194990988 with a 1,024-byte buffer and option 0x200. This is direct evidence of a useful Apple post-processing mechanism.

| Interface | Scope and limit |
|---|---|
| `fsgetpath` | Public since macOS 10.13. FSID plus ID yields one path. Use each snapshot mount's actual FSID. Verify component boundaries, device, inode and type without following symlinks. |
| `fsgetpath_ext`, `openbyid_np` | Private in the [Monterey-era header](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/sys/fsgetpath.h#L51-L91). 0x80 suppresses firmlink path rewriting and 0x200 selects real FSID semantics. Neither enumerates names. [XNU open by ID](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_syscalls.c#L4394-L4443) checks privilege, resolves a path and then opens it. [The resolver](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_syscalls.c#L11971-L12149) has access checks and path reconstruction limits. An error cannot prove deletion. |
| `getattrlist`, `ATTR_CMN_FILEID`, `ATTR_CMN_PARENTID`, `ATTR_CMNEXT_LINKID` | SDK attributes for objects or entries already located. A single parent cannot represent every hard link. [XNU can substitute file ID for unsupported link ID](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_attrlist.c#L2224-L2234). Do not treat a returned number as proof of a distinct sibling. |
| APFS sibling links and maps | [Apple File System Reference, pp. 115–116](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=115). Inode plus sibling ID indexes parent and name. The inverse map goes from sibling ID to inode. This describes the format. The APFS next-link and diff command numbers are private. Neither is a supported public change feed. |
| Recursive generation | The SDK defines `ATTR_CMNEXT_RECURSIVE_GENCOUNT`. The existing [probe](../internal/apfs/generation_probe_darwin.go) checks the returned mask and length. Archived Monterey fixtures returned zero/unavailable. No general guarantee of complete descendant data, alias and metadata coverage was found. Do not enable directory statistics on a source to make the probe work. |

For a positive record, expand additions in B, removals in A, and modifications on both sides. Start next-link at the inode on the mounted snapshot root. Feed each result back until zero. Require bounded progress, distinct names, consistent device, inode and link counts, original name accounted for and complete enumeration **before** filtering. Reevaluate both parents, exclusion boundaries, marker files and moved subtrees. A moved directory changes descendant path selection even if its children retain their IDs. Recreate, inode reuse and lost identity require treating the endpoints independently. The same integer is insufficient proof of continuity. Reject escapes, unexpected firmlink spellings, unsupported types, inaccessible paths, ambiguous old-only IDs and unstable mounts.

The prior private Monterey archive (`Native APFS incremental handoff/Evidence/links.log`, inspected read-only) recovered both names for two changed inodes and all 47 additional samples in each view, 46 across parents. Six IDs had no visible path in either view. An unlinked but retained object is plausible. There is no safe universal ENOENT exemption. These prior observations have not been repeated on the target. No private source paths or production manifests are published here.

## Detection and cost

The installed APFS driver's `_handle_diff_snapshots` prepares two iterators at 0xe13a8/3bc. `_snapDiffNext` advances a tree iterator, selects type 3 inode keys and loads fields at +32 and +64 (0xfb2e0–324). The merge compares the ID and these fields at 0xe1534–560. They correspond to change time and write generation in the [inode layout](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=74). This can involve volume-wide metadata work even for a small change set. It does not compare all file bytes. A fast name resolver removes neither this cost nor missing inputs.

* XNU [close](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_vnops.c#L753-L765) and [unmap](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/kern/ubc_subr.c#L2022-L2066) contain conditional event producers. A write can be frozen before notification. Flushing the stream cannot force an as-yet-unemitted event. Descriptor and mapping censuses have races and visibility limits.
* [Hole punching](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/kern/kern_descrip.c#L3136-L3173) goes through VNOP_IOCTL. Monterey `_handle_punch_hole` calls `_update_time` at 0xe0078. No direct `_add_fsevent` call was seen in that handler. This does not rule out indirect notification.
* APFS also has a **separate snapshot replication stream**. Private APFS.framework `APFSStreamCreatePrepare/Read/Finish` reach IOConnect calls at 0x18b762dac, 0x18b763098 and 0x18b763310. Driver user-client prepare checks credentials/authorization at 0x74c68/84, calls prepare at 0x74d44, and chunk creation calls `_delta_create_chunk` at 0x74a50. It traverses trees and emits writes and hole punches (0x4eff0, 0x4f080, 0x4fc54, 0x4fc88). No corresponding stream call was identified in backupd or TimeMachine.framework. This is a privileged replication facility with volume state and data transfer, no established read-only proportional path-list contract. Object-map tracking is also unsuitable for passive observation. Its report handler contains a B-tree deletion call at 0xe77a0. The hosted ASR probe used the system command. The [subsequent source-only tests](apfs-source-stream.md) called the stream API directly. Object-map tracking was not invoked.
* I found no evidence establishing an authoritative backupd dirty-page, WAL, open-writer or sparse-range inventory. Absence of direct imports cannot exclude another service, dynamic lookup or undocumented behavior. The restic controls are independent of the real [Time Machine round trips](#confirmed-time-machine-round-trips) below.

Public XNU 8020.140.41 is explanatory source. It differs from the installed 8020.240.18.701.6 kernel. The APFS implementation and private frameworks are build-specific.

## Reanalysis of completed small fixtures

These are completed **restic** jobs. [15.8.3 / 24H241, seed 9127](https://github.com/sclsj/restic/actions/runs/51539516526/job/159284786483) used 1,539 descendants, 722 operations applied out of 723. [26 / 25G342, earlier smaller mutation suite](https://github.com/sclsj/restic/actions/runs/51353273785/job/158654168522) used 771 descendants. These are different workloads. The [same-seed 25G342 member](https://github.com/sclsj/restic/actions/runs/51539516526/job/159284785795) subsequently completed. Its native preparation took 37,307.754 ms. It reproduced 26, 51 and 5 byte/link errors for raw native, device events and events plus writers, with zero for forced, walk and guarded native and the same 17 baseline metadata errors. There is no cross-machine speed ranking here.

On **each** build the raw-native and device-event archive differences intersect in 25 paths, comprising 24 mapped files and SQLite `db-shm`. The WAL **did have** a native ID in each pair. Device replay missed it, four held conventional writes and five sparse punches. The events-plus-writers control still missed the five punches. The control-gap mapping differed only in raw native of those two modes. SQLite recovery and exact byte equality are separate tests.

[Reanalysis code](../packaging/macos/tm-evidence/replay.py) gives a direct-parent plan every positive in-scope current name from the forced census, including aliases. Among the 26 raw-native differences, 25 had neither a positive parent nor a positive child of that parent. Of these, 24 also differed under device replay. The WAL could cause a listing of the SQLite directory. The source root itself was positive on both runs, so recursively widening that root would reach **everything**. This is an offline test of current-name triggers. It neither reconstructs the old paths of every removed ID nor proves the raw absence of a kernel event. The intersection of two failing archive results is not a measurement of a combined algorithm.

| Build and strategy | Acquisition + archive ms | Opens | File starts | Sent / received B | Repo + cache B | Restore byte, name or link differences | All differing entries |
|---|---:|---:|---:|---:|---:|---:|---:|
| 24H241 forced | 458.065 | 1540 | 765 | 419336 / 238542 | 749568 | 0 | 17 |
| Guarded walk | 311.791 | 1540 | 712 | 419284 / 238542 | 749568 | 0 | 17 |
| Guarded native | 48281.455 | 1540 | 712 | 419384 / 238542 | 749568 | 0 | 17 |
| Raw native | 48335.410 | 1540 | 678 | 410656 / 238542 | 741376 | 26 | 43 |
| Device replay | 292.946 | 1458 | 656 | 400160 / 239077 | 729088 | 51 | 68 |
| Device + writers | ≥305.647 | 1521 | 719 | 416180 / 239077 | 745472 | 5 | 22 |
| 25G342 forced | 191.527 | 772 | 381 | 158043 / 118934 | 335872 | 0 | 17 |
| Guarded walk | 165.858 | 772 | 328 | 157977 / 118934 | 335872 | 0 | 17 |
| Guarded native | 36615.304 | 772 | 328 | 157970 / 118934 | 335872 | 0 | 17 |
| Raw native | 36634.081 | 772 | 294 | 149230 / 118934 | 327680 | 26 | 43 |
| Device replay | 343.657 | 690 | 272 | 138811 / 119470 | 319488 | 51 | 68 |
| Device + writers | ≥212.609 | 753 | 335 | 154866 / 119470 | 331776 | 5 | 22 |

Native acquisition alone took 47,942.204 and 36,465.142 ms. Device replay took 32.954 and 40.509 ms. The sum charges acquisition once plus timed archive, including traversal, file work and local backend calls. The harness shared snapshots, acquisition and warm caches across strategies. Snapshot setup, parent preparation, validation, restore, process sampling and the writer control's full path expansion are outside these sums. The 24H241 pair separately logged 9.816 and 11.871 s for its snapshot steps. File starts are callbacks, not physical reads. Disk is endpoint allocated blocks under the test backend, not peak scratch. Sent/received are instrumented backend bytes, not network measurements. Cumulative Go allocation is not RSS. No per-strategy peak RSS or complete scratch high-water mark can be recovered from the old logs. No complete end-to-end speedup is claimed.

**The restore gate fails even for forced.** The old verifier compared types, names, bytes, symlink targets, hard-link groups, permissions, owners, flags, nanosecond mtime, xattrs and the designated ACL cases. The 17 differences include ACLs, BSD flags and symlink mtimes. The 25G342 artifact breakdown is two ACLs, seven flags and eight link mtimes. The old log label `metadata_or_other_diff` includes content differences. It is not an extra count to add. The old comparator does not exhaustively validate every ACL, birth, access or status-change time. Treat these as independent preservation failures or unverified fields. A forced reread alone cannot fix metadata the restore implementation omits.

## Hosted trial and reproduction

### Completed ID resolution and forced controls

[24H241](https://github.com/sclsj/restic/actions/runs/51600260829/job/159486987110) and [25G342](https://github.com/sclsj/restic/actions/runs/51600260829/job/159486987384) ran the same seed 9127, with 722/723 mutations applied. The [initial attempt](https://github.com/sclsj/restic/actions/runs/51559759991) failed in Python's missing `st_birthtime_ns` field. The completed runs use [exact getattrlist creation time](https://github.com/sclsj/restic/commit/15c1c981f6ce87a6b28ca5c81f19e5b79af7d6d6).

* In each snapshot on both hosts the private sibling iterator recovered exactly four hard links. Three were inside the root and two survived the test exclusion. The in-root native IDs had zero census mismatches. The full volume pass nevertheless reported one identity failure per endpoint. Do not drop unexplained rows. A denied lookup after dropping privileges got EACCES (13), and openbyid_np returned EPERM (1) on both snapshots. This establishes only the observed failure of the tested call. The live firmlink probe returned identical objects for all four spellings, with physical Data paths only for 0x80 and 0x280. This does not establish arbitrary snapshot firmlink behavior.
* The deleted file resolved on A only. The moved peer lacked its own ID and was reached under the old and new directory names. Recreating a file yielded a different inode on both machines. Actual reuse remains untested. Each pair had 977 observed changes and zero unreached paths, but **all** 764 old and 766 new selected directories including root were visited. Twenty-six content changes lacked IDs, including the detached gap and SQLite SHM. The WAL and sample punch did have IDs. A separate [quiet-root challenge](https://github.com/sclsj/restic/actions/runs/51603634504) isolates an mmap write from unrelated ancestor changes.
* Neither green job passes strict restore. Forced, walk, guarded native and shadow fallback match the forced tree and have zero byte/link differences against frozen B. All four have two ACL, seven flag and eight mtime discrepancies on each build. The extended audit additionally found 1,525 atime, 1,473 birth-time and 1,542 ctime differences among 1,542 entries on each forced restore. Counts overlap. Raw native had 26 byte/link errors, device events 51, and events plus writers five (all hole punches).

| Component or sum, ms | 24H241 | 25G342 |
|---|---:|---:|
| Native acquisition | 54,863.406 | 26,277.687 |
| ID resolution A+B | 232.821 | 129.285 |
| Dirty traversal A+B | 86.665 | 76.785 |
| Shadow subprocess including the above two rows and census | 862.257 | 693.483 |
| Native + shadow subprocess + forced fallback archive | 55,963.873 | 27,173.035 |
| Native + guarded archive | 55,146.439 | 26,494.790 |
| Guarded walk archive | 411.253 | 259.304 |
| Forced archive | 423.283 | 378.981 |
| Device replay + archive (incorrect) | 299.118 | 240.403 |
| Device replay + writer-assisted archive (incorrect, excludes sampling) | 279.446 | 245.453 |

These are components and sums from one ordered small test per build, not independent end-to-end benchmarks. A native plan scoped to the volume dwarfed the archive step. The forced and shadow archives read 766 files, walk and guarded native 713. The [reduced evidence](../packaging/macos/tm-evidence/shadow-results.txt) includes exact sent/received bytes, cumulative process RSS and repository disk observations. Peak scratch across temporary roots, isolated process RSS, snapshot setup, independent writer discovery and complete frozen-to-published times are not available. No scaling is justified.

```sh
for id in 159486987110 159486987384
do
  gh api "repos/sclsj/restic/actions/jobs/$id/logs" | python3 -B packaging/macos/tm-evidence/shadow_results.py
done
```

### Quiet-root counterexample

The [macOS 15](https://github.com/sclsj/restic/actions/runs/51603634504/job/159498258438) and [macOS 26](https://github.com/sclsj/restic/actions/runs/51603634504/job/159498258141) repeats add `steady/branch/leaf/data`. Both take A, make a shared mmap write with its descriptor detached, take B before unmapping, then compare the read-only endpoints. Replaying the same native pages with `steady` as the selected root isolates the effect of the other cases.

* In both builds, A and B had different data. The file, leaf, branch and selected root all had equal inode, size, mtime and ctime, and none appeared in the native list. The projected traversal read the root and saw the branch entry but never entered it. `QUIET_CONTENT True unreached [True, True]` demonstrates an omission on both sides. The root itself is not counted among returned child paths.
* With the enclosing busy fixture as the root the same planner reached all 978 observed changes. That incidental coverage hid the miss. Raw native content errors increased from 26 to 27. Failure rows elsewhere on the volume independently require fallback. The real archive continued to force a reread. It was never fed this incomplete projection.

Reproduce the [second pair of summaries](../packaging/macos/tm-evidence/quiet-results.txt) with the same reducer and job IDs 159498258438 and 159498258141. This is a negative result for an ID-driven selective scan. It makes no statement about whether an extent-aware replication stream includes that change.

### Hosted backup attempts

The [capability checks](https://github.com/sclsj/restic/actions/runs/51559161392) established destination setup only. The [first trial](https://github.com/sclsj/restic/actions/runs/51560635930) stopped before backup because an image source remained excluded. The [standalone volume retry](https://github.com/sclsj/restic/actions/runs/51600429681) achieved a full first backup and logged secondary traversal. It failed an incorrect timestamp assumption. [Further diagnostics](https://github.com/sclsj/restic/actions/runs/51603331022) showed capture at 14:23:05 UTC, a matching stable mount and in-progress destination, and a completed destination timestamp of 14:23:16. Equality of source and completion names is not a valid binding test. The [next trial](https://github.com/sclsj/restic/actions/runs/51604153084) checked a unique stable source mount and copy log, one newly created snapshot on each side, the final destination timestamp and a per-pass nonce in both snapshots. It still requires exact endpoint verification. See the [separate ASR study](apfs-replication-investigation.md) for the replication experiment.

### Confirmed Time Machine round trips

On macOS 15.8.3 (24H241), [the first complete round trip](https://github.com/sclsj/restic/actions/runs/51859999849/job/160332508022) and [a repeat with direct backup reads](https://github.com/sclsj/restic/actions/runs/51860313140/job/160333516907) both completed two real backups to the new APFS target. Both jobs intentionally fail their final strict-restore check. No synthetic “success” is substituted for an exact match.

Each pass used blocking `tmutil startbackup` to the sole verified target. The trial checked a single newly retained source snapshot and completed destination snapshot, the unique ordered stable mount and copy from that source during that pass, a new random marker in both views and the mounted latest backup name and timestamp. [The preceding attempt](https://github.com/sclsj/restic/actions/runs/51604153084) showed that even the in-progress name could differ by one second. The final check uses the blocking interval and exact snapshot evidence instead of equating filenames. The source snapshot was mounted read-only by name with UUID/XID revalidated. Pass B was compared to an independent `tmutil restore` under the hosted temporary root. The repeat also hashed the stored files directly on both passes and reread frozen B. No fresh snapshot substitutes for B.

| Observation on 24H241 | First | Repeat |
|---|---:|---:|
| Source XID A → B | 7591 → 7667 | 7593 → 7650 |
| First / second strategy | First backup / FSEvents | First backup / FSEvents |
| Second pass processed events / nodes | 961 / 675 | 961 / 675 |
| Source / restored entries | 1,542 / 1,539 | 1,542 / 1,539 |
| Wrong file content / wrong size | 71 / 2 | 71 / 2 |
| Presence / ACL / flags / xattrs | 3 / 2 / 7 / 2 | 3 / 2 / 7 / 2 |
| mtime / birth / atime / ctime | 1,522 / 1,526 / 1,539 / 1,539 | 1,527 / 1,528 / 1,539 / 1,539 |

The logs identify TMProbeSource, FSEvents, a previous clone cache URL and a secondary scan of nodes needing deep traversal. The secondary scan did not recover these writes. No snapshot-diff or replication strategy was observed for these second passes. The clone database URL by itself does not identify its contents or prove how it was used.

**Where the mismatch occurred.** All 760 regular files present on both sides of the repeat's first backup matched frozen A. Of the regular files common to frozen B and backup B, 71 differed. Every one of those 71 held the exact bytes from both frozen A and backup A. Every shared regular file in backup B and the restored tree agreed. This locates stale bytes in the completed backup before restore. Two backup-only `.com.apple.backupd.mdmv*` files were not restored. Count metadata and file presence separately from content. The three missing restored names comprise one FIFO fixture and two intentionally exclusion-marked files. There were no reported symlink-target or regular-file hard-link group mismatches among the compared entries. The comparison uses NFC-normalized names, exact stat nanoseconds, ACL text and xattr hashes. It does not test arbitrary byte spellings or external links beyond the fixture.

The same 71 paths failed on each run. They include 48 mapping cases, the detached gap, four held writes, six restored-mtime cases, five sparse punches, SQLite WAL and SHM, three name replacements/swaps and two seeded random cases. This is a counterexample under the tested open-writer timing. It does not imply every write of each kind is lost, or establish which internal event or comparison failed. The frozen view, not the application's later state, is the reference. See the [captured comparison summaries](../packaging/macos/tm-evidence/roundtrip-results.txt).

### Independent repeat on macOS 26.7.3 (25G342)

The [initial attempt](https://github.com/sclsj/restic/actions/runs/51860505533) received an unavailable mounted path from `tmutil latestbackup -m`. In the [completed experiment](https://github.com/sclsj/restic/actions/runs/51860704778/job/160334776111) that path remained absent for ten checks per pass. The test mounted each uniquely identified new target snapshot by name read-only, verified its UUID and XID, and required the same pass markers and source checks. The target snapshot names included the completion times 22:58:05 and 22:59:36 UTC. Source XIDs were 9238 and 9313.

The first backup had zero byte mismatches among 760 common regular files. The incremental selected FSEvents (960 events, 675 nodes), with secondary traversal. Exactly the same 71 paths held verified A bytes instead of B bytes in the stored backup and the restore. Stored and restored bytes agreed on every common regular file. The 1,542 versus 1,539 entries, three presence discrepancies, two size discrepancies, two ACL, seven flag and two xattr differences repeated. Counts for mtime, birth, atime and ctime were 1,531, 1,528, 1,539 and 1,539. This job also failed its strict gate as intended. None of these hosted experiments tested Monterey at runtime.

The [reducer](../packaging/macos/tm-evidence/roundtrip_results.py) records a SHA-256 of sorted mismatching relative names so the same-path observation is auditable across jobs. The [replication study](apfs-replication-investigation.md) includes the log commands. The small ASR trial and the larger seeded Time Machine case share the fixture generator but differ in scope, snapshots and accounting. Do not compute a speedup or a head-to-head error rate from the two.

### Reproduction and limits

* [Shadow run](https://github.com/sclsj/restic/actions/runs/51600260829) runs the original small mutation matrix with a cross-boundary hard link and an inaccessible lookup. [The planner](../packaging/macos/tm-lab/shadow.py) consumes the actual native records, resolves expected sides, enumerates aliases before a test exclusion, visits dirty ancestors and descendants of changed directories, then compares reachability to an independent frozen census. The exclusion applies to the shadow projection only. The archive retains the full in-root fixture. It always takes the forced fallback, even if no resolution errors occur. Inspect PLAN, ALIAS, DENIED, OPENBYID, FIRMLINK, COVERAGE, WITNESS, WORKLOAD, HIGHWATER, RESULT, RESTORE and STRICT. An unlink and recreate with a new ID is not inode reuse. The privilege-drop case can fail at a mount ancestor. The live firmlink probe checks two spellings of one synthetic Data path. These are deliberately limited tests.
* [Time Machine round trip](https://github.com/sclsj/restic/actions/runs/51604153084) requires a disposable hosted VM, clean configuration, a new quota-limited source volume and a separate destination image, excluded boot data and eligible synthetic source. There is no arbitrary source selector in Monterey `tmutil startbackup`. The trial must stop if isolation cannot be established. It uses the same mutation generator with writers held open, two blocking destination backups and `tmutil restore`. Require two distinct completed backups, a unique retained source snapshot per pass with matching stable-mount evidence, a stable UUID/XID, the actual second-pass strategy in backupd logs for that source, and independent verification of the snapshot binding. Reject redaction or ambiguity. A fresh snapshot taken just before or after the backup cannot stand in for its source. [Local snapshots](https://support.apple.com/guide/mac-help/mh35933/mac) alone do not exercise Time Machine's destination path.

The new verifier records an extended strict difference set, including all-item ACLs, birth/access/status times and the root. A newly restored inode generally receives a new ctime. Keep that visible and distinguish it from reproducible metadata. Do not interpret a green workflow as strict acceptance. The shadow measurement includes both lookup and scan components, a separate process maximum RSS and a cumulative test-process high-water observation. The full subprocess time includes the diagnostic census. Do not add both that time and its components. The experiment is blocked from scaling pending correctness. A real performance comparison would require separate processes, measured peak scratch across all temporary roots, complete writer discovery and alias costs, a separately timed frozen-to-publication wall interval and an identical backend starting state.

From a checkout of this branch, reproduce the completed-log comparison with GitHub CLI access while the logs remain available. The captured summaries beside the scripts retain the inputs' job IDs.

```sh
for id in 159284786483 158654168522
do
  gh api "repos/sclsj/restic/actions/jobs/$id/logs" | python3 -B packaging/macos/tm-evidence/replay.py
done
```

For audit of the exact binaries use [the static decoder](../packaging/macos/tm-evidence/inspect21.py) on the matching images. It reads the dyld cache as data and invokes otool on the daemon. It does not load or invoke the private framework. The relevant binary identities are SHA-256 `b6631ce925efb23ce205db95c4296ccd4269fdf5ca974bb30d68e5e6c40c46c8` for universal backupd, `934858630017609f3e0b57e288d8c320694a2e9ed857a36a0c13ed1bbf566b3f` for the 0x8c000-byte framework text mapping, and `3d354dbda0f555eed1dfecd1d8764f6c170e57bcede7c86d7ca9cb4078373923` for APFS. Inspect the direct callers and surrounding branches, not just nm output.

```sh
b=/System/Library/CoreServices/backupd.bundle/Contents/Resources/backupd
a=/System/Library/Extensions/apfs.kext/Contents/MacOS/apfs
shasum -a 256 "$b" "$a"
otool -arch arm64e -ov "$b" | grep -A38 'name .* TMSnapshotDiffer$'
otool -arch arm64e -tvV "$b" | grep -E -B15 -A22 'stub for: _(fsctl|TMAllPathsForInode|FSEventStreamCreateRelativeToDevice)'
/Library/Developer/CommandLineTools/usr/bin/llvm-objdump --macho --arch=arm64e --disassemble "$a" | grep -E -A35 '^(_handle_diff_snapshots|_snapDiffNext|_handle_next_link|_handle_punch_hole|_delta_create_chunk):'
```

## Decision and single target handoff

1. Prefer the existing full selected-tree walk with strict parent, identity, repository and frozen/live generation checks for the experimental incremental path. Treat every positive signal as an additional reason to read. Never turn absence into a subtree certificate. Keep the native comparison optional. In these pairs it saved no file starts over the guarded walk.
2. When exact source bytes are required, force content reads from the immutable view with resume and bootstrap disabled. On ambiguous evidence fall back, or fail explicitly if the source cannot be read or validated. Keep the baseline unchanged on failure. Quiesce writers or use application exports for transactional consistency. Resolve metadata preservation before production acceptance.
3. A future optimization could batch metadata, cache repository lookups or parallelize bounded per-directory work while retaining every veto. A retained alias index helps with old names but cannot discover an omitted write. True change-proportional correctness needs a trustworthy complete snapshot-bound data **and namespace** change feed or a validated equivalent subtree proof. No such interface was established here.
4. Defer the single ARM64 Monterey 12.6.7 handoff until the hosted evidence is adjudicated. On an explicitly approved disposable target, pin exactly 21G651, verify identities, repeat isolated positive and no-signal fixtures including alias churn, directory moves across exclusions, inaccessible names, snapshot loss, long-lived mappings, WAL and hole punching. Record actual reuse only if observed, and test injected identity collisions separately. Require equality against forced plus full source restore and no unreported fallback. Stop before any scale trials on disagreement. No current authorization to run that experiment on the user's Mac.
