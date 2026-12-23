# Resuming an APFS backup

New macOS backups with `--use-fs-snapshot` and `--resume` (enabled by
default) use directory checkpoints. The repository and restore formats
are unchanged. Checkpoints apply only to an interrupted run on the same
immutable APFS source. A subsequent incremental backup can use the
published restic snapshot as its parent.

## Files to keep together

For a journal named `job.wal`, keep the following files in a private
directory on a local filesystem.

| File | Purpose |
| --- | --- |
| `job.wal` | Version 4 source identity, selection and sidecar identifier |
| `job.wal.lock` | Stable exclusive lock shared with legacy readers |
| `job.wal.dirs-<id>` | Transactional bbolt database with encrypted, authenticated record values |

Keep the pinned snapshot mounted. Repeat the original selection with the
same repository, cache settings and journal path. Add `--require-resume`
to reject a fresh start and retain the checkpoint and mount even after
successful publication. If the header names a database that is absent,
unsafe or fails identity verification, the command stops. Recover the
matching pair of files before retrying. Avoid copying a live database.

A successful ordinary run releases its mount and removes its journal
and database. An interrupted or incomplete run retains recovery state.
A checkpoint does not establish snapshot publication. Check the exit
status, reported read errors and the saved snapshot ID in the repository.

## Snapshot retention

[Time Machine manages local snapshots](https://support.apple.com/en-us/102154).
It can remove older snapshots as they age or space runs low. Turning off
automatic backups can itself cause snapshots to be removed. Leave macOS
storage management and Time Machine services enabled.

Mounting provides best-effort retention. The kernel refuses
[direct deletion of a mounted snapshot](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/man/man2/fs_snapshot_create.2).
A [forced unmount](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/man/man2/mount.2)
can invalidate an open descriptor and permit subsequent deletion.
The active backup holds a directory descriptor and a lock. Interruption
normally leaves the read-only mount in place after releasing both.
A comparison that borrows this mount leaves it in place. A reboot, an
unmount or a rename can still prevent resume.

Restic checks the current volume, persistent snapshot identity, original
descriptor and mount path after source reads, before publishing a snapshot
or accepting an unchanged result. Failed validation stops the backup and
prevents a baseline refresh. Preserve the journal and its sidecar. A
required resume can proceed only if the original identity can be verified
again. Never substitute a different view. If only the previous comparison
source fails validation, restic discards the comparison and rereads the
current source in full.

In a [130-minute observation on one hosted macOS 26.7.3 runner](https://github.com/sclsj/restic/actions/runs/51288549442),
one of two released snapshots disappeared between 70 and 75 minutes of
age with about 95 GiB free. The loss preceded the next snapshot request.
Both mounted views and both mounted views with open descriptors stayed
readable through that request. The experiment cannot establish the
thinning policy, the effect of low space, or a guarantee for other Macs.

Retention holds blocks displaced by subsequent writes. Free disk space
can fall substantially while a backup is paused. Avoid blanket retention
or disabling storage services. Ordinary completed runs release their
mounts. The routine Data history path only needs a published parent and
its matching local certificate. An optional two-snapshot comparison
falls back to rereading files if the older view has disappeared.
Do not run `apfs-snapshots cleanup` while relying on a retained mount.

## Compatibility

A pre-existing v4 per-file WAL continues through its existing decoder
and offset index, including oversized records. There is no in-place
conversion. The next fresh job uses the new storage. Older v4 readers
can read the source header and walk the pinned source again. They
cannot consume or clean up the sidecar and may append legacy records.
Use the same binary version throughout recovery when possible.

## Safety and performance

The tree workers combine eligible children into a directory record.
A transaction replaces those child records together with the parent.
Files in unfinished directories retain individual records. The writer
batches changes and checks the batch size and age on each update. A
crash can lose an uncommitted batch, which causes work to be repeated.

Each record binds the job header, archive path, canonical source path
and file or directory identity. Lookup also requires the verified
snapshot mount device. Keys are lookup hints. The authenticated record
must match the requested path exactly. The small identity WAL remains
plaintext, so protect the directory even though database values are
encrypted.

A completed tree callback may precede pack upload. The database therefore
stores candidates. Each referenced tree and data blob must match its
expected length in the persisted repository indexes. The archiver can
reuse a previous successful check under the conditions below. Pending
blobs and unindexed uploads cannot authorize a directory skip. If any
reference is missing, or a record fails authentication, the archiver
walks that portion of the pinned source again. As with
normal reuse, this verifies index membership. It does not download and
audit every indexed pack.

A summary holds at most 4,096 references including its root. Larger
parents keep their smaller checkpoints. Hardlinked files, legacy sparse
layouts and source errors prevent consolidation of the containing tree.
These cases and very wide directories may increase storage and resume
time. During directory resume the separate progress-estimation scan is
suppressed. File, directory and byte counters are credited in bulk.

## Reusing reference checks

The first time restic encounters a directory checkpoint or cached subtree
summary, it checks every reference. Writing a checkpoint does not count as
validation. A first resume after an interrupted upload can still pay that
full cost. A later attempt can skip repeated index lookups for a summary
that already passed. Restic still authenticates and decodes the summary.
It also repeats the source identity and selection checks for a resume, or
the change history checks for an incremental backup.

The local file `backup-reference-checks-v1` holds at most 65,536 SHA-256
digests of complete validated summaries. Its maximum size is 2 MiB plus
a small header, nonce and authentication tag. The encrypted record is
bound to the repository key and ID, repository version, index decoder and
sorted list of full persisted index file IDs. Each eligible summary must
have at least 64 references. Smaller ones use direct lookups.

- A different index listing at startup, including just one additional
  index, causes a miss. Loading the same files in another order is safe.
- During backup, newly published indexes can extend the same in-memory
  index. Restic saves the results against the extended list. Replacing
  the in-memory index or finding conflicting sizes for the same typed
  blob disables reuse of those results.
- Restic saves periodically and at close. An interruption can lose recent
  results. A damaged or busy file falls back to checking references.
  Missing blobs still require reprocessing the affected subtree.
- Keep the same cache directory and account across runs. On APFS this
  cache is automatic with directory checkpoints or the backup summary
  cache. `--no-apfs-metadata-cache`, `--no-cache` and dry runs bypass it.
  The separate `--index-cache-size` setting controls index decoding.
  No repository, snapshot or journal format changes are required.

The `apfs reference cache` line reports eligible summary hits and misses.
It counts neither files nor backend transfers. A hit cannot establish
that every remote pack is still readable.

## Hosted workload

The macOS workflow runs `TestDirectoryCheckpointNineMillion` on the
feature branch and on manual dispatch. It generates 4,500 groups of
250 directories with eight unique single-blob files each. It writes the
real checkpoint store, closes and reopens it, and validates 10,129,500
references using a prebuilt restic index. The `checkpoint-scale` artifact
includes timings, file sizes, Go heap deltas and process peak RSS.
The index and memory-mapped database contribute to RSS. Heap deltas
alone do not measure those costs.

The workload isolates checkpoint operations. It does not create nine
million APFS files, time repository index downloads, or contact a cloud
provider. A separate privileged test interrupts publication on an
ephemeral Mac, changes the live source, remounts the original snapshot
and verifies both the recovered bytes and that descendants were skipped.

## Repository index startup

Opening a checkpoint database does not establish which objects are
available in the repository. Each new restic process still lists index
files, loads them from the local restic cache or backend, authenticates
them, and builds an in-memory table. A directory can be reused only after
its references pass validation against persisted entries.

The loader processes up to six index files at once. It merges each
decoded file into a private table and releases the file's entries while
the remaining files load. On a successful cold load the table becomes
the master index. A failed decode stops an ordinary load. The existing
check and repair callbacks can still report and skip a damaged file.

A second load in the same process lists the files again. It skips known
index IDs before fetching their contents and merges new entries without
renumbering existing ones. If an index file has disappeared, the loader
discards the previous table and rebuilds from the current listing.
This in-process optimization works with either local cache format.

A common entry takes 48 bytes on 64-bit systems, including the complete
32-byte blob ID. The lookup table uses a randomized hash and checks the
full ID on every hit. The pack position, offset and both lengths have a
lossless fallback. A pack position of 524,287 or higher, an offset of
128 MiB or higher, or either length of at least 8 MiB uses an additional
16-byte record. Repositories with many such entries can use more memory
than the previous layout. The repository format, checkpoint format and
restore commands are unchanged.

### Reusing decoded indexes across restarts

To opt in, add `--index-cache-size 512` to the existing `backup`
command. The number is a per-repository limit in MiB. Keep the same
`--cache-dir` and user account across runs. With `-v`, restic reports
cache hits, misses, newly stored files and total compact size. The
option changes only local index loading. Keep the original source,
selection, snapshot and `--require-resume` settings when resuming.

The default is zero. Omitting the flag, setting it to zero, using
`--no-cache` or doing a dry run bypasses the compact cache and leaves
existing compact files in place. The APFS tree and summary cache has
its own settings and budget.

On the first enabled load, restic uses ordinary cached index objects
when present. It converts each successfully decoded index independently
and removes its redundant local raw copy after publishing the replacement.
New indexes written during the backup follow the ordinary cache path
until the next enabled load. The repository itself is unchanged.

The limit counts compact file contents including encryption overhead
and the temporary write. It excludes filesystem allocation overhead,
ordinary cache objects, checkpoints and the repository itself. A smaller
positive limit trims entries after a successful repository listing.
Files that would exceed the remaining budget or the per-file encoding
limit stay on the ordinary path. A busy or unusable compact cache also
falls back to ordinary loading. Other commands, older binaries and
backups without the option may need to fetch raw index files again.
Consider that cost on a metered connection.

Each repository cache has a private `backup-index-v1` directory. The
loader uses a nonblocking lock and publishes each entry by rename.
XChaCha20-Poly1305 authenticates each record with its full index ID.
The key is derived using HKDF with the repository key, repository ID,
format version and decoder version. Full blob IDs, pack IDs, duplicate
locations, offsets and lengths survive conversion. Hash table links
are rebuilt in memory.

The repository listing determines which index IDs are eligible. New
IDs use normal authenticated loading. Removed IDs disappear from the
next load. A failed listing stops the operation without treating missing
results as deletions. A damaged local record is a cache miss. If normal
loading also fails, the backup stops. As with the standard cache,
a hit does not audit remote bytes or prove that a pack still exists.
Check and repair use the original index format.

### Hosted index measurements

[Run 50792873861](https://github.com/sclsj/restic/actions/runs/50792873861)
compared revision `b271d73c` with the index package from `4192d88f`.
Both binaries read the same 203 compressed, encrypted v2 index files
from a disposable local backend on a hosted Mac. The records represent
nine million data blobs and 1,129,500 tree blobs, with alternating 32 MiB
and 64 MiB pack targets. The fixture includes compressed and uncompressed
blob locations. It contains no pack payloads or personal data.

Each column gives the median of three fresh processes. The workflow
alternated their order and set the Go memory limit to 3 GiB. Each
process loaded the index, verified all 10,129,500 sizes, sampled exact
locations, then reloaded the unchanged index in that same process.

| Measurement | Previous | Compact |
| --- | ---: | ---: |
| Process peak RSS across all three phases | 1,308.02 MiB | 1,012.50 MiB |
| Retained Go heap increase after loading | 603.07 MiB | 525.73 MiB |
| First index load | 6.58 s | 6.22 s |
| Generate IDs and verify references | 6.17 s | 6.22 s |
| Unchanged reload | 5.53 s | 5.89 ms |
| Index content reads on reload | 203 | 0 |

The first load read all 203 files in both versions. The compact loader
uses the first 16 decoded files to estimate capacity, with a speculative
bucket limit of 32 MiB per blob type. A skewed sample can cause additional
growth. First-load times ranged from 5.57 to 6.37 seconds with the new
code and from 6.20 to 7.52 seconds with the previous code. Filesystem
cache state and runner load affect these timings.

The separate directory test reopened its 439.02 MiB checkpoint store in
1.49 ms. It spent 10.26 seconds validating the references against a
prebuilt index. Its process peaked at 1.47 GiB RSS including mapped
files. Neither test measures a full backup, cloud latency, or time to the
first upload. The RSS figures come from separate processes and should
not be added together.

### Persistent cache measurements

[Run 50802613321](https://github.com/sclsj/restic/actions/runs/50802613321)
used revision `c177967b` with two separately populated caches on a hosted
Mac. Both held the same 203 encrypted indexes for nine million synthetic
files and 1,129,500 tree references. The trial converted one cache with
a 512 MiB limit. Conversion took 5.41 seconds, stored all 203 entries,
left no duplicate raw index files and read zero index contents from
the backend.

Each measurement below is the median of three fresh processes in
alternating order. Both variants listed the repository and read zero
index contents from the backend. The compact cache had 203 hits on
each start. Each process checked all 10,129,500 sizes, sampled exact
blob locations, then repeated the listing and in-process load.

| Measurement | Ordinary cache | Compact cache |
| --- | ---: | ---: |
| Fresh-process index load | 5.63 s | 1.99 s |
| Generate IDs and verify references | 5.24 s | 5.12 s |
| Peak RSS of the index test process | 996.28 MiB | 712.75 MiB |
| Retained Go heap increase after load | 525.72 MiB | 500.06 MiB |
| Logical size of cached index files | 365.65 MiB | 342.97 MiB |

The speedup comes from avoiding repeated JSON decoding and decompression.
Restic still builds in-memory lookup tables and validates checkpoint
references. Timings exclude opening the repository, real cloud listing
latency, source traversal and uploads. Disk usage depends on the original
compression ratio and pack layout. Some indexes can grow on conversion.

### Reference validation measurements

[Run 50806129611](https://github.com/sclsj/restic/actions/runs/50806129611)
used revision `fcec7d03` on a hosted Mac. The checkpoint test processed
4,500 groups with 10,129,500 references to nine million synthetic files
and their directory trees. All passes used the same prebuilt restic index
and open checkpoint database. The test modeled the persisted index file
IDs and reopened the encrypted validation file with a new in-memory index
identity. The separate index startup test uses actual encrypted index files.

| Validation path | Elapsed | Per-blob size lookups |
| --- | ---: | ---: |
| Directory checkpoints, cache disabled | 6.46 s | 10,129,500 |
| Directory checkpoints, populate and save | 5.69 s | 10,129,500 |
| Directory checkpoints, reopen and reuse | 0.73 s | 0 |
| Encrypted metadata summaries, direct checks | 5.37 s | 10,129,500 |
| Encrypted metadata summaries, reuse checks | 1.13 s | 0 |

The reference file took 144,067 bytes. Retained Go heap increased by
0.31 MiB after reopening it. The checkpoint process peaked at 1.46 GiB
RSS, including the prebuilt index and mapped files. The checkpoint store
itself occupied 439.91 MiB and reopened in 0.89 ms.

These are individual passes in order. The first pass can warm filesystem
pages for the second, so the faster fill time does not establish a speedup
on a cache miss. The last pass used the same summaries already validated
through the checkpoints. Real data can have fewer eligible summaries,
different grouping or a changed index listing. These timings omit
repository startup, source change detection, network latency and uploads.
