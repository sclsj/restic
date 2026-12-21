# Local APFS snapshot comparison (experimental opt-in)

Use `backup --use-fs-snapshot --apfs-snapshot-diff`. Add `--use-fsevents`
for the preferred fast path. Without that flag, the second and later complete
backups can compare two locally mounted APFS snapshots directly.

## What the feature changes

1. The first complete backup records the exact local source UUID alongside
   the published restic snapshot ID, effective selection and volume identity.
2. A later backup selects its parent normally, creates a new immutable APFS
   snapshot, and checks whether the saved source certificate matches the exact
   parent. If certified FSEvents history is usable, prefer it.
3. Otherwise try to mount the older source by its verified persistent UUID.
   Compare the two immutable views using directory inventories, metadata,
   xattrs, symlink targets and exact logical file bytes for equal-metadata
   regular files. A different inode/metadata, missing entry, or uncertain
   special-file semantics conservatively dirties the path.
4. Reuse parent restic tree/blob IDs for proven-clean paths only after the
   existing repository reference checks. If a comparison cannot establish
   complete coverage, fall back to a full source read.
5. Only a complete non-dry-run publication advances the local source
   certificate. No new certificate is produced for a resumed old source.

This is not Apple's private block-diff mechanism. Without certified event
history, it can read the contents of both snapshots and can be slower than
normal restic stat traversal. It trades extra local reads for independent,
conservative change detection. FSEvents remains the preferred path.

The old APFS snapshot is **not kept mounted between successful backups**.
Time Machine/macOS may purge it. A missing older snapshot is a cache miss,
never permission to trust timestamps. No snapshots are deleted by restic.

## Local repository tree cache

APFS snapshot backups with FSEvents or snapshot comparison enabled use
one private file named `backup-metadata-v2` in the repository cache.
The previous experimental `tree-blobs-v1` directory is left untouched.
It is outside the new budget. The extra cache can be disabled with
`--no-apfs-metadata-cache` or `--no-cache`. Dry runs, restores, checks
and maintenance never open it. If another backup owns it, backup proceeds
using ordinary repository reads.

The file can grow to 512 MiB. The first 96 MiB holds a 4 MiB lookup table,
format overhead and a circular log of tree blobs. The other 416 MiB holds
a separate circular log of subtree summaries. Each region admits at most
one region's worth of payload writes per invocation. Individual records
over 8 MiB bypass the extra cache. A sparse file's reported length may be
larger than its allocated size. These limits do not cover restic's ordinary
pack cache, repository indexes, WAL, checkpoint store or APFS snapshots.

The lookup table and each record are independently encrypted and
authenticated. A repository-specific key separates cache entries from
repository objects. Each record is bound to its full tree ID and kind.
Short lookup tags only avoid disk reads. Collisions, stale offsets after
wraparound, damaged data and interrupted index writes can lose hits.
A tree hit still requires the current index entry, size and matching
plaintext SHA-256. Every summary requires valid references, including
summaries found below a large root. A separate encrypted file can
[reuse successful reference checks](directory-checkpoints.md#reusing-reference-checks)
for the same summary and persisted index files. Repacking preserves
content IDs but a changed index listing requires fresh validation.

Fresh directory checkpoints can seed summaries containing 1,024 to 4,096
references during backup. Smaller leaves stay out of this initial fill to
avoid duplicating every file reference up the tree. Other summaries are
cached after successful inspection. Resume never promotes the old journal
directly into this cache. The backup reports local tree and summary hits
separately from upstream reads. A hit cannot establish remote durability.

## Evidence and limitations

- Repository test reopens the repository, verifies zero pack loads for a
  cache hit, checks corrupted/wrong authentic content fallback, and rejects
  a tree absent from the current index.
- Local comparison tests require changed equal-size/equal-metadata contents,
  additions and deletions to be dirty and unchanged paths to be clean.
- The privileged APFS probe compares two real immutable snapshots, including
  a clean subtree and an edited file. Hosted Time Machine snapshot creation
  has previously failed before any mount; run the actual probe on Monterey
  after hosted nonprivileged checks pass.
- No provider-level multipart resume or authoritative changed-block map is
  introduced by this feature.

## Observability and dedicated CLI test

The backup prints `apfs tree cache: H hits, M misses, B logical metadata bytes served locally`. These are local cache statistics, not a direct network byte measurement, since ordinary restic pack caching may also avoid network reads. A dedicated privileged CLI test (`packaging/macos/test-apfs-diff-cli.sh`) disables FSEvents to require the actual two-snapshot comparison, checks cache hits, verifies restores and tests changed selection. It creates real Time Machine snapshots but no production repository and deletes no Time Machine snapshots. Use it only after the ordinary workflow passes.

## Cached validation summaries

After a certified clean subtree has been fully inspected, backup may save an encrypted summary of file/directory counts and deduplicated tree/data blob references with their expected logical sizes. A warm summary skips recursive tree parsing and tree loads, but **every referenced blob must still be present at the expected size in the current repository index**. Hardlinked files, invalid layouts, incomplete metadata and cycles cannot produce a positive summary. Summary identity and payload are authenticated and bound to the root tree ID. A missing/corrupt summary or missing reference falls back to traversal. Summaries exceeding 200,000 distinct references are not cached. On a cold miss the first inspection loads the necessary trees. Subsequent certified backups can avoid recursive repository metadata reads even after repacking. This optimization does not authorize source reuse independently of the dirty-path index, and cannot prove that remote storage has not independently lost a pack.

Path-only exclusions are applied before opening non-explicit source entries during comparison. This avoids reading excluded build caches and large excluded files. Explicit roots are always examined. The optional summary cache is not built when the extra tree cache is disabled.

The privileged probe now logs read-only `getattrlist` file and recursive directory generation counts for changed and unchanged objects in both real snapshot mounts. Zero means unavailable. These values are diagnostic only: no generation count, physical extent address or timestamp authorizes skipping byte comparison. Recursive directory generation counters normally require maintain-dir-stats, and the implementation does not change that flag or modify the source volume. The benchmark records warm versus cold subtree validation tree loads and elapsed time.

Direct comparison now discovers logical sparse ranges on both verified snapshot devices. Only the intersection of two known zero holes is skipped. Every other byte is compared, even if physical block mappings match or only one side has an allocated range. Unsupported extent queries fall back to ordinary logical reads. A 500-case randomized comparator checks results against full byte equality, plus explicit I/O accounting and short-read rejection.

Version 2 subtree summaries use a bounded fixed-width binary format (64-byte header, 41 bytes per distinct reference) instead of JSON and hexadecimal blob IDs. The authenticated domain and cache directory were bumped; old summaries are ignored. Decoding rejects truncated, oversized, invalid-type and trailing-byte records before index validation. This reduces warm-cache parsing cost, not the need to validate every distinct reference.

A complete `--skip-if-unchanged` backup can now refresh the APFS baseline while keeping the exact existing restic parent ID. This is allowed only after the archiver has established identical root-tree identity and returned successfully, never on a dry run or incomplete source. The dedicated CLI test requires this no-op refresh. The benchmark additionally measures the production encrypted file cache with real local file reads (normally warm OS page cache), not only the in-memory map fixture.

Local APFS source certificates are now authenticated and encrypted with the repository key, bound to the repository ID and exact selection. Unauthenticated older JSON certificates are not accepted; the next complete backup establishes a fresh encrypted baseline. This is independent of the optional tree cache. Backup also reports upstream backend load/list calls and bytes by pack/index/snapshot/other type beneath the ordinary local cache. These count object bytes delivered through the backend interface, not physical network traffic or provider API calls; opening the repository before installing the cache and HTTP overhead are excluded. Current remote index and snapshot discovery remain mandatory, even on a warm cache.

### Monterey remount regression

On the real macOS 12.6.7 machine, two-snapshot comparison correctly returned zero dirty entries but the newly mounted snapshot's ephemeral st_dev changed the archived directory node and prevented --skip-if-unchanged. Archive nodes now use the verified backing source volume's device ID instead of the mount's ephemeral number. The actual mounted device ID remains unchanged in Stat/Lstat, descriptor checks, WAL authorization, and extent checks; the file saver obtains it separately. The source device number may change after reboot or remount of the backing volume, which can cause extra metadata updates; it is not a persistent volume UUID. The FSEvents/source baseline version and resume WAL version are bumped to prevent reuse of legacy archive identities. Previously committed snapshots remain readable. The first new backup may rebuild metadata, then consecutive unchanged backups should have identical tree identity.

The remount regression uses a relative src target to avoid live ancestor metadata mutations in the synthetic fixture. It also checks hardlink device/inode grouping and the privileged CLI test compares snapshot inventories before and after a no-op backup. The privileged APFS generation probe now covers ordinary writes, truncation/regrowth, replacement with preserved mtime, shared mmap held across snapshots, mmap closed before snapshot, hardlink alias writes, metadata-only xattr changes, and an APFS clone when available. It checks actual immutable contents and the exact comparator for every changed path, logging inode and generation values without using them as authorization. Equal nonzero generation plus equal inode on changed bytes is explicitly flagged as a counterexample.

## Dedicated cloud comparison workload

After the real local CLI gate passes, run the dedicated five-backup workload:

    sudo bash packaging/macos/run-live-cloud-e2e.sh --with-apfs-snapshot --snapshot-diff-benchmark --box Box: --onedrive OneDriveB: --keep-remote

This creates unique disposable repositories, uses a small 515-file fixture, and records initial, direct unchanged, direct modified, events modified and events unchanged runs. It requires actual direct snapshot comparison and positive tree-cache hits on the two direct runs, checks that no-op snapshot IDs remain identical, checks every restored file after direct and final runs, and finishes with check --read-data. Logs include elapsed time and upstream counters per backup; these do not include the subsequent snapshot inventory and restore/check operations. The events runs report actual selected modes, which may fall back to local comparison if event history is unavailable. The hosted rehearsal uses the same harness without APFS on local rclone backends and cannot establish APFS or real provider performance. The older full cloud suite remains a separate regression gate for interruption recovery, sparse data and parity.
