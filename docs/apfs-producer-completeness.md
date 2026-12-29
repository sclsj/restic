# APFS replication completeness at the source and receiver

28–29 December 2026 · disposable GitHub-hosted experiments

**Result.** A small independent receiver reconstructed the tested data and metadata from actual APFS streams without consulting the final source files during replay. No confirmed producer omission was found. New clones, ACLs and compressed files each defeated an incomplete interpretation of valid records. The GitHub failures blocked one new Apple-receiver experiment and the earlier long chain. They do not account for the lack of a general source-completeness guarantee. Keep indexed replication experimental.

## What a successful restore says

An ASR delta has a powerful check that a file backup normally lacks. Its destination already contains an APFS snapshot including the source's catalog, sibling records, private stream associations and fork records. Applying data to an existing stream can restore the right bytes without naming a single selected restic path. A partial reverse index must establish independently that it represents all of those dependencies relevant to its selection.

Keep four questions separate.

1. Did the difference between the two **frozen** logical states reach the source stream in any form? Dirty application state outside the snapshot isn't an input.
2. Did our decoder understand the operation and link it to every affected selected name, including names inherited from the baseline?
3. Did the target reconstruct the expected state? Check this against independent manifests of both the newly restored snapshot and all retained bases.
4. Can a successful parse or restore **certify** that nothing was omitted? A valid length and CRC check the stream presented. A receiver with only a baseline and this stream cannot compare to unreported source state without some independent commitment to that state.

The hosted communication failure during the 24-delta experiment limits the duration tested. Even a completed chain would only answer the first three questions for those observations. See [the prior consumer fault and recovery trials](apfs-indexed-recovery.md). No event or ID was suppressed in this study.

## Static evidence

[Hosted inspection](https://github.com/sclsj/restic/actions/runs/52319475448) ran [the read-only scanner](../packaging/macos/replication/producer/static.py) as an ordinary user. It follows executable direct branches, reads the current process's mapped APFS framework and examines publicly readable installed Mach-O filesets. There are three distinct architectures or sources of evidence.

| Observation | 15.8.3 / 24H241 | 26.7.3 / 25G342 |
|---|---|---|
| ASR ARM64 calls to create prepare / read | 0x10002dbb4 / 0x10002dd14 | 0x10002da88 / 0x10002dbe8 |
| ASR ARM64 calls to restore prepare / write / finish | 0x10002def4 / 0x10002df0c / 0x10002df68 | 0x10002ddc8 / 0x10002dde0 / 0x10002de3c |
| Framework offsets calling `delta_validate_op` in restore prepare / write | 0x2a5b8 / 0x2a7b0 | 0x29fa8 / 0x2a1a0 |
| Restore write trailer loads at record offsets 129 and 137 | 0x2a850 / 0x2a898 | 0x2a240 / 0x2a288 |
| Common dispatch stub offset | 0x58278 | 0x59c64 |
| Installed x86-64 collection, create compares keys | 0xffffff8003022c94 | 0xffffff800315d188 |
| Installed x86-64 collection, mapped-range write call | 0xffffff80030225c3 | 0xffffff800315ca91 |
| Installed x86-64 collection, restore clones a range | 0xffffff8003024dbc | 0xffffff800315f3b0 |

* The ARM64 framework paths call the same stub with nearby W1 constants 36, 37 and 49 on creation, 38, 39 and 40 on restoration. This is consistent with the earlier Monterey dispatch trace. The hosted stub's indirect target was unresolved in this scan. These implementation details have no established public interface contract. The validator examines operation type, sizes, offsets, alignment and overflow on different paths. Restore write compares the trailer fields at +129 and +137. The fingerprint write entry calls `delta_canonicalize` on the stream. A digest over a stream has the same upstream blind spot as the stream.
* **Architecture caveat.** Both ARM64 runners supplied a readable BootKernelExtensions.kc with an APFS entry of CPU type 0x01000007, x86-64. Its direct calls explain the installed sibling implementation. They do not identify the actual running ARM64 kernel instructions. The create chunk routine calls snapshot tree lookup, iterator initialization, key comparison, iterator advance and three write-emission sites. Near the second site a pair of multiply, subtract and add calculations feed an equality comparison and conditional branch. This agrees with the earlier mapped-range interpretation. Restore preparation calls snapshot metadata lookup by UUID, compatibility checks and snapshot reversion. Restore chunk directly calls record validation, B-tree insertion and removal, stream fixup, range deletion, cloning and write flushing. Finalization calls the compatibility routine and a snapshot tree lookup. The compatibility routine compares 4 KiB constants and masks flags. No complete rehash of every source file was established. Static sites can describe alternate branches, including operations never emitted in these trials.
* The [prior Monterey 21G651 ARM64e trace](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/apfs-replication-investigation.md) separately followed the snapshot-record merge. Equal inode records can advance while later file extent records differ. One mapped-range path compares effective physical addresses at a common logical position and emits a write for differing mappings. [Apple's copy-on-write explanation](https://developer.apple.com/library/archive/documentation/FileManagement/Conceptual/APFS_Guide/FAQ/FAQ.html) explains why a silent mapped write can show up here. That reasoning assumes stable pinned mappings, correct stream ownership and unchanged interpretation of the same bytes. It does not establish every other branch or a Monterey runtime pass.

The [Apple File System Reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf) describes inode `private_id`, extent keys, `j_xattr_dstream_t`, sibling links and directory records. It doesn't specify this private replication ABI. The receiver's range-cloning call deserves particular caution. Unknown records still require stopping indexed reuse. A clone can refer to bytes already on the target and a payload-only reader need not see those bytes.

## A real counterexample and a stronger test

[The first experiment](https://github.com/sclsj/restic/actions/runs/52319338081) used a dedicated APFS source and a separately verified, synthetic image destination. It replayed writes and zero ranges over the previous bytes for the **same inode**, using the new logical EOF as a control. It observed two natural counterexamples on A→B on each OS, without removing a signal.

* A new `right/1` clone was 131,072 bytes long with **zero** writes for its data stream. The A→C comparison had the same issue.
* The new `snapshot-child` clone had 32,768 bytes of writes for a 131,072-byte file. Filling the remainder with zeros was wrong.

Both had positive inode records. This falsifies a file-by-file byte patcher based on old inode identity and does **not** show that an indexed candidate missed the path or that Apple lost a write. It also shows why an exact test must include real byte comparison.

The [independent Python replay](../packaging/macos/replication/producer/catalog.py) resolved both cases. It maintains stream contents across owner changes. In the second run the first clone reused a stream that had 19 owners in A. The second inherited a stream previously associated with a different inode. The stream key survives the appearance of a new owner. No heuristic based on similar content or expected names was needed.

### Test design

[The catalog jobs](https://github.com/sclsj/restic/actions/runs/52320626718) removed the destination entirely. They took a Z snapshot before creating the selected root, then A, B and C around two rounds of mutations. They invoked private APFS.framework creation, read and finish, checked endpoint UUIDs, record framing, length, CRC32C and EOF, and kept the synthetic records and bytes in memory. The offline model processes catalog updates and deletions, reconstructs hashed directory entries from root inode 2, decodes the ordinary stream ID and logical size from inode extensions, and handles inline and external xattrs, symlink targets, writes, range removal and explicit holes. It uses the previous contents of a **stream**, regardless of which inode first supplied the data.

The model was built before collecting source manifests. The mounted endpoints supply the independent oracle only. Z→A seeded the map, A→B→C advanced it, and a second copy of A took A→C directly. Both reached the same user-visible manifest. The reconstructions cover the tested selection. Equality for unrelated volume records and all APFS metadata remains unproven. The comparison normalizes names to NFC and compares alias groups inside the selection. It checks logical sparse bytes, without requiring physical extent layout to match.

| ARM64 build | Z→A | A→B | B→C | A→C | Direct vs chained C |
|---|---:|---:|---:|---:|---:|
| [24H241](../packaging/macos/replication/producer-evidence/161814190544.txt) | 97 entries | 98 | 99 | 99 | 0 differences |
| [25G342](../packaging/macos/replication/producer-evidence/161814191230.txt) | 97 entries | 98 | 99 | 99 | 0 differences |

All eight source comparisons matched. Each final selection contained 93 regular names, 37 names with resource forks and 24 secondary hard-link names. The stress cases include detached mappings kept across several snapshots, writes through an alias outside the selection, split clones, sparse punches and refill, truncation and regrowth around block boundaries, mixed external and inline xattr sizes, moved directories, mode and flag changes and SQLite WAL/SHM. Snapshot contents define truth, including for unflushed mappings. These tests do not claim that arbitrary dirty memory is captured.

### Extended mutation replay

The [first extended run](https://github.com/sclsj/restic/actions/runs/52351697115) found precisely two xattr mismatches on each B replay. Darwin exposed the directory and file ACLs through its ACL interface. The stream contained `com.apple.system.Security`, a filesystem security record absent from the visible xattr list. The [initial translation attempt](https://github.com/sclsj/restic/actions/runs/52417980750) exited 139 in the test harness. The separate ctypes library handle needed explicit pointer return types. The revised [test](../packaging/macos/replication/producer/fuzz.py) checks the magic, byte order, ACE count and exact record length before using Darwin ACL conversion and comparing the resulting ACL text with the frozen source. See [Apple's libc conversion](https://github.com/apple-oss-distributions/Libc/blob/main/posix1e/acl_translate.c) and [XNU file-security representation](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/sys/kauth.h). This fixture uses one ACE on each of two nodes. It does not cover general ACL inheritance.

[The corrected jobs](https://github.com/sclsj/restic/actions/runs/52423888498) applied 722 of 723 operations in each job. The model reconstructed all 1,536 A entries and 1,542 B entries, including 766 regular names at B. Both Z→A→B and independent Z→B matched. The comparisons include file hashes, visible xattr hashes, ACLs, hard links, symlinks, type, permissions, uid/gid, flags, size, birth, modification, status-change and access times. All 26 files with changed bytes, identical inode/size/mtime/ctime and no native hit matched on each build. The native query occurs **after** model construction. This is a stream replay experiment, separate from the earlier restic publication and restore tests.

| Build | A→B stream bytes | Drain + decode wall / CPU | Process peak RSS through A→B |
|---|---:|---:|---:|
| [24H241](../packaging/macos/replication/producer-evidence/162166425223.txt) | 17,794,218 | 242 / 80 ms | 252,018,688 B |
| [25G342](../packaging/macos/replication/producer-evidence/162166424651.txt) | 18,343,768 | 172 / 53 ms | 257,851,392 B |

The timing starts before prepare and ends after drain and finish. It omits snapshot creation, model application, hashing, restore, archive and backend work. RSS includes prior model state. This intentionally memory-heavy oracle retains payloads for tiny synthetic files. No raw stream was uploaded. Z is a real additional dependency for this test. An ordinary backup of a populated Mac has no equivalent empty baseline, so an ordinary seed still has to account for older stream associations.

### Apple receiver limitation

The two initial ASR jobs stopped producing visible output during seed restore. Both last showed target validation completed. GitHub reported lost runner communication at 15:37:05 and 15:37:08 UTC on December 28, approximately 46 minutes after the jobs began. Neither delivered an ASR completion or a receiver comparison. Selected live evidence was retained from [15](../packaging/macos/replication/producer-evidence/161809742262.txt) and [26](../packaging/macos/replication/producer-evidence/161809741768.txt). That output cannot identify the exact operation or time of disconnection. There is no evidence that the producer counterexamples caused runner loss. ASR would generate its own stream for the same endpoints. This test did not feed captured bytes to Apple's receiver. [Earlier smaller ASR runs](https://github.com/sclsj/restic/actions/runs/51860382233) did complete with 26 silent witnesses per build. Those successes cannot fill this gap.

## Transparent compression

A different counterexample involved a file where the ordinary data stream had an EOF of **zero**, yet reading it normally returned **878,501 bytes**. [The initial compression test](https://github.com/sclsj/restic/actions/runs/52424085352) created real compressed files with `ditto --hfsCompression`, changed hard-linked files, cloned and expanded files and created replacements. Both builds exposed the same boundary. The observed type 8 file used a 16-byte `com.apple.decmpfs` record and a 10,230-byte stored resource fork. A second 786,433-byte file had a 202,786-byte stored fork. Both storage attributes were hidden from the normal logical xattr listing in this fixture.

[The follow-up](https://github.com/sclsj/restic/actions/runs/52424553889) preserved the raw negative control. The [research decoder](../packaging/macos/replication/producer/compression.py) validated the resource-fork block offsets, extracted LZVN chunks, framed them for [Apple's LZFSE decoder](https://github.com/lzfse/lzfse/blob/master/src/lzfse_internal.h), and called the system's public compression API. The type 8 interpretation is informed by [APFS-FUSE's decmpfs implementation](https://github.com/sgan81/apfs-fuse/blob/master/ApfsLib/Decmpfs.cpp). This is a test for that stored form only. The [first decoder build](https://github.com/sclsj/restic/actions/runs/52424439983) lacked a standard header and made no comparison.

On [15](../packaging/macos/replication/producer-evidence/162168669367.txt) and [26](../packaging/macos/replication/producer-evidence/162168669760.txt), ordinary-stream interpretation produced 12, 6, 6 and 6 logical mismatches across Z→A, A→B, B→C and A→C. After reconstructing type 8 logical content and separating its two storage attributes from visible attributes, **every comparison had zero differences**. These 30 observations per build include repeated aliases and endpoints. The diagnostic candidate check tested changed files for an inode or parent signal. It did not certify the entire indexed traversal or prove an absence of missed directory changes.

## What this implies for an indexed incremental

The strongest positive result is a second implementation of a small logical receiver. It constructed the tested trees without asking the endpoint for missing file lengths, file contents or clone ancestors. That is much stronger than observing hits for a list of known mutations. The unverified part is the universal implication from *silence* to *unchanged*. Neither the public format reference, the private receiver checks nor two agreeing streams from the same producer supply that implication.

For the restic prototype:

* Key byte changes by stream ID, retain old owner sets and every alias, and handle inode and directory record changes separately. A new clone may inherit bytes even with no incoming writes. Unknown owners, types, record versions or unresolved fork state require conservative treatment. Never infer an empty file from an empty write list.
* Keep logical reads through the pinned filesystem for affected files. Restic can avoid implementing every compression codec, security translation and byte-patching rule simply by using the stream to direct those reads. Continue watching ambiguous forks and selection dependencies. Use an authenticated generation bound to the exact parent, endpoints, build and policy. The current research code does not transfer trust from an empty synthetic Z baseline to an ordinary seed.
* Keep the independent forced-tree publication gate. Existing [indexed backup comparisons](apfs-replication-shadow.md) and the new wire-only model answer different questions. The model deliberately holds test content in RAM and does no restic publication, retention or resume. The private API is volume-wide and can carry a lot of unrelated traffic. A streaming catalog experiment does not promise a change-proportional kernel scan.
* Before any promotion, establish a source completeness contract or a genuinely independent positive validator for skipped state, and handle normal-seed coverage, exclusions, volume boundaries and private ABI drift. An exact source comparison is still required on the target build in the deferred native handoff. No hosted test exercised ARM64 Monterey 12.6.7.

## Reproduction

The workflows are branch-scoped to `test/apfs-replication-coverage-20261227` with independent jobs, six-hour limits and log artifacts on failure where the runner remains available. All fixtures run on hosted disposable Macs. The [assembly script](../packaging/macos/replication/producer/assemble.py) reuses the decoder and verified-image target checks from [64021b7f](https://github.com/sclsj/restic/tree/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/packaging/macos). The [source-only assembly](../packaging/macos/replication/producer/model.py) removes the image and ASR operations. Use the exact run commits for historical behavior. The [Linux check](../packaging/macos/replication/producer-evidence/check.py) validates retained text excerpts, including the observed failures and absence of a receiver result. Filenames are job IDs. The retained live ASR excerpts are observations from the Actions page before runner loss. Other excerpts are reduced from completed job logs.

| Workflow | Purpose |
|---|---|
| [Static](../.github/workflows/apfs-producer-static.yml) | ARM framework and ASR call edges, separately identified installed kernel collection |
| [Contrast](../.github/workflows/apfs-producer-contrast.yml) | Natural failure of same-inode patching, attempted ASR image restore |
| [Catalog](../.github/workflows/apfs-producer-catalog.yml) | Stream reconstruction on chained and direct deltas |
| [Mutations](../.github/workflows/apfs-producer-fuzz.yml) | 722 operations and native-negative witnesses |
| [Compression](../.github/workflows/apfs-producer-compression.yml) | Compressed storage and logical file comparison |
