# Migrating a legacy macOS Data backup

Both features are opt-in. They support the version 4 full Data-volume file
journal with three consecutive headers (start, snapshot identity, event
boundary). Keep the completed WAL and its read-only mount. The historical
reader opens the journal read-only, never creates a lock or sidecar, and
rejects a symlink as the final path component. The WAL has checksums but
cannot establish the authenticity or completeness of a repository snapshot.

## Offline audit

Run on the source Mac with the original snapshot still mounted. No repository
or password is needed. Pass the original cache base and the same ordered
exclusions and selection flags. For example, for a backup with cache markers
and cloud placeholders excluded, plus any original path exclusions in the
shell array `exclusions`, use

```sh
restic apfs-audit --journal "$old_wal" --mount "$pinned_mount" \
  --cache-base "$original_cache" --exclude-caches --exclude-cloud-files \
  "${exclusions[@]}" --max-examples 20
```

The command requires the original selection fingerprint and a read-only
mount of the recorded name and persistent UUID on the Data volume.
It uses the backup scanner, including its snapshot-aware exclusions and
volume checks. It reads metadata, exclusion markers and the journal. It
never opens a repository, mounts a snapshot or takes ownership of a mount.

The JSON summary counts selected regular files, missing WAL entries,
metadata or basic layout differences, latest WAL paths outside the walk,
and source errors. Only a successful scan with no discrepancies or filter warnings sets
`Passed` to true. Examples are off by default. A nonzero exit means the
audit found discrepancies or could not finish reliably. Investigate source
errors before interpreting unvisited paths. Current mounts and exclusion
behavior may differ from the original run. A missing record may also mean
the old writer failed to journal a file that the backup did store.

The reader checks frame checksums, rejects torn records, checks full paths
on hash hits and uses the last duplicate. Memory grows with distinct file
count and the largest record. Records over 256 MiB are refused explicitly.
No temporary copy of the WAL is needed. Matching metadata covers inode,
size, link count, modification and change times, mode and owner. This is
not byte verification. Directories, symlinks, xattrs, remote packs and the
published tree require separate checks.

## First incremental backup with retained history

Read [Choosing a consistency check](data-volume-incrementals.md#choosing-a-consistency-check)
before enabling metadata reuse. Historical events add reasons to read
files. Missing notifications and unchanged metadata can still hide
modified bytes.

Use an explicitly identified, independently confirmed parent. The legacy
WAL does not contain the published parent ID. The following is a **backup**
command, separate from the read-only audit. Add the normal repository,
credential and original selection options to this example.

```sh
restic backup --parent "$parent_id" --resume=false --use-fs-snapshot \
  --one-file-system --use-fsevents --fsevents-bootstrap \
  --fsevents-bootstrap-wal "$old_wal" --cache-dir "$original_cache" \
  --exclude-caches --exclude-cloud-files "${exclusions[@]}" /System/Volumes/Data
```

This one-time mode requires an absent Data baseline and disables resume to
keep the historical journal out of the writable resume path. It cannot
resume its own interrupted traversal. It validates repository, selection,
host, parent path, recorded path exclusions and volume identity. It rejects
a parent that finished before the journal began. It uses the original WAL start time
minus a minute to look up a per-device event boundary. The host event ID
and later publication time never authorize reuse. Missing or incomplete
history stops this explicit mode. Ordinary bootstrap remains available
without the WAL option.

Every directory is visited to rediscover mounts, excluded placeholders
and cache markers. Historical events can only force additional rereads on
top of strict parent metadata and index checks. This may cost more than
plain metadata bootstrap. For example, a coarse event can invalidate a
whole directory. Clean individual files can avoid content reads. Only a
successful, complete run with verified coverage can establish a new local
baseline for normal subtree skipping on subsequent backups. The usual
periodic full read remains in force.
