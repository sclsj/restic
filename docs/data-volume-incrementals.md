# Incremental backups of the macOS Data volume

A checkpoint continues an interrupted backup of one pinned snapshot.
An incremental backup takes a **new** snapshot. It may reuse a directory
from the selected parent when the event log covers the intervening
changes and all referenced repository objects pass the index checks.
The old APFS snapshot can be gone. The published restic parent and a
matching local baseline are required for this shortcut.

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
separate. Use `--no-apfs-metadata-cache` to turn off just this extra cache.
A cache hit helps with parent-tree reads and does not authorize skipping
a source directory.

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
* Only a complete, successful publication writes the encrypted local
  `restic-data-events-*.enc` file. The file also records directory paths
  that must be revisited. Its size limit is 4 MiB with at most 32,768
  distinct dependencies. If a limit is exceeded, the new parent cannot
  use the shortcut next time. The replay collector also falls back
  if its path count reaches 250,000 and more events arrive.
* The implementation schedules a full read after 30 consecutive accelerated
  publications. Apple describes [persistent FSEvents history](https://developer.apple.com/library/archive/documentation/Darwin/Conceptual/FSEvents_ProgGuide/UsingtheFSEventsFramework/UsingtheFSEventsFramework.html)
  as advisory and recommends periodic full sweeps. The interval is a
  project choice. Use `--force` to request an earlier sweep.

A different selection, missing certificate, custom `--exclude-if-present`,
access-time capture, or a resumed source cannot use this device shortcut.
A resumed backup still has its own [directory checkpoints](directory-checkpoints.md).
Never infer publication from a progress counter or a local baseline file.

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
