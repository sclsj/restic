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

Expect a full traversal **and content reads** on the first run, including
after switching from a backup made without this mode. Existing data still
deduplicates in the repository. A later backup can report
`fsevents [disk-history]`. Even then, restic opens the repository, loads
the index and checks parent trees and their references. A cold tree cache
can require remote metadata reads. A successful plan alone gives no
guarantee of a particular upload speed or number of skipped directories.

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
Data target to a single generated directory. It checks restored content
across two actual snapshots, including cache marker creation and removal
and removal of a Time Machine exclusion. It enables the cloud filter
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
