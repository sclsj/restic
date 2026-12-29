# When can an APFS incremental skip work?

29 December 2026 · synthetic hosted experiments on the research branch

**Both full profiles passed without fallback.** On the tested ARM64 macOS 26.7.3 synthetic volumes, indexed selection independently built the same complete tree as the forced reference and both guarded methods. Each method also restored 18 sampled paths per profile. This demonstrates selective traversal at scale. The current safe publication path took longer than either existing incremental method.

| [Four-method run](https://github.com/sclsj/restic/actions/runs/52460421922) | Indexed stages only | Guarded walk | Guarded native | Forced | Indexed + mandatory forced |
|---|---:|---:|---:|---:|---:|
| [Short](#short-profile--9065282-regular-names) | 2m29s | 34m19s | 36m08s | 58m51s | 61m21s |
| [Long](#long-profile--9268755-regular-names) | 9m38s | 37m21s | 43m18s | 60m51s | 70m29s |

Rounded stage sums, excluding common snapshot preparation, setup and external checks. Only the last column includes the current indexed publication requirement. See [release criteria](#what-would-justify-a-release) and the resource tables below.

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

## Does the ordinary backup capture the right stream IDs?

[Six additional hosted jobs](https://github.com/sclsj/restic/actions/runs/52495748022) compiled the exact C `sample_owner` function from [the ordinary seed path](../internal/apfs/generation_probe_darwin.go). The [test adapter](../packaging/macos/replication/producer/bindings.py) independently retained each regular name's inode and private stream from the replayed APFS catalog. Only after sealing the model did it query the mounted snapshots using the normal device, file ID, generation and `ATTR_CMNEXT_CLONEID` request. It checked device and inode against lstat and required a nonzero stream. These are diagnostics after replay. The proposed backup never receives a path list from this test.

| Fixture | 15.8.3 | 26.7.3 | Regular names per endpoint, each OS | Same-path same-inode stream changes A→B |
|---|---|---|---|---:|
| Mutation | [15](../packaging/macos/replication/bounded-evidence/162404836110.txt) | [26](../packaging/macos/replication/bounded-evidence/162404836188.txt) | 763 / 766 | 4 |
| Clone, alias and sparse | [15](../packaging/macos/replication/bounded-evidence/162404836183.txt) | [26](../packaging/macos/replication/bounded-evidence/162404835825.txt) | 91 / 92 / 93 | 18 |
| Compression | [15](../packaging/macos/replication/bounded-evidence/162404836101.txt) | [26](../packaging/macos/replication/bounded-evidence/162404836169.txt) | 19 / 19 / 22 | 0 |

**Zero disagreements across 5,492 comparisons**, covering 3,730 name/endpoint observations after accounting for repeated direct and chained replays. Results include aliases and multiple inodes sharing a stream. In the clone fixture 18 of 77 persistent path/inode pairs switched streams on A→B and another transition switched one of 79. In the compression fixture three switched on B→C. A one-time map that never updates can become wrong without either a path or an inode change. The check concerns ordinary data stream identity. Detached resource forks and compressed backing data need separate handling.

We also measured the existing recursive generation probe on same-inode ancestors of files with changed bytes and stable path/inode. Of 590 ancestor comparisons counting repeated transitions, **none returned usable nonzero counters on both sides**. The sampler returns zero for missing or failed attributes as well as an actual zero. This rules out relying on that sampler for these workloads. It gives no evidence that two valid positive counters stayed equal despite a write. Both mutation jobs again reproduced 26 silent witnesses with zero stale reconstructions.

## Full-size synthetic comparisons

[Run 52460421922](https://github.com/sclsj/restic/actions/runs/52460421922) used macOS 26.7.3 (25G342) ARM64 and [candidate 6c1a7df7](https://github.com/sclsj/restic/tree/6c1a7df7967ffc6bc1025d9bce1e721197c82f45/packaging/macos/replication/bounded-profiles). The [pinned fixtures](https://github.com/sclsj/restic/tree/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles) generate synthetic names and contents from aggregate distributions. Every method uses the same A/B pair within its job, an identical local repository baseline, no restic disk cache, include-all selection and sparse handling. The original seeded repository runs indexed first. Forced, walk and native use APFS clones of the baseline. They reopen the backend. Setup, verification, mounting and restore are outside the method sums. The order and shared OS page cache affect timings. This is a single trial per profile.

The [worker](../packaging/macos/replication/bounded-profiles/run.go.txt) holds the indexed root before asking for any sample paths or invoking forced. It requires exact equality of tree IDs before saving and reloading the candidate. All published snapshots are checked back against the reference, with repository checks on each fork. The [restore check](../packaging/macos/replication/bounded-profiles/verify.py) compares selected small files including link pairs with frozen B for bytes, hard-link partitions among those names, ownership, mode, ACLs, flags, xattrs, birth and modification times. This is a bounded sample of a multi-terabyte logical tree. No exhaustive independent restore is claimed.

Times are sums of disjoint measured stages. Seed includes the initial mapping and seal. Mapping updates and the repository tree audit are inside archive. The separate commit finishes and seals the index. The extra time after seed archive does not isolate the cost of building the index. Backend times overlap archive work and are never added again. Indexed backend counts exclude final snapshot publication. File starts count requests to process a file, including aliases, not physical reads. RSS is the cumulative process high-water mark, so later stages can inherit the seed peak. Process I/O is Darwin task accounting, driver bytes include other VM activity, and neither isolates the physical device for this selection. Free-space samples cover the entire campaign, including synthetic data, retained snapshots, working index and repository copies. They do not isolate peak scratch. MB is decimal and MiB binary.

### Short profile · 9,065,282 regular names

[Hosted job](https://github.com/sclsj/restic/actions/runs/52460421922/job/162289034509) · [Metrics](../packaging/macos/replication/bounded-evidence/162289034509.txt)

Snapshot preparation was 24.61 s for A and 6.6 s for B. The indexed stages totaled **149.022 s** excluding the oracle, 13.82× faster than the faster guarded method. Adding the required forced archive gives **3680.513 s** before common preparation, restore and validation. To beat that guarded control, independent verification and any added overhead together would need to take less than 1910.068 s in this trial.

| Method | Wall s | CPU s | RSS MiB | Process read / write MB | Driver read / write MB | Opens / file starts | Backend sent / received MB | Backend load / save s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| seed | 4371.795 | 4721.748 | 3445.2 | 297916.867 / 68323.578 | 301749.205 / 73843.077 | 10,693,283 / 9,065,232 | 3902.565 / 1046.021 | 29.945 / 7.557 |
| indexed | 149.022 | 56.058 | 3445.2 | 11515.826 / 3735.130 | 11674.016 / 3865.199 | 484 / 254 | 52.195 / 33.208 | 0.169 / 0.111 |
| forced | 3531.491 | 4473.292 | 3445.2 | 291079.299 / 81.801 | 292863.044 / 1689.887 | 10,693,343 / 9,065,282 | 52.195 / 1046.021 | 64.220 / 0.217 |
| walk | 2059.089 | 1659.910 | 3445.2 | 13086.376 / 70.222 | 14881.574 / 964.260 | 10,693,343 / 254 | 52.195 / 1046.021 | 59.067 / 0.272 |
| native | 2167.739 | 1777.575 | 3445.2 | 38732.259 / 64.156 | 40333.497 / 1046.442 | 10,693,343 / 372,467 | 52.195 / 1046.021 | 53.599 / 0.227 |

Indexed work in seconds comprised recover 7.791, discovery 116.871, plan 0.063, archive 18.041, publication 0.032, commit 6.224. Native discovery took 165.060 s. Replication consumed 124,639,381 bytes, projected 452 IDs and marked 424 paths. It reused 26,723 subtrees and 177,444 other entries, auditing 204,651 repository entries. Each method restored the same 18 sampled paths.

The initial index had 13,945,014 postings and 1,702 scratch rollovers. Its length was 3,626,237,952 bytes at A and 3,626,237,952 at B. The incremental made 122 posting updates and 0 rollovers. Sampled free space fell from 100353.024 MB before the fixture to a minimum of 37300.101 MB across the experiment.

### Long profile · 9,268,755 regular names

[Hosted job](https://github.com/sclsj/restic/actions/runs/52460421922/job/162289034489) · [Metrics](../packaging/macos/replication/bounded-evidence/162289034489.txt)

Snapshot preparation was 30.729 s for A and 0.891 s for B. The indexed stages totaled **578.045 s** excluding the oracle, 3.88× faster than the faster guarded method. Adding the required forced archive gives **4229.226 s** before common preparation, restore and validation. To beat that guarded control, independent verification and any added overhead together would need to take less than 1663.353 s in this trial.

| Method | Wall s | CPU s | RSS MiB | Process read / write MB | Driver read / write MB | Opens / file starts | Backend sent / received MB | Backend load / save s |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| seed | 5120.597 | 5035.620 | 3680.4 | 305247.977 / 87494.263 | 309605.233 / 94177.087 | 10,684,219 / 9,063,932 | 2824.822 / 1052.213 | 37.314 / 6.194 |
| indexed | 578.045 | 464.123 | 3680.4 | 41685.344 / 7289.721 | 41989.677 / 7759.577 | 469,273 / 341,460 | 1545.245 / 178.445 | 11.041 / 4.526 |
| forced | 3651.181 | 4499.114 | 3680.4 | 299605.549 / 2594.595 | 301861.823 / 4472.529 | 10,966,589 / 9,268,755 | 1545.241 / 1051.239 | 70.027 / 3.380 |
| walk | 2241.399 | 1850.048 | 3680.4 | 27118.297 / 2690.048 | 28714.825 / 3918.217 | 10,966,589 / 341,460 | 1545.244 / 1051.239 | 61.194 / 4.277 |
| native | 2598.075 | 2163.956 | 3680.4 | 52282.270 / 2675.450 | 54116.675 / 4062.945 | 10,966,589 / 710,340 | 1545.245 / 1051.239 | 64.832 / 3.940 |

Indexed work in seconds comprised recover 10.454, discovery 243.417, plan 2.531, archive 313.285, publication 0.013, commit 8.345. Native discovery took 138.046 s. Replication consumed 14,088,190,244 bytes, projected 516,471 IDs and marked 186,903 paths. It reused 47,396 subtrees and 367,452 other entries, auditing 884,121 repository entries. Each method restored the same 18 sampled paths.

The initial index had 15,641,900 postings and 1,909 scratch rollovers. Its length was 4,009,197,568 bytes at A and 4,070,096,896 at B. The incremental made 363,993 posting updates and 44 rollovers. Sampled free space fell from 100362.916 MB before the fixture to a minimum of 25493.996 MB across the experiment.

### Where the speedup comes from

For the short profile the proposed backup and walk each started 254 files. The indexed pass opened 484 entries instead of 10,693,343. For long both started 341,460 files, but the indexed pass opened 469,273 entries instead of 10,966,589. The identical starts alone do not prove equal coverage. The complete tree IDs supply the independent control. On both trials guarded native started substantially more files.

The persistent map brought the long profile's planning step to 2.531 s. That step only projects existing postings and ancestors. Newly created names are found while archiving affected directories. Comparing only this phase to the earlier 103.64 s path lookup would overstate the improvement because the workloads and accounting differ. The next performance bottlenecks are acquisition and archive. Short spent 116.871 s acquiring a 125 MB stream. Long spent 243.417 s acquiring a 14.09 GB stream and 313.285 s in archive. The long indexed pass incurred 41.69 GB of process reads versus 27.12 GB for the walk. In particular discovery cost 17.37 GB of reads and the two whole-image recovery and seal stages together cost 7.68 GB. Most repository downloads disappeared but content upload remained similar. Whole-image authentication and copying are still linear in mapping size. These results demonstrate fewer filesystem opens, not a general complexity guarantee.

The small mutation and fork trials complement these results. Neither large profile had any active metadata watches. A volume with many extended attributes or compressed files could behave very differently. The method needs to be tested against the cost of the actual watch set. Before optimizing the last few seconds of path lookup, prioritize a validator that covers an omitted change behind a reused subtree. A build-specific successful replay or two agreeing stream readers are useful regression evidence. Neither can detect an omission shared by both readers.

## What would justify a release?

A successful four-method job establishes a specific, falsifiable result for one generated transition on that OS build. A candidate selected its own inputs and produced an exact root before seeing the reference. A new snapshot was saved, loaded and checked, including parent linkage. Repository integrity and a sample of restored names were checked separately. Full tree equality is strong evidence about everything represented by that restic tree. A shared archiver omission can still affect all four outputs. A sample restore cannot rule that out for every file.

| Required before standalone use | Acceptance evidence |
|---|---|
| Authority to reuse a subtree | Identify a validated source contract for this volume/build covering the complete dependency set, or independently validate the final state of every skipped subtree, including fork and alias dependencies. A second checksum or replay of the same stream cannot detect a producer omission. Until then require the forced gate. |
| Complete owner and selection history | Check actual changes across many generations against independent frozen inventories, including splits, moves across the selection boundary, identifier reuse, inaccessible paths and exclusion changes. Rebuild a generation on a changed selection or unsupported volume layout. An ambiguous dependency must stop reuse. |
| Recoverable CLI integration | The comparison candidate is currently internal. Add persistent key custody, bounded growth and pruning, locking, resumable recovery, revalidation at publish, and automatic safe rebuilds for missing or damaged mappings and lost APFS parents. Repeat process-death and publication tests against the exact shipping path. Count rebuilds separately. |
| Evidence at production scale | Compare full source manifests and independent restores, not just tree IDs and samples. Run warm repeats, long retained histories, high churn beyond the receipt and mark budgets and unrelated volume activity. Preserve full safety checks. Repeat in varied order with isolated process peaks, include snapshot, backend and durability costs, and compare **total time including the mandatory verifier** with the faster guarded control. |
| Target qualification | Keep the private ABI build-gated. The single deferred ARM64 Monterey 12.6.7 handoff must start on a disposable synthetic volume and cover the source reader, stream mapping, actual publication, independent restores and failure paths. Hosted results do not enable Monterey. |

A practical product can expose an explicitly experimental comparison before these gates are met. It should show the candidate time and the independently verified total separately. The existing guarded `--apfs-replication-diff` is a different algorithm. A third independent candidate neither supersedes native diff nor requires native diff to select its files.

## Reproduction and limits

The [retained excerpts](../packaging/macos/replication/bounded-evidence/) use job IDs as filenames. They omit timestamps, routine runner setup and raw streams. The [checker](../packaging/macos/replication/bounded-evidence/check.py) validates internal consistency of the observations on hosted Linux. It does not run the Mac experiments. The linked Actions runs identify exact code and provide full logs while retained. The [profile workflow](../.github/workflows/apfs-indexed-profiles.yml) requires a successful pilot before starting the full independent matrix and uses six-hour limits. A branch-scoped change to that harness with `[full-profiles]` in the commit message opts into the costly runs. No local test, user data or personal snapshot is needed.

Keep production on the existing guarded paths. Indexed replication is an independent selector for controlled comparisons. The proposal alone is not authorized for publication. Even a verified range in a marked file says nothing about the completeness of the unmarked selection. Additional limits include one fixed selection, synthetic standalone volumes, no general treatment of changing exclusions, firmlinks or live mount boundaries, no indexed resume, private ABI drift, and no runtime verification on ARM64 Monterey 12.6.7. Do not infer an Apple producer defect from the GitHub communication losses described in the earlier study.
