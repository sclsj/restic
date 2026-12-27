# APFS source stream as a restic change detector

27 December 2026 · Experimental branch, ARM64 GitHub-hosted VMs only

**APFS can emit changed ranges without a replica. The delta alone cannot always name the changed files.** The stream emitted a usable write for a mapped file even when native diff and the stream's own inode updates omitted it. A separately tested split clone produced the same kind of write with a data-stream ID that did not identify its inode. The earlier snapshot supplied the missing association. On the short profile, indexing and resolving names took 2.19 seconds versus 4.24 for a metadata walk. On the long profile the same comparison was 144.60 versus 22.25 seconds. Even with no fixture edits, the long profile took 8.60 seconds to drain.

The tests do not modify or benchmark the new restic main at [93aaf308](https://github.com/sclsj/restic/commit/93aaf3088e1984797d4bf9e8ee6331d33bd308b5). They use the research branch's existing fixture generator. No backup code consumes these results. No change to the guarded walk, publication requirements or metadata behavior is proposed.

## What a caller gets

| Interface | What was established | Limit |
|---|---|---|
| Documented `asr(8)` | Whole-volume replication with matching target base, covered in the [earlier experiments](apfs-replication-investigation.md) | No documented change-list output. The restore operation needs a target. |
| Private APFS.framework `APFSStreamCreatePrepare`, `Read`, `Finish` | A root process on a hosted VM opened the source device with the before and after snapshot UUIDs, null options and an output context. Read into a 4 MiB buffer until successful zero-length EOF. Finish released the context. No ASR, destination, image, restore or second data set in these trials. | Undocumented ABI. The stream covers a volume and includes payload data, even if the consumer discards it. No validated metadata-only or range-only option. |
| Private native diff control | The fork's 1,000-record page ABI reports changed object IDs. | An omitted inode can have changed data. |
| `fsgetpath`, private `fsgetpath_ext` and private sibling iteration | Using `fsgetpath_ext` and the sibling control on known inodes, checked the old and new read-only mounts separately and enumerated the expected hard links. | A data-stream ID can differ from every owning inode. Renaming a directory need not emit records for descendants. |
| `getattrlist` with Darwin `ATTR_CMNEXT_CLONEID` | A path-to-ID observation on the four clone controls matched the baseline private IDs. | Requires knowing the path. No complete reverse lookup or cross-version equivalence guarantee established. |

On Monterey 12.6.7 (21G651) this is **static evidence only**. ASR passes a device string, two UUID pointers, null options and an output handle at 0x100030da8–0x100030dbc. The framework resolves the volume via `_apfs_container_iouc` at 0x18b762d60. The independent user-client dispatch and kernel record merge are documented in the [static trace](apfs-replication-investigation.md). The two observed create-option lookups govern read alignment and CRC embedding. Progress reports counters. Fingerprinting consumes an existing stream. No direct Time Machine stream call was established. On 24H241 and 25G342, actual read buffers containing both requested UUIDs, matching length and CRC, and successful replay establish use beyond the presence of imports.

### Wire evidence and interpretation

The [test decoder](../packaging/macos/tm-stream/probe.py) handles partial records across reads. The observed type-5 header has 1,024 bytes, magic 0x3b7c312c and UUIDs at +25 and +41. The type-6 trailer has 141 bytes, total length at +129 and CRC32C at +137. The [hardware helper](../packaging/macos/tm-stream/crc.c) checked the standard test vector and the complete stream through the length field. Unknown or unhandled operations, truncation or checksum disagreement make this experiment inconclusive. Use this decoder only on the synthetic Apple-produced input. It relies on assertions and assumes trusted test data.

| Operation | Observed contents | Evidence on 21G651 |
|---|---|---|
| 7 / 8 | Set key and value / delete key. Packed lengths precede APFS key bytes. Inspect the upper four bits for record kind. | Validator at 0x18b73f5fc and 0x18b73f654 |
| 9 | 21-byte prefix, 64-bit stream ID, 64-bit logical offset, 32-bit payload length, then those bytes. | 0x18b73f6a4 and driver 0x50470–0x50638 |
| 10 / 12 | 25-byte range deletion / explicit sparse hole. Both carry 64-bit ID, offset and length. | Restore dispatch at 0x51a6c and 0x535a0. Type 10 deletes at 0x51ecc. Type 12 deletes at 0x5208c and inserts a hole extent at 0x520d4 on the examined path. |

The type-2 document-ID operation is counted, not treated as a file data change. The public [Apple File System Reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) describes the underlying keys, directory entries, inode `private_id` (p. 74), private directory inode 3 (p. 96) and data-stream/extent records. It does not document this stream ABI. Monterey's `_get_clone_info` reads the known inode at 0x11e444 before consulting its stream reference count at 0x11e4b8. The xattr stream handler copies a supplied name at 0xf09fc then performs a record lookup at 0xf0ae4. These paths did not establish a stream-to-all-owner API. The investigation used static inspection only for those handlers.

## Adversarial replay

[First read, both builds](https://github.com/sclsj/restic/actions/runs/51961211945) returned complete streams. The first stricter [same-path and same-ID replay](https://github.com/sclsj/restic/actions/runs/51990949225) reconstructed all 26 silent writes, but failed for 18 paths. These included renamed files, clones and data under a moved directory. Preserve that negative control. A write operation's ID is not generally a file ID.

The revised [24H241](https://github.com/sclsj/restic/actions/runs/52021308003/job/160846083309) and [25G342](https://github.com/sclsj/restic/actions/runs/52021308003/job/160846083088) runs applied **722 of 723** operations from seed 9127. Name exchange returned ENOTSUP. Both captured B before closing writers. Generation and measurement were separated. The comparison used old bytes by previously resolved inode, changed inode records' data-stream IDs, explicit writes and zero ranges. It walked descendants when the directory itself changed names. The test acquired final size from B. A standalone byte patch engine would still need a complete source of EOF and stream ownership.

* The forced manifests contained 1,536 and 1,542 entries. All 1,044 differing relative paths were covered on the applicable sides, including metadata, names, link groups and targets. All **577** new or byte-different regular paths reconstructed to B's SHA-256. Six used different stream IDs and 16 consulted another old name. The sets overlap. This is a coverage and content test. It did not apply metadata to a restic restore.
* Twenty-six witnesses had changed bytes, equal inode/size/mtime/ctime and no native ID. All 26 replayed correctly, including 24 mmap witnesses. The gap write covered 65,536 bytes and SQLite SHM 32,768. The held-open write, WAL and five hole punches also matched, and those had inode updates. On the first probe a 4 KiB punch appeared as a type-12 range at offset 0.
* Applying the candidate set to **both** endpoints deliberately encounters absent paths for one-sided objects and non-inode identifiers. The probe also saw an identity mismatch for ID 3, the APFS private directory. A full oracle established coverage inside this synthetic root. The diagnostic successes do not certify unrelated IDs, exclusion boundaries, arbitrary firmlinks or inaccessible names. Unexplained lookup errors must still veto production reuse.

| Hosted build | Stream bytes / write payload | Decode + buffer | A+B lookup + moved dirs | Summed CPU | Peak RSS through lookup | Process read / write through lookup |
|---|---:|---:|---:|---:|---:|---:|
| 24H241 | 17,445,453 / 17,211,392 | 200.3 ms | 266.2 ms | 267.8 ms | 59,736,064 B | 17,788,928 / 0 B |
| 25G342 | 16,024,764 / 15,790,080 | 233.6 ms | 193.1 ms | 245.8 ms | 61,079,552 B | 16,388,096 / 0 B |

These are component sums, excluding snapshot setup, control queries, mounts and the oracle. The small verifier buffers the changed payload to replay it. The performance index below discards payloads after checking framing and CRC.

## Counterexample to independent owner discovery

[macOS 15](https://github.com/sclsj/restic/actions/runs/52029861968/job/160873443232) and [macOS 26](https://github.com/sclsj/restic/actions/runs/52029861968/job/160873442721) each tested four 1 MiB files with two names apiece. After A a shared mmap changed one byte at 393,241 with its descriptor detached. B was captured while the mappings remained open. All four changes were invisible to native IDs and the tested stat tuple.

| Control on 24H241 | Inode | A stream → B | A→B alone | Baseline mapping plus delta |
|---|---:|---|---|---|
| Ordinary | 142 | 142 → 142 | Both names found, correct patch | Correct |
| Original split before A | 146 | 148 → 148 | No inode record, neither name found | Correct |
| Copy split before A | 153 | 154 → 154 | No inode record, neither name found | Correct |
| Still shared at A | 159 | 158 → 195 | New inode association supplied, correct patch | Correct |

The split cases emitted a 16 KiB write at 393,216. Neither resolving the stream ID as an inode nor reading the delta's updated inode records found the owner. On 25G342 the corresponding inode/stream IDs were 218/220 and 225/226, with the same outcome. The [owner probe](../packaging/macos/tm-owner/owner.py) checked the expected names separately. The shared-at-A case emitted an entire 1 MiB stream for a one-byte edit. Thus even the amount of payload can exceed the edit by orders of magnitude.

The test used a separate empty→A stream on this tiny source to establish the mapping, which also transfers baseline file contents. It verified the prior mapping for each known test inode. A production implementation would need a reverse multimap from stream ID to every owning inode, then to aliases on each endpoint. XNU [declares the clone attribute](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/sys/attr.h#L513-L523) and [returns it when the vnode provides it](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/vfs/vfs_attrlist.c#L2274-L2282). Recording it during an existing baseline walk could avoid an empty→A stream. Neither source promises equivalence to an APFS replication ID. Never assume a collision proves ownership. Handle external xattr streams, clones, replacement, ID reuse, lost baselines and interrupted index publication before trusting any reuse.

## A live edit can be absent from the snapshot

The [initial control](https://github.com/sclsj/restic/actions/runs/52030579359) failed before it read the frozen files. In the [instrumented repeat](https://github.com/sclsj/restic/actions/runs/52030773493), the 50,000-file stage failed the intended-change assertion again. All three reads of that stream omitted the expected range. The two frozen files were **identical**, both reported clone ID 107 for inode 107, and the live file differed from B. This is a failed fixture precondition for a one-byte timing comparison. There was no differing frozen byte for replication to report. The first run alone cannot establish a cause.

The [follow-up probe](../packaging/macos/tm-visibility/visibility.py) toggled a byte of 16 separate 1 MiB files in each of three rounds, unmapping only after B. It explicitly flushed eight before B and flushed all before C. It replayed A→B, B→C and A→C against the mounted endpoints. A record of the expected bytes in the live mappings provided a separate visibility check.

| Build | Unflushed edits present at B, rounds 1 / 2 / 3 | Unflushed edits first present at C | Flushed edits present at B | Bad frozen file comparisons |
|---|---:|---:|---:|---:|
| [24H241](https://github.com/sclsj/restic/actions/runs/52031255314/job/160878029533) | 8 / 0 / 0 | 16 of 24 | 24 of 24 | 0 of 144 |
| [25G342](https://github.com/sclsj/restic/actions/runs/52031255314/job/160878029172) | 8 / 0 / 8 | 8 of 24 | 24 of 24 | 0 of 144 |

Every unflushed edit visible in B in these rounds lacked a native ID in A→B. All 16 files in each round showed the intended new bytes at C. The tests do not establish why a particular write became visible at a given time. Even a perfect reader of B cannot supply changes present only in live memory. A guarantee about an application's current state requires a separate consistency protocol.

## Resource measurements on ARM64 24H241

The [harness](../packaging/macos/tm-cost/bench.py) measured cost on a dedicated quota-limited source on a disposable host. Each worker rechecked the source and ordered snapshot pair. A and B pre-existed the timed comparison. Capture was separate and could dominate short operations. For example, the short sized job spent 23.62, 2.01 and 3.49 seconds obtaining A, B and Q respectively. Q is the next snapshot after B with no further intentional fixture edits. Files outside the fixture can still change.

* **Drain** includes private prepare, reads into a reusable buffer and finish. **Index** repeats acquisition, validates framing, length and CRC, discards data after parsing, keeps ranges and keys in memory and attempts path resolution at both endpoints. Never add drain time to index time. The entire index worker also includes interpreter startup, validation, telemetry, snapshot mounts and unmounts. It does not maintain a persistent owner database or build an archive.
* **Native** measures ID acquisition alone. **Walk** counts the selected tree with Python directory enumeration and file lstat. **Reread** also reads and hashes every regular path, including aliases. These isolate costs. They do not time Stable 2, its guarded walk, FSEvents or a restic backup. For the earlier archive and restore comparison see the [separate Time Machine study](time-machine-incremental-investigation.md). Its metadata findings predate the fixes on main.
* **Audit** reads the stream again, then compares frozen regular data once per B inode to its same-path, same-inode A data where applicable. It checks coverage of unequal bytes and zeros in changed hole ranges. B supplies EOF. The large tests check range coverage, not equality of every payload, and do not prove alias, removal, metadata or restore coverage. The small adversarial, clone and repeated-mapping probes applied stream payloads. A failed audit makes the case ineligible for reuse.
* The [meter](../packaging/macos/tm-stream/meter.py) reports monotonic phase times, process user + system CPU and Darwin process peak RSS in bytes. RSS includes the Python runtime and any earlier work in the same process. Disk bytes come from [rusage_info_v2](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/sys/resource.h#L245-L265). Per-driver IORegistry byte deltas include other VM activity. Neither counter measures exclusively the physical SSD bytes for this source. A zero process write count does not imply zero device traffic. Logical file length, stream size and disk reads are distinct.
* No replica, spool file, backend traffic or durable index was required. Space measurements for the profiles are APFS volume CapacityInUse before and after each worker. They include concurrent source activity, exclude allocations elsewhere, and do not bound transient peaks. Space for retained snapshots and a persistent owner index would be additional. The first block trial recorded container free space only. Empty mount points and diagnostic output were outside the source.
* Measurements are ordered, with no forced cache eviction. The profiles run drain, index, native, walk, reread, then audit, followed by the quiet controls. The dense block job moves native after reread. Workloads on different runners have different cache and contention histories. Treat timings as observations, not stable speedup ratios.

### Dense data control

[256 MiB of random data](https://github.com/sclsj/restic/actions/runs/52021308056/job/160846083204), successive pairs on the same volume. Totals include unrelated APFS activity.

| Edit | Stream B | Write payload B | Drain ms | CPU ms | Peak RSS B | Task read / write B | Reread ms |
|---|---:|---:|---:|---:|---:|---:|---:|
| None | 5,455 | 4,096 | 7.21 | 3.64 | 26,476,544 | 106,496 / 0 | 359.80 |
| 1 byte | 84,126 | 81,920 | 5.71 | 2.33 | 26,148,864 | 102,400 / 0 | 195.77 |
| 64 MiB | 67,446,095 | 67,436,544 | 121.68 | 25.63 | 28,835,840 | 67,440,640 / 0 | 191.12 |

Reread charged 268,435,456 bytes in every pair. In the one-byte case the drain's machine-wide driver deltas were 184,320 read and zero written. This establishes that the generator can avoid reading most unchanged file data on this workload. The full index worker took 0.654 seconds on the one-byte trial and 0.881 on the 64 MiB trial, versus 0.702 and 0.705 for reread. Setup can reverse a result seen in inner-loop times.

### Profiles derived from the Mac's anonymous aggregates

[Hosted jobs](https://github.com/sclsj/restic/actions/runs/52029720933) use the repository's [directory generator](../packaging/macos/profiles/run.py), [size bins](../packaging/macos/profiles/payload.py) and a [test adapter](../packaging/macos/tm-cost/generator.py). File names, links, values, hole placement and edit offsets were generated on the runners. No live Mac data was read for this experiment.

| Profile | Current regular paths | Newer candidate paths | Removed paths | Changed-group endpoint lengths | Quiet subtrees collapsed |
|---|---:|---:|---:|---:|---:|
| Short | 204,184 | 254 | 2 | 2,065,558,496 B | 26,868 |
| Long | 745,122 | 341,460 | 27,517 | 68,860,177,025 B | 48,119 |

The sized cases retain active-file size distributions and totals. Long files over 16 MiB use sparse stripes. Short growth files are dense. Totals include metadata-only candidates and logical holes. Each quiet subtree becomes one placeholder, and unchanged regular contents are small. The tiny variants keep the directory and edit shape with small synthetic contents instead of size bins. The 9-million-path background and multi-terabyte allocation pattern of the original source are **not** reproduced. Do not extrapolate to a full boot volume.

The first table shows inner times except for the complete index worker. Index time is acquisition and decoding alone. The next column is the additional A+B lookup time. The second table sums the measured index and lookup phases. MB means 1,000,000 bytes. The suffix `-quiet` denotes B→Q.

| Case | Stream MB | Drain s | Index s | Lookup A+B s | Index worker s | Native s | Walk s | Reread s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| short | 71.85 | 1.761 | 1.422 | 0.115 | 2.192 | 1.150 | 3.722 | 37.040 |
| short-quiet | 2.01 | 1.801 | 1.491 | 0.043 | 2.374 | 1.455 | – | – |
| long | 13639.89 | 37.455 | 39.375 | 103.643 | 144.597 | 8.644 | 21.695 | 243.095 |
| long-quiet | 2.55 | 8.600 | 9.223 | 0.050 | 10.181 | 8.530 | – | – |
| short-tiny | 2.28 | 3.126 | 2.398 | 0.350 | 3.818 | 2.785 | 8.650 | 53.644 |
| short-tiny-quiet | 3.67 | 2.708 | 3.410 | 0.074 | 5.099 | 2.649 | – | – |
| long-tiny | 1450.01 | 15.094 | 15.106 | 116.397 | 133.012 | 14.025 | 29.774 | 180.817 |
| long-tiny-quiet | 0.41 | 10.169 | 11.750 | 0.017 | 13.034 | 9.465 | – | – |

| Case | Index CPU s | Peak RSS MB | Task read / write MB | Drivers read / write MB | Source used Δ B | Reread task read MB |
|---|---:|---:|---:|---:|---:|---:|
| short | 0.799 | 37.72 | 148.76 / 0.00 | 150.46 / 0.00 | 0 | 2707.18 |
| short-quiet | 0.713 | 31.10 | 76.80 / 0.00 | 77.68 / 0.16 | 8192 | – |
| long | 103.553 | 445.50 | 14249.95 / 0.00 | 14475.43 / 230.76 | 413696 | 17524.07 |
| long-quiet | 3.087 | 31.36 | 322.72 / 0.00 | 331.18 / 0.63 | 73728 | – |
| short-tiny | 1.256 | 31.74 | 79.47 / 0.00 | 80.76 / 2.07 | 12288 | 819.19 |
| short-tiny-quiet | 1.363 | 32.46 | 78.87 / 0.00 | 81.81 / 3.83 | 4096 | – |
| long-tiny | 107.705 | 449.43 | 2057.28 / 0.00 | 2233.69 / 43.07 | 905216 | 3500.96 |
| long-tiny-quiet | 3.740 | 27.85 | 317.30 / 0.00 | 327.42 / 1.08 | 0 | – |

All four active profiles passed the independent range audit. It counted 230 short and 314,224 long new or byte/length-changed regular IDs, versus 252 and 326,313 on the tiny variants. These counts differ from candidate paths because files can have multiple names, metadata-only edits or identical resulting bytes. On the long sized profile the verifier read 68,870,763,361 B from B and 45,189,245,941 B from A. It compared one representative per B inode. No missing direct candidate or uncovered byte was reported in these particular generated trees. The split-clone counterexample still applies.

* **Short.** Index and lookup took 2.19 seconds including setup, versus 4.24 for walk and 37.72 for reread. Task disk reads were 5.5% of reread. The quiet stream was only 2.01 MB but drain still took 1.80 seconds, comparable to 1.76 with fixture edits.
* **Long.** Including setup, index and lookup took 144.60 seconds versus 22.25 for walk and 244.13 for reread. Path work alone took 103.64 seconds. The candidate resolver reported 150,762 selected names at A and 433,132 at B, plus hundreds of thousands of failed or one-sided lookups. Reading 14.25 GB versus 17.52 GB charged to reread is only a modest saving, despite 68.87 GB of logical file lengths. Sparse zeros and cached pages make logical size a poor I/O denominator. The quiet pair still read 312.62 MB during drain for a 2.55 MB stream.
* **Tiny controls.** The long tiny source contained only 23.87 MB of logical regular-path data. The stream contained 1.34 GB of write payload. The index worker still took 133.01 seconds, including 116.40 for lookups. Stream payloads can include block-rounded writes and out-of-scope work. They do not measure useful changed bytes.
* **Space.** Short and long sized sources used 2.694 GB and 16.004 GB after seeding, then 2.765 GB and 29.736 GB after editing with A retained. The extra space belongs to the workload, snapshots and background activity. The index workers' net changes were 0 and 413,696 B respectively. Task writes were zero for both. Driver writes on the long index were 230.76 MB, so zero system writes cannot be inferred.

### A fixed edit and unrelated volume activity

The [synchronized control](https://github.com/sclsj/restic/actions/runs/52031255214/job/160878029139) kept the selected root at one 1 MiB file. It created empty files in groups of 1,000 **outside** that root before A, waited six seconds and explicitly flushed the mapped byte before B. The native diff listed the file in this test. The probe verified the intended edit against both frozen files and checked stream range coverage. It decoded the same pair three times without path lookup. Each row uses the median wall-time pass with that pass's CPU, RSS and task I/O.

| Outside files | Selected edit | Selected write B | Stream B | Wall ms | CPU ms | Peak RSS B | Task read / write B |
|---:|---|---:|---:|---:|---:|---:|---:|
| 0 | 1 byte | 16,384 | 22,025 | 7.74 | 1.44 | 37,748,736 | 20,480 / 0 |
| 50,000 | 1 byte | 16,384 | 9,951,094 | 85.46 | 78.02 | 49,577,984 | 9,940,992 / 0 |
| 400,000 | 1 byte | 16,384 | 12,169,593 | 1,975.98 | 690.29 | 51,576,832 | 92,798,976 / 0 |
| 400,000 | None, 64 MiB outside | Unchanged file | 86,017,183 | 2,190.87 | 867.47 | 55,803,904 | 166,469,632 / 0 |

The last trial verified that the selected file was unchanged and that the stream carried all 67,108,864 bytes of the out-of-root rewrite. Source capacity in use did not change across the three reads of each pair. RSS is cumulative for this job. Other volume activity, including background metadata writes, was uncontrolled. The much larger cost at 400,000 files with similar wire size to 50,000 is consistent with the Monterey equal-record merge. These points cannot establish an exact complexity law. They do rule out budgeting this interface from the selected file edits alone.

## Decision for restic

Use the stream as a research oracle for **positive** range evidence. The results support a private, privileged path to extent changes that bypass the native inode list. There is no demonstrated complete reverse owner lookup, guaranteed metadata-only mode, subtree filter, proportional metadata bound or cross-build stability. Discarding unwanted records happens after their payloads enter the caller. Never log or spool real volume data for this experiment.

1. Keep the guarded selected-tree walk. Use native IDs, writer evidence and events as reasons to read additional files. An absent event, ID, owner mapping or operation cannot justify skipping a file or directory. Where exact equality is required, force a reread of the frozen source unless an independent validated condition proves reuse safe.
2. A next experiment could collect a many-to-many stream and inode index during a known complete baseline, keyed by volume and snapshot identity. Measure index construction, storage, updates and recovery. Reconcile prior and current ownership before filtering aliases or moved subtrees. Fall back on any incomplete mapping, unknown operation, lookup error, ambiguous replacement, exclusion transition or unverified endpoint. A directory move can require visiting an entire subtree.
3. Before publication, compare independent forced and candidate archives, then restore and compare the exact frozen source's bytes, names, hard-link groups, symlinks, ownership, mode, ACLs, flags, xattrs and timestamps. Range equality alone cannot satisfy this gate. This work created no stream-based restic snapshot. Monterey ARM64 execution remains deferred to the single native handoff.

## Reproduction and retained evidence

The [per-job summaries](../packaging/macos/tm-evidence/source-results/) include successes and failed controls. Their numeric filenames are Actions job IDs. The [resource table](../packaging/macos/tm-evidence/source-costs.tsv) condenses only the benchmark workers. Empty cells mean unavailable or inapplicable. Each indexed row includes all three phases. Audit includes replay and the independent census. Worker wall time includes setup. CPU, RSS and disk counters refer to the measured phases. Snapshot times, generator costs, per-phase metrics and each driver's deltas remain in JSON.

Regenerate a summary while the corresponding Actions logs are available, or the table offline from the checked-in JSON.

```sh
set -eo pipefail
dir=packaging/macos/tm-evidence
id=160846083309
gh api "repos/sclsj/restic/actions/jobs/$id/logs" | python3 -B "$dir/source_results.py" | diff -u "$dir/source-results/$id.json" -
python3 -B "$dir/source_costs.py" | diff -u "$dir/source-costs.tsv" -
```

The linked runs identify the exact workflow and source revisions. Re-run only on disposable GitHub-hosted ARM64 VMs under the existing branch, build, mount and repository checks. The tests add a synthetic source volume and request local snapshots there using the hosted VM's snapshot service when the direct syscall is denied. Never run these workflows on a personal machine. The framework, native diff request and sibling request are private. A runner image change requires revalidation.
