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
stores candidates. On resume the archiver checks every referenced tree
and data blob and its expected length against persisted repository
indexes. Pending blobs and unindexed uploads cannot authorize a directory
skip. If any reference is missing, or a record fails authentication,
the archiver walks that portion of the pinned source again. As with
normal reuse, this verifies index membership. It does not download and
audit every indexed pack.

A summary holds at most 4,096 references including its root. Larger
parents keep their smaller checkpoints. Hardlinked files, legacy sparse
layouts and source errors prevent consolidation of the containing tree.
These cases and very wide directories may increase storage and resume
time. During directory resume the separate progress-estimation scan is
suppressed. File, directory and byte counters are credited in bulk.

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
