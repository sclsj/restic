# When can an APFS incremental skip work?

29 December 2026 · synthetic hosted experiments on the research branch

**Keep the selective tree unpublished until independently verified.** A full source walk was absent from the construction of the indexed incremental candidate. The publication check still needs an independently obtained tree. All timings below distinguish the two. Nothing enables an unchecked backup or changes repository format, CLI defaults, or the behavior of the existing guarded modes.

## Source completeness

The [existing receiver study](apfs-producer-completeness.md) describes the private APFS.framework `APFSStreamCreatePrepare`, `APFSStreamCreateRead`, `APFSStreamCreateFinish` sequence, the separate restore calls, and the differences between replaying a complete catalog and collecting file IDs. Neither a successful finish nor checksums of emitted operations establish that an absent operation wasn't necessary. An unreported change and an unchanged file can present identical input to a receiver that has only the previous snapshot and the delta. We would need a documented completeness contract or an independent commitment to the final state for the skipped selection. A second digest of the same stream would not resolve this.

### Additional static checks

The [15](https://github.com/sclsj/restic/actions/runs/52319475448/job/161810214052) and [26](https://github.com/sclsj/restic/actions/runs/52319475448/job/161810213459) installed Intel kernel collections have the following direct call sites. These supplement the earlier ARM64 framework observations. They are static addresses in the inspected filesets, with no claim that the running ARM64 kernels executed those instructions.

| Caller and callee | 24H241 | 25G342 |
|---|---|---|
| methodDeltaCreateChunk → _authapfs_integrity_meta_get_internal | 0xffffff80030234e9 | 0xffffff800315da62 |
| methodDeltaRestoreChunk → _authapfs_integrity_meta_get_internal | 0xffffff800302476c | 0xffffff800315ed4f |
| _delta_restore_clone_dstream_range_iter → _reference_phys_range | 0xffffff8002ff4b8e | 0xffffff8003131ea5 |
| Same iterator → _insert_jobj | 0xffffff8002ff4bda | 0xffffff8003131ef1 |

The integrity calls initially looked promising. [Apple File System Reference, p. 59](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=59) associates a nonzero `apfs_integrity_meta_oid` with the sealed-volume feature. Those calls give us no evidence of a full logical digest for an ordinary mutable Data volume. The restore iterator can reference already existing physical ranges. An owner can acquire data with no incoming file payload. The previously observed 128 KiB clone with no writes and the compressed file with zero ordinary stream length remain counterexamples to simplistic replay rules.

### Exact names and hard-link aliases

[Two hosted ARM64 jobs](https://github.com/sclsj/restic/actions/runs/52459144383) ran on macOS 15.8.3 (24H241) and 26.7.3 (25G342). The [fixture](../packaging/macos/replication/producer/spelling.py) changes directory and hard-link spellings both directly and via a temporary name, replaces aliases, splits clones, removes their donor, and modifies an active mapping with closed descriptor around MiB boundaries. Z precedes the synthetic root. Each of 2, 4 and 8 MiB read buffers starts fresh contexts for Z→A, A→B, B→C, A→C, Z→B and Z→C. We check selected payload anchors at A and B before and after streaming. The receiver constructs all manifests before seeing the endpoint oracle.

All **36** reconstructions matched using original spellings. In each transition 31 paths disappeared and 31 appeared. Of these, 30 correspond under case folding and Unicode normalization. A normalized comparison alone would have hidden them. The source model compares hashes, alias partitions, visible attributes, symlink targets, metadata and timestamps as described in the receiver study. This fixture does not exercise ACL translation. No issue was found between the emitted sibling names and the reconstructed directory entries.

A real negative result occurred on A→B. Each run had **10 sibling-link updates and zero new sibling-map records**. Requiring both halves to be re-emitted together would lose information. Preserve prior owner bindings, apply changes to exact path components and keep every alias. No Apple producer omission was demonstrated.

### Equal directory key prefixes during live writes

The [first attempt](https://github.com/sclsj/restic/actions/runs/52461344299) included a trailing 32-bit zero in the name checksum input. It formed zero matched pairs in the actual stream and stopped. The [revised fixture](../packaging/macos/replication/producer/keygroups.py) uses fixed-length lowercase ASCII names and checks the actual 32-bit length-and-hash field in Z→A. In a saved example, excluding the terminator yielded the wire value 2,563,001 and including it gave 779,724. [Apple's key description on pp. 78–79](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=79) describes a terminated UTF-32 representation. The observed checksum covers the characters preceding that terminator in this fixture. Preserve the original key, including the name.

[Four jobs](https://github.com/sclsj/restic/actions/runs/52461649222) crossed APFS and case-sensitive APFSX with both ARM64 builds. In each job **128 distinct filename pairs** in the same directory actually shared the length-and-hash field. An index using just parent and that field would conflate the names. We swapped entries, moved one over another, converted pairs to hard links, cloned a fork-bearing file, changed its donor, and moved the containing directory. Between reads of the same stream the test also overwrote the live donor, cloned it, removed and recreated live names after C. The immutable source endpoints were the only comparison oracle.

All 24 reconstructions matched. All 12 comparisons of chained and direct results matched. This rules out a discrepancy for these fixtures, including the changes induced during the reads. It does not establish a contract for live-volume isolation on other builds. Together with the spelling experiment there are 60 wire reconstructions. These share endpoints and are not 60 independent populations.

## Bounded index construction

The [v2 index](../internal/archiver/indexed_replication.go) is seeded as files are opened during the normal full archive. No Z snapshot, second volume or full replication pass is used for that backup. This differs from the intentionally memory-heavy wire oracle. Regular-file keys encode inode and exact name, with the stream ID inline. A split stream also has a positive posting for the alias under its own stream key. Older positive postings are retained. They can increase future work, so sustained churn still needs a compaction policy. Watches revisit known extended metadata and compressed files.

A scratch transaction rolls over at 8,192 puts or before exceeding 2 MiB of key and value input. These are input limits, not bbolt dirty-page or process limits. The old generation stays immutable. A working copy loses its completeness marker before updates. The new marker binds the audited tree, and only the separate authenticated store can install a generation after publication. An interrupted scratch image, missing required posting or failed binding cannot authorize reuse. [Tests](../internal/archiver/indexed_replication_batch_test.go) include cross-transaction interruption and removing an alias posting for a split stream. See also [prior fault and recovery trials](apfs-indexed-recovery.md). Recovering and sealing the entire authenticated image still scales with index bytes. There is also an in-memory dirty-path set capped at two million entries. Unsupported state aborts the research pass.

| Isolated Linux test | Build | Reopen and check all keys | Image | Max RSS |
|---|---:|---:|---:|---:|
| [Original](https://github.com/sclsj/restic/actions/runs/52458775271/job/162282774896) | 17.575 s | 12.463 s | 1,605,750,784 B | 1,578,008 KiB |
| [Page attribution](https://github.com/sclsj/restic/actions/runs/52461063071/job/162289813412) | 24.948 s | 26.074 s | 1,605,750,784 B | 1,579,216 KiB |

Each generated 9,268,755 synthetic regular names, 9,361,443 postings and 1,148 batch rollovers. Mostly sequential IDs, deliberately split streams, aliases and watch entries test index capacity. Real directory fan-out, filesystem costs, sealing, and repository memory are absent. Separate runners prevent a speed comparison between these two rows. The [Linux probe](../packaging/macos/replication/bounded-evidence/residency.py) measured 92,896 KiB resident just before the final build transaction committed, including 10,748 KiB anonymous. At the end of exhaustive verification 1,569,444 KiB was file-backed and 9,772 KiB anonymous. File RSS includes other process mappings. A low Go heap does not imply a low resident peak on a Mac.

### Correctness after changing the index

[The four hosted mutation and pressure jobs](https://github.com/sclsj/restic/actions/runs/52458775271) passed six independent incremental comparisons and 24 complete restores. All methods used the same frozen pairs per trial. Every indexed candidate was held before the reference ran. Both builds applied 722 of 723 requested mutations. Name exchange was unsupported. All 71 historical witnesses changed and restored correctly. All 26 witnesses with changed content but unchanged ordinary stat fields and no native hit had a direct replication ID. No suppression was used. In each pressure transition, only **2 of 8** such witnesses had direct IDs. The planner reached all eight. This is an observed failure of direct-ID selection even when the stronger method works.

## Reusing ranges

[The range experiment](https://github.com/sclsj/restic/actions/runs/52459646352) used an internal [range reader](../internal/archiver/indexed_ranges.go) and the real restic file saver. It first compares both pinned extent maps at the same logical offset for **every segment** of a parent blob. The old and new files must have matching inode and archive volume, distinct snapshot devices, valid dense maps and expected lengths. All prior blobs must be available. The query uses Darwin's file extent facilities, not an absence of replication writes. Only whole blobs are proposed at known chunk boundaries. After a rewrite the normal chunker has to reach an old boundary again. The old final chunk is never inherited because it might have ended solely at EOF.

* The verified mode also reads the proposed B bytes and hashes each range against the repository blob ID. A short read or mismatch fails the attempt. This verifies bytes for these chunks and saves rechunking work. It cannot verify unvisited paths or eliminate the reads for hashed bytes.
* The physical-only variant omits that hash for the experiment. Physical offsets are evidence, without a general contract for equality of logical bytes. This variant must stay behind the independent forced tree check.
* Both variants handled 227,997,704 logical bytes via parent blobs and rechunked 20,565,185 in eligible files per build. Counts include aliases. Of seven files considered one took the normal path, and one more file was small or new. This is a **mixed** path. The sparse case relies on existing sparse handling. No range mode attempted to infer contents of holes from a missing record.

| Build | Physical only | Whole-file indexed | Hash verified | Stream acquisition |
|---|---:|---:|---:|---:|
| [24H241](../packaging/macos/replication/bounded-evidence/162285687220.txt) | 315 ms | 630 ms | 335 ms | 447 ms |
| [25G342](../packaging/macos/replication/bounded-evidence/162285687258.txt) | 235 ms | 540 ms | 335 ms | 320 ms |

The first three columns are archive time only. Each job ran in that order with shared filesystem cache and a single acquired delta. Near-zero physical reads in the last column of archive trials reflect caching, even though all reused bytes were read logically. The fixture combines split and hard-linked files, append, truncation, mapped writes, a hole punch and exact alias spelling. Both builds matched forced, walk and native trees. Twelve actual restores passed checks against 9,321 descendants and separate Darwin metadata checks including the root. These tests support further trials of hash-verified reuse. They do not justify enabling physical-only reuse. Neither range option was used to accelerate the large profiles.

## Four-method pilot and profiles

The [pilot](https://github.com/sclsj/restic/actions/runs/52460421922/job/162287712129) on 25G342 used 10,003 regular names at B. With an ordinary full seed it made 10,104 postings and rolled over once. The indexed candidate opened eight entries, read four files and reused 97 subtrees. Each control opened 10,105 entries. All four trees were identical. Each published snapshot restored the same seven sampled paths correctly, including both hard-link pairs.

The indexing stages took 3.3 ms recovery, 289.0 ms acquisition, 0.1 ms planning, 90.1 ms archive including tree audit, 3.7 ms publication and 42.8 ms index commit. That is 429 ms of measured indexed work before charging the mandatory forced reference (1,616 ms). Guarded walk took 612 ms and native took 773 ms including discovery. B snapshot preparation took a shared 2.96 seconds. These are method stage sums, excluding validation, driver handshakes and setup. The seven-path sample is not a complete restore.

## Reproduction and limits

The [retained excerpts](../packaging/macos/replication/bounded-evidence/) use job IDs as filenames. They omit timestamps, routine runner setup and raw streams. The [checker](../packaging/macos/replication/bounded-evidence/check.py) validates internal consistency of the observations on hosted Linux. It does not run the Mac experiments. The linked Actions runs identify exact code and provide full logs while retained. The [profile workflow](../.github/workflows/apfs-indexed-profiles.yml) requires a successful pilot before starting the full independent matrix and uses six-hour limits. A branch-scoped change to that harness with `[full-profiles]` in the commit message opts into the costly runs. No local test, user data or personal snapshot is needed.

Keep production on the existing guarded paths. Indexed replication is an independent selector for controlled comparisons. The proposal alone is not authorized for publication. Even a verified range in a marked file says nothing about the completeness of the unmarked selection. Additional limits include one fixed selection, synthetic standalone volumes, no general treatment of changing exclusions, firmlinks or live mount boundaries, no indexed resume, private ABI drift, and no runtime verification on ARM64 Monterey 12.6.7. Do not infer an Apple producer defect from the GitHub communication losses described in the earlier study.
