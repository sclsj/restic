# Can APFS replication find silent writes cheaply?

**27 December follow-up.** The [source-only experiments](apfs-source-stream.md) directly obtained writes and holes with no destination. They also demonstrate why a delta cannot always name its owner. The ASR results below cover a separate restore path.

**26 December 2026. Keep the existing gates.** The Monterey replication path can reach a data write from a changed file extent even when the inode record is identical. That makes it a credible way to copy some changes the inode diff misses. On both hosted builds, the documented A→B operation replicated 26 out of 26 native-negative silent changes with no manifest differences. The same Monterey path spends work comparing unchanged records and reads data for emitted writes. There is no demonstrated cheap, complete list of changed paths here.

## What is verified on Apple silicon Monterey 12.6.7 (21G651)

This is a read-only static trace of the arm64e binaries. The [decoder](../packaging/macos/tm-evidence/trace_stream21.py) checks the image hashes, resolves branch targets and user-client slots and prints selected code for manual review. Run `python3 -B packaging/macos/tm-evidence/trace_stream21.py` on the exact images with Command Line Tools. It also runs the existing Time Machine decoder. It makes no backup, ASR or driver calls. Addresses are unslid, and the dispatch layout is specific to this build.

* The shipped `asr(8)` manual, sections “Restoring with APFS snapshots” and “Restoring a snapshot delta”, documents replication between snapshots. The target volume must already contain the matching base snapshot. A delta can discard target data. This is a volume restore command, with no documented manifest-only option. No corresponding replication call was identified in the examined backupd and TimeMachine.framework code. Do not attribute ASR behavior to Time Machine.
* Direct `bl` instructions in ASR call stream creation, reading, progress and finish at 0x100030dbc, 0x100030f68, 0x100030f78 and 0x100031000. Restore prepare/write/finish have separate call sites at 0x1000310d4, 0x1000310ec and 0x100031148. These are executable call sites. Static evidence does not say which branch a particular invocation took.

| Private APFS.framework entry | Call to IOConnectCallStructMethod | Private selector | APFS driver table slot → handler |
|---|---|---|---|
| APFSStreamCreatePrepare | 0x18b762dac | 36 | 0x189330 → 0x74b24 |
| APFSStreamCreateRead | 0x18b763098 | 37 | 0x189348 → 0x7494c |
| APFSStreamCreateFinish | 0x18b763310 | 49 | 0x189468 → 0x73ac8 |

`externalMethod` indexes 0x188fd0 with a 24-byte stride. Prepare checks credentials and vnode authorization (0x74c68, 0x74c84), calls `_delta_create_prepare` (0x74d44) and has two snapshot UUID lookup sites (0x5114c, 0x51240). The chunk handler calls `_delta_create_chunk` (0x74a50). The driver interface, operation encodings and framework entry points are implementation details. No use of them as an application ABI is proposed.

## Why it can see more than the inode diff

1. The chunk code obtains snapshot trees (0x4e494 and 0x4e5ac). State 3 merges their records. It initializes iterators, orders keys via `_apfs_key_compare` (0x4f378), checks lengths and compares both keys and values (0x4f3d8–0x4f408). An identical record takes 0x4f694 → 0x4f420 → 0x4f520. This advances the two iterators at 0x4f54c and 0x4f6b0. An identical inode does not suppress comparison of subsequent keys.
2. On the differing-record path, 0x4f46c separates the type nibble from the 60-bit ID. The 0x1678 mask sends type 8 to the explicit file-extent case at 0x4f5bc. For a new higher stream ID the code records that ID, resets the offset and selects state 4. The dispatch table at 0x501f8 leads to 0x4ea7c. The range code constructs a type-8 key and initializes extent iterators at 0x4ee00–0x4ee6c.
3. The code loads logical starts, lengths and physical block locations (0x4ef34–0x4ef74). On the mapped/mapped path it compares the two effective byte addresses at a common logical position, each computed as `physical_block * block_size + position - extent_start` (0x4f0c4–0x4f0e0). Equal mappings advance. Different mappings reach `_delta_emit_dstream_write` (0x4f100). There is also a distinct `_delta_emit_dstream_hole_punch` call at 0x4f080. These decisions do not require an earlier changed-inode record on this path.
4. Thus a copy-on-write remap visible in frozen B can be observable even if the inode timestamps, generation and size still match A. Unflushed changes absent from B are outside this comparison. Remapping can also occur without changed logical bytes. Sparse edge blocks, truncation, clones, compression, xattr streams and encryption require independent tests. No general converse about unchanged layouts follows.

See Apple's [APFS reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf), especially `j_inode_val_t.private_id`, `APFS_TYPE_FILE_EXTENT`, `j_file_extent_key_t` and `j_file_extent_val_t`. A stream ID is not a pathname. A consumer still needs the owners of old and new streams, xattr ownership, every relevant hard link, directory operations, exclusions and mount boundaries. A fast lookup for a known inode solves only part of this.

## What it costs

* Tree key counts are read at 0x4e804/818. The stronger evidence is the equal-record path above, including progress increments. The ordinary iterator branch at 0x1308b8 reaches `_bt_iterator_next`, which calls `__bt_lookup_variant` for that iterator at 0x144178. The observed merge can do work proportional to records examined, including many unchanged ones. No shared-subtree pruning guarantee was found. This does not prove a universal lower bound for all APFS builds or modes. A kernel scan can still outperform many userspace system calls.
* A hole operation carries a stream ID, offset and length. The write path caps chunks at 1 MiB (0x505c8–0x505d0), reserves output and queues reads (0x50614–0x50700). Its flush path submits strategy I/O and waits at 0x4d874 and 0x4d880. `_delta_kext_io_extent_compare` is a sort callback passed to qsort at 0x4d610. It is not the change detector. Discarding the output in userspace would still incur read and transfer costs. No supported way to request just the record headers was established.
* The distinction matters for a small backup root on a busy Data volume. ASR uses a whole volume and materializes a replica. Stream creation, data transfer, applying the delta, path resolution and restic publication are different costs. A small delta on the wire does not establish a small discovery cost. An image's allocated blocks are neither stream bytes nor restic backend traffic.

### Could another mode avoid the reads?

The two dictionary lookups in `APFSStreamCreatePrepare` resolve to `com.apple.apfs.stream.create.read.alignment` and `com.apple.apfs.stream.create.embed.crc` (0x18b762ce8 and 0x18b762d20). Neither specifies a metadata filter. The ASR manual's `--nostream` under `imagescan` concerns multicast image reordering. It does not disable payloads in a snapshot delta.

ASR calls `APFSStreamCreateEstimateProgress` **after** successful reads. One calculation is 100 times the sum of two processed counters divided by the sum of two totals (0x18b763200–0x18b76322c). The function clamps and stores a double at 0x18b7632a8–0x18b7632c8. It has no independent driver query. The similarly tempting `APFSStreamFingerprint*` family consumes an existing stream. Prepare initializes SHA-512 at 0x18b763ad8, Write passes the callback at 0x18b763dac into `_delta_canonicalize` at 0x18b763c4c, and the callback and Finish reach update/final at 0x18b763e24 and 0x18b763fcc. This cannot save the cost of generating the input. These findings are confined to the examined build and call paths.

## Independent evidence from completed hosted tests

Reanalysis of [24H241](https://github.com/sclsj/restic/actions/runs/51283307734/job/158416016768) and [25G342](https://github.com/sclsj/restic/actions/runs/51283307734/job/158416017271) at [1bdcd213](https://github.com/sclsj/restic/blob/1bdcd2132fa2eb7c44117b82a453e0408d7eb985/internal/archiver/map_coverage_darwin_test.go) uses the original frozen-file hashes and layout observations. **These jobs did not run ASR.**

| Build | Changed bytes, equal inode/size/mtime/ctime, absent native ID | Layout changed | Also absent from replay | SQLite SHM / WAL in subset |
|---|---:|---:|---:|---:|
| 24H241 | 27 | 27 | 24 | 3 / 0 |
| 25G342 | 27 | 27 | 24 | 3 / 0 |

Generation and clone ID also matched for all 54 path observations. Each build contributed nine paths in each of open, settled and burst phases. Repeated paths and hard links are counted, so these are not independent files. Zero WAL witnesses in this subset says nothing about WAL safety in general. The full per-file layout + native control (unknown layouts force reread) matched the forced tree in all four phases on each build. That control still inspects every relevant file and does not prove restore fidelity or complete coverage elsewhere.

The same jobs show why timing only the archive step would mislead. Here are the open-phase components, including the backend counters from the test harness.

| Build | CompareNative plan (ms) | Replay plan (ms) | Extent + native archive (ms, reads, sent/received bytes) | Forced archive (ms, reads, sent/received bytes) |
|---|---:|---:|---|---|
| 24H241 | 48,348.539 | 32.055 | 19.785, 20, 10,386/7,297 | 31.222, 23, 10,399/7,297 |
| 25G342 | 41,240.228 | 36.804 | 29.855, 20, 10,380/7,288 | 22.306, 23, 10,388/7,288 |

Across the eight phases native preparation alone took 22.286–48.349 seconds. These are volume-wide comparisons for tiny roots on hosted boot volumes. The fixture separately walks paths, opens files and acquires layout information for both snapshots after timing CompareNative. That work is missing from the archive timer. Neither column measures ASR, and replay is an independent control. These are component observations with a shared test process and order effects. There is no isolated RSS or peak scratch measurement here.

Reproduce the [counts](../packaging/macos/tm-evidence/extent-controls.txt) while job logs remain available.

```sh
for id in 158416016768 158416017271
do
  gh api "repos/sclsj/restic/actions/jobs/$id/logs" | python3 -B packaging/macos/tm-evidence/extent_controls.py
done
```

## Completed hosted replication tests

The [initial attempt](https://github.com/sclsj/restic/actions/runs/51600907674) timed out after source and target validation. Both snapshot views and several live writers were still open. The [next attempt on 24H241](https://github.com/sclsj/restic/actions/runs/51860061484/job/160332707369) released writers after B, unmounted the views after the manifest reads and used the source device spelling. It completed. These simultaneous changes do not isolate the cause of the stall. The baseline took 2.784 s and the delta 13.316 s. Both had zero differences. A third snapshot and an independent sharing check were added for [24H241](https://github.com/sclsj/restic/actions/runs/51860382233/job/160333736899) and [25G342](https://github.com/sclsj/restic/actions/runs/51860382233/job/160333737202).

The [hosted-only probe](../packaging/macos/tm-replication/probe.py) uses a small quota-limited APFS test volume on the disposable VM, an exclusively verified image-backed target in another container, and the [existing mutation fixture](../packaging/macos/profiles/mutations.py). It applied 338/339 operations. The name-exchange operation was unsupported. The direct snapshot-create call got EPERM and the supported `tmutil localsnapshot` fallback produced the endpoints. See [Monterey XNU's authorization checks](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_syscalls.c#L12995-L13046). This ASR experiment invoked no private stream functions directly. Diagnostic native diff uses the fork's private ABI on the tiny synthetic volume only.

* A is the initial snapshot. B captures the mutations with open writers. C is taken before closing the gap mapping. The source A and B manifests were rechecked after replication. The B and C fixture manifests matched exactly. No claim is made about incidental volume activity outside the fixture.
* The seed asks ASR for A. The second invocation explicitly requests replication from A to B, then a third from B to C. The job verifies preexisting and new UUIDs, source and destination XIDs within their respective volumes, the unchanged destination volume UUID, and the **retained previous snapshot and manifest after each delta**. The CLI reported replication. The 24H241 and 25G342 ASR executables have direct Prepare/Read calls at 0x10002dbb4/0x10002dd14 and 0x10002da88/0x10002dbe8 respectively. Their kernels were not assumed identical to Monterey.
* On each target, two explicit controls were queried with Darwin `F_LOG2PHYS_EXT` on retained read-only snapshots. All 16 sampled 4 KiB blocks of the unchanged control shared physical locations across A→B, and **zero of 16** in the silent mmap gap did. Both controls shared 16/16 across B→C. This is affirmative evidence of incremental reuse on the same target, beyond command success alone. It does not measure all stream records or exclude redundant reads.
* Both repeat runs and the first successful run had zero manifest differences for 768 entries at A and 774 at B. Both C replicas also matched. The controls include SHA-256 of regular bytes, normalized relative names, symlink targets, in-tree hard-link groups, type, mode, uid/gid, flags, xattr hashes, ACL text, mtime, atime, creation time and ctime. This is equality of the observed fixture in mounted replicas. It does not certify untested APFS state, exact sparse storage, a restic restore or application consistency.
* **26/26 silent witnesses matched on each run.** They comprise 24 mapping cases, the detached gap and SQLite SHM, all with equal inode, size, mtime and ctime and no native ID. WAL and all five hole-punch cases also matched. Those had native IDs and changed stat fields, so they do not increase the silent count. The same cases were repeated, not 78 distinct workloads. All 26 relative names also occur among the 71 stale Time Machine files, as verified by comparing the CONTENT and DIRECT_MISMATCH rows in jobs 160333737202 and 160334776111. These are separate captures with different fixture sizes.

| Hosted build | A seed | A→B | B→C identical fixture | A→B maximum RSS | A→B image allocation start / sampled high / end |
|---|---:|---:|---:|---:|---:|
| 24H241 | 2.130 s | 4.417 s | 4.159 s | 18,628,608 B | 42,995,712 / 55,578,624 / 53,481,472 B |
| 25G342 | 12.166 s | 3.346 s | 4.654 s | 22,478,848 B | 42,995,712 / 54,530,048 / 54,530,048 B |

These are whole ASR command times, including validation and destination operations, polled at 200 ms resolution. The high-water figure samples allocated blocks in the backing image only. It excludes transient allocations elsewhere. Snapshot acquisition is separate. B alone took 23.295 s and 9.715 s respectively including the snapshot inventory and fallback. Native ID acquisition on this **tiny separate volume** took 15.3 ms and 13.3 ms respectively, versus tens of seconds on a hosted boot volume in the earlier jobs. The volumes differ too much for a speed ratio. No ASR-to-restic backend was involved. Process block I/O counters do not count all kernel reads, and image growth cannot be substituted for backend traffic or stream length.

**Decision.** The tested deltas caught silent changes and reused data. The identical-fixture operation still took seconds. Fixed setup, destination work and unrelated APFS activity prevent inferring a complexity curve from these times. The observed record merge and payload reads give additional reasons to reject this as a cheap manifest provider. There is no basis for a subtree skip, or for scaling a restic integration while correctness fails. This result does not turn a volume clone into a file-oriented backup. Retain the guarded walk, with a forced reread for strict content and a separate restore audit.

The [log summaries](../packaging/macos/tm-evidence/roundtrip-results.txt) retain identities, source capture durations, replica checks and costs. Reproduce each job independently while Actions retains its logs.

```sh
for id in 160332707369 160333736899 160333737202 160332508022 160333516907 160334776111
do
  gh api "repos/sclsj/restic/actions/jobs/$id/logs" | python3 -B packaging/macos/tm-evidence/roundtrip_results.py
done
```
