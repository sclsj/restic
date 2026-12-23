# Incremental backups of the macOS Data volume

A checkpoint continues an interrupted backup of one pinned snapshot.
An incremental backup takes a **new** snapshot. It may reuse a directory
from the selected parent when the event log covers the intervening
changes and all referenced repository objects pass the index checks.
The old APFS snapshot can be gone. The published restic parent and a
matching local baseline are required for this shortcut.

## Choosing a consistency check

FSEvents can speed up eligible backups. **A successful replay can still miss writes.** macOS can defer a notification until an application closes
a file or releases a writable mapping. A snapshot can already contain
the new bytes. An incremental restore can then return older content, even
though all repository integrity checks pass.

In a [synthetic experiment on macOS 15 and 26](https://github.com/sclsj/restic/actions/runs/51217021363),
replaying device events with writers open missed seven files, including
a SQLite transaction log with a committed row. Walking all directories
still missed two files whose timestamps, sizes and inodes matched their
parent. Closing writers and replaying against the same frozen view
matched the forced restore in that experiment. This does not establish
how often missed writes occur in other workloads.

For a new backup, keep the same source and exclusion policy and omit
both bootstrap options. Choose the check before creating the snapshot.

* For a full directory walk, set `--use-fsevents=false --apfs-snapshot-diff=false`.
  This still permits reuse of individual files based on metadata.
* For a full content reread, use `--force --resume=false`. This starts
  a separate backup. Do not substitute it for a required resume.
  Prefer to quiesce applications or use consistent application exports
  when the state of multiple files must agree.

A later full reread verifies the new source. It cannot recover an earlier
version that was missed and has since changed. Repository checks establish
the integrity of stored data, independently of what the source contained.

## Additional APFS checks

An APFS snapshot walk now checks live and frozen file generations before individual parent reuse. `--apfs-native-diff` optionally adds the native driver's change list to that walk. See [native comparison and generation checks](native-apfs-diff.md) for the supported systems, limitations and fallback behavior.

The per-file check cannot see through a skipped directory. In a [hosted mutation test](https://github.com/sclsj/restic/actions/runs/51353273785), event-based pruning missed changes caused by punching holes in sparse files even when the writer had already closed. Use a full walk or a full reread when this matters.

## When it applies

The opt-in combination is `--use-fsevents --use-fs-snapshot --one-file-system`
with exactly one target, `/System/Volumes/Data`, on its verified APFS mount.
The cache, cloud and Time Machine exclusion flags can be used together.
The new mode does not start a daemon, use a host event cursor, or change
the repository, WAL or checkpoint formats. Generic FSEvents watches and
APFS snapshot comparison keep their separate eligibility checks.

By default the first run walks every directory and reads file contents.
Existing data still deduplicates in the repository. An older full backup
can also seed the first scan as described below. A later backup can report
`fsevents [disk-history]`. Even then, restic opens the repository, loads
the index and checks parent trees and their references. A cold tree cache
can require remote metadata reads. A successful plan alone gives no
guarantee of a particular upload speed or number of skipped directories.

## Starting from an older full backup

For one migration run, add `--fsevents-bootstrap` alongside the three
flags above and keep the original host, Data path and exclusions. Leave
the flag off subsequent runs. A matching published parent must be
available in the same repository. The old APFS snapshot and WAL are
unnecessary. The flag is an explicit choice to trust file metadata,
with the same underlying limitation as an ordinary restic incremental.
A file whose contents changed while all checked metadata stayed identical
can be missed. Choose the default full read if that risk is unacceptable.

When the local baseline file is absent, `fsevents [parent-scan]` walks
every directory of the new snapshot and applies current filters. For
each regular file it checks the exact parent path, size, modification
time, change time and nonzero inode. Both link counts must be one.
The previous node must have no recorded error. All content references
must pass the normal repository index and length checks, including
legacy sparse layouts. Changed, newly included and ambiguous files need
new reads. An unavailable reference follows the normal missing-blob
error and reread path. Metadata comparisons cannot verify remote media.

The flag cannot override a corrupt or mismatched existing certificate,
dropped events, a scheduled full read, a different host or a different
target. After a complete scan, an unchanged root under
`--skip-if-unchanged` can bind the freshly measured boundary to the
existing published parent. A timestamp alone never permits directory
skipping. A pinned resume keeps its separate identity checks.

## Local metadata budget

Snapshot backups using FSEvents or APFS comparison share a repository-local
[encrypted metadata cache](apfs-snapshot-diff.md#local-repository-tree-cache).
The additional cache is limited to 512 MiB. The ordinary pack and index
cache, event certificate, checkpoint files and APFS snapshot storage are
separate. Another encrypted file holds up to 2 MiB of
[previously validated summary digests](directory-checkpoints.md#reusing-reference-checks)
plus format overhead. Use `--no-apfs-metadata-cache` to turn off both
extra caches. Source reuse still requires a valid history and parent.

On an immutable APFS snapshot each cache marker filter remembers at most
4,096 directory decisions at a time. When this small table fills, a later
visit can read the same frozen marker again. Live filesystem filters retain
their existing behavior. The event certificate's list of paths to revisit
has a separate budget and survives marker table eviction.

## How it decides

* Before creating the new snapshot, sample an event boundary on the Data
  device. Bind the saved boundary to the repository, published parent ID,
  selection and volume UUID. Device history uses the entire volume as
  the watch root, including changes under firmlinks.
* Request overlapping history, wait for historical delivery and flush
  the stream. A missing overlap, dropped events, wrap, unusable root,
  unknown UUID or incomplete delivery prevents reuse. An event invalidates
  its path recursively and makes every ancestor eligible for traversal.
  Cache marker events invalidate the containing directory, even when the
  marker has just disappeared.
* Revisit the parents of previously excluded cloud placeholders and
  Time Machine items. Check previously observed cache tags again, including
  unreadable and malformed tags. Verify both old and current mount paths
  through ordinary traversal. Live volume and snapshot device checks
  remain in force. A failed read still prevents certification.
* Only a complete backup with a published snapshot can write the encrypted
  local `restic-data-events-*.enc` file. When `--skip-if-unchanged` returns
  an identical root, restic can update the event boundary for the existing
  published parent. This avoids replaying the same window every time.
* During device replay, the collector keeps up to 65,536 event paths and
  8 MiB of path text. The 4 MiB certificate can hold up to 32,768 paths
  to recheck. Both use the conservative grouping rule below.
* The implementation schedules a full read after 30 consecutive accelerated
  backups, including successful unchanged runs that refresh the boundary.
  Apple describes [persistent FSEvents history](https://developer.apple.com/library/archive/documentation/Darwin/Conceptual/FSEvents_ProgGuide/UsingtheFSEventsFramework/UsingtheFSEventsFramework.html)
  as advisory and recommends periodic full sweeps. The interval is a
  project choice. Use `--force` to request an earlier sweep.

A different selection, missing certificate, custom `--exclude-if-present`,
access-time capture, or a resumed source cannot use this device shortcut.
A resumed backup still has its own [directory checkpoints](directory-checkpoints.md).
Never infer publication from a progress counter or a local baseline file.

## Large change sets

When a path budget fills, restic sorts the retained names and groups
nearby paths at shared directory boundaries. For example, thousands of
files under one build directory can become a single requirement to
rescan that entire directory. Every merged path remains covered, including
descendants of moved directories and siblings affected by cache markers.
A busy directory can cause extra reads within its branch. The budgets
apply to the collected names, excluding the space used by lookup tables,
ancestors, and other parts of the backup process.

If grouping would require a volume-wide scan, restic rejects the event
plan or withholds the next certificate. Grouping cannot repair missing
history, dropped events, an unknown device, or a bad event path. The
ordinary full-read fallback still applies to an unsafe event window.

## What CI measures

The privileged macOS job uses a disposable repository and restricts the
Data target to a single generated directory. It creates a parent with
FSEvents off, bootstraps from it, then checks a device-history backup.
Restores verify edits, cache marker creation and removal and removal of
a Time Machine exclusion. It enables the cloud filter
without connecting a real File Provider account.

`TestDataHistoryNineMillion` uses the same 4,500 groups, 250 directories
per group and eight file slots per directory as the checkpoint test.
Synthetic events mark one file in every tenth group and a cache tag in
every twentieth. A separate 450 directories previously contained excluded
items. The test checks which of the nine million slots survive the
directory pruning decisions. Those counts depend on the chosen change
distribution. The timings exclude APFS reads, parent-tree validation,
repository index loading and transfers.

### Hosted results for revision 948b5860

[GitHub Actions run 50749786555](https://github.com/sclsj/restic/actions/runs/50749786555)
passed all three jobs. The macOS 26.7.3 privileged runner used a full
first read and accepted 6,089 dirty entries on the second run. Both
restores verified and the disposable repository passed a full data check.
The runner built a universal binary targeting macOS 12. This leaves
Monterey runtime behavior and real cloud provider transitions untested.

The synthetic planner built the index in 5.42 ms and made traversal
decisions in 670 ms. It selected 9,000 file slots for another visit and
8,991,000 for potential reuse. A separate 1,024-file traversal benchmark
measured medians of 36.0 ms and 1,095 source opens for ordinary parent
comparison, 13.7 ms and seven opens for a clean event plan, and 20.8 ms
and 72 opens with one dirty directory. These local timings exclude
cloud latency and cannot predict a full-volume backup duration.

### Bounded metadata experiment

The [first cache run](https://github.com/sclsj/restic/actions/runs/50752828220)
kept 4,415 of 4,500 synthetic summaries. A single lookup slot per tree
caused avoidable collisions. [Revision fc23a6e5](https://github.com/sclsj/restic/actions/runs/50756028468)
tries up to four slots within the same fixed table. All 4,500 groups
survived reopening in this workload. Filling from checkpoint summaries
took 2.51 seconds. The file had a logical size of 492.52 MiB including
the tree region. Opening took 18 ms and checking the cached references
against the in-memory index took 9.36 seconds.

The scale test explicitly feeds the cache one summary per group after
measuring checkpoint recovery. This isolates cache capacity, collisions,
reopening and validation. Real directory shapes, hardlinks, failed reads,
repeated content and ongoing edits affect which summaries can be produced
and retained. These results do not predict a production hit rate.

The same run's macOS 26.7.3 CLI test began with FSEvents disabled. The
bootstrap reused three files, captured an edit and populated the tree
cache. The following device-history pass served all 11 tree reads locally.
Both restores verified. A deliberately damaged event certificate then
forced the strict full-read fallback with bootstrap requested. A separate
2,048-file benchmark measured median subtree validation times of 19.43 ms
cold and 0.36 ms with a warm encrypted summary, reducing tree loads from
72 to zero. This speedup applies only to that validation step.

### High-volume replay and marker memory

[Run 50763441383](https://github.com/sclsj/restic/actions/runs/50763441383)
tested revision `2fc6c5be`. In a synthetic tree with nine million file
slots, one million changes were concentrated in 500 of 4,500 groups.
Twenty grouping passes reduced the retained set to 25,621 paths. The
test checked every changed file and all 4,500 group decisions. The other
eight million slots remained eligible for reuse. Collection took 2.09 s
and building the lookup index took 25 ms. These timings exclude OS event
delivery, file reads, repository validation and network access.

A separate test generated 1,125,000 directory names and eight marker
lookups per directory. Retained Go heap for the decision table measured
139.17 MiB with the original policy and 0.42 MiB with the APFS limit.
The table peaked at 4,096 entries. This comparison isolates one component
of the scan and does not measure peak process memory.

On the hosted Mac, the Data fixture verified both restores. An unchanged
backup refreshed the saved boundary while the list of published snapshots
stayed identical. Damaging the certificate forced the full-read fallback
even with the bootstrap flag enabled.
