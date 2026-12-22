# Testing APFS backup performance

The benchmarks on `feature/directory-checkpoints` use disposable GitHub
macOS runners. They require neither cloud credentials nor access to user
backups. The four-mode workflow uses the hosted Mac's real Time Machine
snapshots and FSEvents. Run it only on an ephemeral Mac. It creates local
snapshots and leaves cleanup to disposal of the runner.

## How to read the measurements

- Compare phases with the same source, parent and change distribution.
  A lower total can hide a slower common case. Look at wall time, CPU
  seconds, peak resident memory, repository traffic and disk separately.
  CPU percentage is 100 times process CPU seconds divided by elapsed
  seconds. Two busy cores can therefore reach 200%.
- A performance comparison is valid only when publication and correctness
  checks pass. Check which plan the CLI actually selected. A fallback
  protects the backup but supplies no timing for the requested shortcut.
- CI timing varies with runner load, page cache, APFS layout, snapshot
  creation and mount time. Treat small differences as noise. Repeat any
  apparent regression before changing a default.
- Measure cloud startup, request latency and throughput separately. Local
  backend bytes and calls provide clues about remote costs. These runs do
  not model Box rate limits or VPN performance.

## Real files and four incremental plans

The `APFS four-mode incremental scale` workflow uses 100,000 files for a
pilot when its fixture changes. A qualifying feature-branch push with
`[10m]` in the commit message also schedules a separate 10,000,000-file
job. The workflow defines a manual file-count input for installations
where it is available for dispatch.

The generator writes 100 files per leaf, 100 leaves per group. Initial
contents are deterministic 32-byte binary strings. If initial free space
is constrained, the fixture can clone the first leaf of each group,
retaining distinct inodes and reporting this in the generation log.
The larger workload stresses real filesystem metadata, many tiny content
blobs and the repository index. Its payload is much smaller than 2 TiB.

The initial full backup establishes both event and APFS comparison
baselines. The daemon starts before the baseline boundary. After snapshot
publication, the generator changes 10% of paths. Five entire leaves and
ten files in each of another 50 leaves change in every group. The other
45 leaves stay clean. Equal proportions exercise the following edits.

1. Change one byte and put the original modification time back.
2. Append 32 bytes.
3. Truncate to seven bytes.
4. Rename in the same directory.
5. Delete and add a different name.
6. Replace atomically with a file of the original size.
7. Change only permissions.
8. Truncate to zero and regrow to the original size.
9. Replace with a clone of the newly appended file.
10. Change only an extended attribute.

Each incremental receives a copy-on-write copy of the original repository
and cache at the original paths. This keeps cache exclusions, selection,
parent ID and starting index contents stable. The modes run in fixed order.
The live daemon stops before disk replay. The snapshot comparison uses two
separate mounts. The final ordinary restic incremental visits all paths and
uses parent metadata checks. It does not force a reread of unchanged files.
The CLI uses `--no-scan` to remove the extra progress estimator,
`--resume=false` and `--index-cache-size 512` throughout. No network
backend is involved.

Each CLI timer includes repository and index startup, snapshot creation,
planning, traversal and publication. Fixture generation, mutation, repository
copying, restores and independent verification are outside the timer. The
daemon's own resource usage spans the initial backup, mutation and live
incremental. Its peak RSS should not be added to the backup peak as if the
two peaks necessarily coincided.

Each mode must publish a new snapshot with the exact initial parent and
correct file count. Every mode restores a changed and an unchanged leaf
and checks contents, modes and expected extended attributes. All four
root tree IDs must match. A streaming verifier independently reconstructs
all names, content IDs, lengths, permissions and fixture attributes in the
final tree. The final repository also passes through `check --read-data`.
Raw logs, measurements and daemon usage are in the four-mode artifact.

## Mixed files and sparse images

The `apfs-workload` job in the macOS build workflow runs the archive engine
on real, quiescent APFS files. The mixed trial uses a fixed chunker
polynomial, a local encrypted repository, real clonefile calls and hole
punches. It supplies known dirty paths directly to isolate traversal cost
from the time taken to collect history. Separate privileged CLI tests
exercise mounted snapshots and restore both to a fresh directory and over
an existing sparse image with obsolete bytes.

The eight phases cover initial backup, no change, one-byte clone edits
around block and chunk boundaries, different append sizes, sparse changes,
directory churn, scattered dense overwrites and a final unchanged pass.
The fixture includes hard links, symlinks, an empty directory, tiny files,
unaligned EOF, an all-hole image, file-to-directory replacement and a
fragmented image. Each published file is checked against the corresponding
source byte ranges using the stored chunk boundaries. Every pass checks
names, file counts, lengths and metadata. Each trial ends by reading and
checking all repository packs.

The script rotates mode order across three independent processes per mode.
Each row adds one capability to the preceding row.

| Mode | Behavior |
| --- | --- |
| read | Reread every file with the ordinary chunker |
| stat | Use ordinary parent file checks |
| sparse | Enable APFS sparse handling |
| clone | Also use verified physical extent hints |
| events | Supply the fixture's dirty paths |
| ordinary | Enable restic's ordinary local cache |
| metadata | Add the encrypted APFS tree and summary cache |
| cached | Add the reference validation cache |

The report gives median per-phase and whole-trial measurements. The timer
covers the archiver call. It excludes fixture setup, cache open and close,
and verification. Peak process RSS includes verification. The disk sample
uses allocated blocks in the repository and cache after each backup. The
traffic counters include encrypted backend objects across the archive call.
A review warning requires an increase over 25% and over a noise floor of
100 ms, 32 MiB RSS, 1 MiB transferred or 16 MiB disk. These are triage
thresholds, not pass criteria. The raw measurements remain available for
smaller effects.

The separate large-image process writes 64 sparse 32 GiB images. Most
logical bytes are zeros. The test tracks known writes at the beginning,
across 4 GiB, at 16 GiB and at the last byte. It punches holes or truncates
and regrows eight images, then writes across a block boundary above 24 GiB.
The oracle checks the position of every reference against a write ledger
and the known full-size zero blob ID. It avoids streaming 2 TiB of zeros.
That workload measures repeated references and large offsets. It cannot
predict compression or upload costs for 2 TiB of unique data.

## Pilot observations

Two separate 100,000-file runs completed on hosted Macs. Each changed
10,000 files and all four plans produced the same published tree within
that run. The [first pilot](https://github.com/sclsj/restic/actions/runs/50810215799)
restored samples and checked the packs in every repository. The
[repeat pilot](https://github.com/sclsj/restic/actions/runs/50811608087)
also checked every expected file in the shared result.

| Path | First wall seconds | Repeat wall seconds | Repeat CPU seconds | Repeat peak RSS MiB |
| --- | ---: | ---: | ---: | ---: |
| Initial full backup | 36.96 | 41.90 | 34.74 | 215.8 |
| Live daemon | 34.70 | 31.37 | 9.52 | 152.6 |
| Disk history | 14.50 | 27.34 | 8.46 | 166.8 |
| Snapshot comparison | 53.75 | 49.74 | 27.69 | 182.3 |
| Parent scan | 19.78 | 17.50 | 10.81 | 174.3 |

The repeat pilot's daemon used another 0.29 CPU seconds, peaked at
44.83 MiB RSS and wrote 2,094,790 bytes of journal. Both event paths
reported 13,000 entries. Changes involving old and new names can produce
multiple events per mutation. Disk history used the least backup CPU, but
its elapsed time varied enough to reverse its ranking against the parent
scan. Snapshot comparison read unchanged files in both snapshots and was
slowest in both pilots. Do not extrapolate these elapsed times linearly.

## Mixed and sparse measurements

[Run 50825059479](https://github.com/sclsj/restic/actions/runs/50825059479)
recorded these medians across the eight phases. These are archive-engine
timings. The four-mode CLI tests above include additional startup costs.

| Mode | Wall seconds | CPU seconds | Peak RSS MiB | Disk MiB | Sent MiB | Opens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| read | 4.679 | 9.349 | 219.6 | 117.6 | 117.56 | 24,967 |
| stat | 1.717 | 3.131 | 217.3 | 117.6 | 117.56 | 24,967 |
| sparse | 1.705 | 3.038 | 211.1 | 117.9 | 117.83 | 24,967 |
| clone | 1.566 | 2.829 | 189.8 | 104.3 | 104.25 | 24,967 |
| events | 1.473 | 2.634 | 190.5 | 104.3 | 104.25 | 3,501 |
| ordinary | 1.395 | 2.679 | 194.2 | 104.7 | 104.25 | 3,501 |
| metadata | 1.340 | 2.448 | 222.4 | 122.0 | 104.25 | 3,501 |
| cached | 1.344 | 2.502 | 210.3 | 122.0 | 104.25 | 3,501 |

Three trade-offs matter when interpreting the totals.

- Enabling clone handling reduced backend writes during three appends
  from 12,802,891 to 4,341 bytes. For seven isolated one-byte edits it
  increased writes from 8,790,085 to 9,736,046 bytes. Physical extent
  boundaries affect chunking, and the benefit depends on edit patterns.
- During directory churn, marking whole subtrees dirty cost 275 ms of
  CPU against 167 ms with ordinary parent checks and clone handling.
  The test deliberately marked some groups recursively, including a
  dense directory with a permission change. That can cause rereads
  of unaffected siblings. The effect repeated in
  [run 50811608095](https://github.com/sclsj/restic/actions/runs/50811608095).
- The ordinary cache already served repeated metadata locally in this
  small test. Extra caches cost about 17 MiB of disk. The final clean
  pass fell from 34 ms to 8 ms with metadata and reference caches.
  There was little additional benefit to reference validation alone
  on this particular mix of small summaries.

For the 2 TiB sparse workload, the first backup took 1.36 seconds and
the rewrite took 4.18 seconds. All six passes and their independent
verification peaked at 343 MiB RSS. An unchanged pass without caches
spent 4.38 seconds processing a tree with about 4.19 million references.
Filling the caches took 5.24 seconds. Subsequent passes took 12 and 16 ms
with no backend reads. The large improvement was already present when
the summary was available but the reference cache still missed. Repeated
zero references collapse to a small set of distinct blobs in a summary.
The repository and caches occupied about 99 MiB at the end. This
trade-off favors repeated reads of stable trees. The extra fill cost
can dominate if each subtree changes before its next use.

## Ten million real files

[The four-mode run](https://github.com/sclsj/restic/actions/runs/50811608087/job/156810910453)
created 10,000,000 independent 32-byte files in 100,000 leaf directories.
Generation took 990.67 seconds and consumed about 41.7 GiB of the runner's
free space. No initial clone groups were needed. The log for this revision
recomputed the low-space estimate in later stages before loading the saved
setting. Only the generation line describes how files were created. The
independent verifier used the saved setting. The generator took 269.63
seconds to make 1,000,000 changes. Each incremental started from the same
parent and produced tree
`03a6fc86d03c703be483b7a0470f73dfc74276d9384bfeade77d06ca13667aef`.
The oracle checked every entry, the restore samples passed and the final
pack check succeeded.

| Actual path | Wall time | CPU seconds | CPU use | Peak RSS MiB |
| --- | ---: | ---: | ---: | ---: |
| Initial full backup | 39m 47.82s | 4,000.87 | 167.6% | 3,280.4 |
| Full reread after live daemon rejected coverage | 43m 54.85s | 4,052.72 | 153.8% | 3,129.2 |
| Disk history | 16m 35.82s | 1,068.11 | 107.3% | 1,955.0 |
| Snapshot comparison | 1h 18m 54.43s | 3,385.16 | 71.5% | 1,948.5 |
| Parent scan | 14m 41.70s | 937.19 | 106.3% | 1,412.2 |

The final plan assertion failed because the daemon could not establish
complete event coverage. The daemon consumed 30.32 CPU seconds, peaked at
860.64 MiB RSS and wrote a 209,334,197-byte journal. The run did not
record enough information to establish whether macOS dropped events.
A valid disk replay later produced 1,300,000 dirty entries. It would be
worth testing a separately certified disk replay after the daemon rejects
a window. Never reuse the rejected event list or advance its cursor.

The parent scan was fastest and used the least memory during this burst.
Disk replay was about 13% slower and used about 543 MiB more peak RSS.
Snapshot comparison took 5.37 times the parent scan's elapsed time.
The modes added about 347 MiB each. The percentage of directories touched
matters as well as the percentage of files. This trial dirtied 55% of
leaf directories. It does not establish a cutoff for choosing a method on
other data. The generic event test watches the fixture directory directly.
The separate Data-volume history path has its own bounded path grouping
and coverage checks.

### Paced live-daemon trial

[Run 50917200209](https://github.com/sclsj/restic/actions/runs/50917200209/job/157176551062)
repeated the same 10,000,000-file workload and 1,000,000 edits on another
Mac, pausing 150 ms every 250 edits. A qualifying feature-branch push
with `[paced-live]` in the commit message selects this test alone in the
four-mode workflow. Mutation took 1,290 seconds outside the backup timer.
The daemon certified 1,300,000 dirty paths. Journal diagnostics found no
user or kernel drops, ID wraps, zero IDs, root changes or mount events.
The independent all-file verifier, sample restores and pack check passed.

| Path | Wall time | CPU seconds | CPU use | Peak RSS MiB |
| --- | ---: | ---: | ---: | ---: |
| Initial full backup | 48m 34.73s | 4,699.19 | 161.2% | 3,233.7 |
| Certified live daemon incremental | 18m 26.33s | 1,238.65 | 112.0% | 2,034.2 |

The daemon separately used 32.88 CPU seconds, peaked at 809.72 MiB
RSS and wrote 209,212,268 bytes of journal. The result demonstrates
that the daemon can cover this count of dirty paths. The changed pacing,
different runner and distinct parent prevent a controlled elapsed-time
comparison to the three successful incremental plans in the burst trial.
It also leaves the original cause of lost coverage unresolved.

## Sparse restore allocation

[The privileged restore test](https://github.com/sclsj/restic/actions/runs/50858967005/job/156975404955)
restored three images into an empty directory and over older copies.
After truncation and regrowth to the original size, a 2 MiB region that
previously contained data was confirmed to be a hole. All bytes matched
in both restores. Darwin reported about 40 MiB of holes in this source,
40 MiB in the fresh copy and 47 MiB in the overwritten copy. The clone
and append cases retained 48 MiB of holes in both destinations. At the
same time, the block count for each overwritten image exceeded its
logical length. Count logical holes and allocated blocks separately.
An overwrite can reserve storage despite retaining logical holes, so
free-space planning should not assume the cost of a fresh sparse restore.

## What to optimize next

1. Measure memory retained by clone extent hints for millions of small,
   unrelated files. The first full backup peaked above 3 GiB in both
   trials. Compare the same input with clone handling disabled, then
   measure a bounded cache against the clone-heavy cases before changing
   the default.
2. Test selective changes across fewer directories. Compare the ordinary
   parent walk, certified event tracking and a conservative grouped event
   list. Include both the daemon's memory and IPC costs. Keep coverage
   validation and the safe full-read fallback in every variant.
3. Retain the exact snapshot comparison as a recovery option. On this
   small-file mix it costs more than reading metadata for every path.
   Parent metadata checks have a different safety contract. They can miss
   changes that preserve every checked field. An invalid event window
   must never silently switch to trusting those fields.
