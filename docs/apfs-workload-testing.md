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

## Testing how widely changes are spread

The locality test runs 18 successive states of a 10,000-file APFS tree.
It uses 10 groups of 10 folders containing 100 distinct 32-byte files
each. Every state uses the same source paths, inodes and timestamps across
four strategies. Each strategy starts with a separate encrypted repository
and keeps its own parent chain. The order rotates across states and three
independent trials.

| Strategy | What it measures |
| --- | --- |
| walk | Visit every file and check parent metadata |
| precise | Supply the changed paths and use the ordinary repository cache |
| summaries | Use those same paths with encrypted tree, summary and reference caches |
| coarse | Use the same caches and recursively invalidate every affected leaf |

The test starts with a full backup, fills subtree summaries, checks
references and measures a warm pass. Then it changes one file and compares
10, 100 and 1,000 edits grouped together or spread across folders. The
remaining states cover permission changes, repeated notifications for
unchanged files, atomic replacements preserving size and modification
time, rewriting half or all files, exchanging entire directories between
parents and a final quiet pass.

The test counts file saver starts separately from metadata opens. For
example, with one edit in each of 100 folders, precise coverage must read
100 files and recursive leaf coverage must read 10,000. All four published
roots must match at each step. Each root is independently checked against
the source. Every repository gets a pack check. The artifact contains
per-trial JSON and median tables for elapsed time, CPU, file reads, opens,
allocated bytes, backend traffic and disk. RSS covers all four repositories
and verification in one process. The timer excludes the cost of discovering
changes, building the event index, opening and closing caches and checking
the result. The fixture supplies complete events and deliberately broadens
them for the coarse case. It does not predict how often macOS will do so.

## Measuring memory separately from total backup cost

The APFS workload job compares three clone cache policies on a million
unique tiny extent hints. It checks large clone reuse before and after
filling the cache with unrelated extents. The production cache admits
extents larger than 512 KiB and keeps up to 32,768 physical keys and
131,072 blob IDs in insertion order. The IDs occupy at most 4 MiB, plus
table, key and allocation overhead. Every hit still reads and verifies
the logical extent. A miss or eviction costs chunking work. It leaves
physical chunk boundaries and stored file content unchanged.

A second test compares the old and compact event indexes on 1.3 million
invalidations distributed across 55,000 of 100,000 folders. Both must
give the expected answers to 520,000 lookups. The test requires at least
25% less retained heap after GC, excluding the shared input and probes.
The compact index represents a logical path and its Data-volume spelling
with one key. It handles the physical root's ancestors, nested prefixes,
case and Unicode aliases, and recursive events separately. Differential
tests use the previous implementation as the reference.

A qualifying scale workflow push with `[paired]` also builds the old
revision `fe00f29d` and the candidate on one hosted Mac. It creates
500,000 real files once. Both binaries run twice against copies of the
same empty repository, with a separate clone-disabled control. The first
old binary's full backup supplies the parent, cache and cursor for every
incremental. After 50,000 changes the job runs two disk-history trials per
binary and a parent walk. Reversing the order within each pair helps
expose runner drift. The workflow checks plan selection, common tree IDs,
restores, every edited and untouched file and all packs. Peak RSS here is
for the individual CLI process. It includes startup and publication.

### Results for the bounded clone cache and compact event index

[The hosted isolation tests](https://github.com/sclsj/restic/actions/runs/50972988893/job/157362657740)
measured the following costs. These are retained Go heap deltas. The tiny
hint timer covers admission, lookup and recording, excluding the ordinary
file reads, chunking, blob hashing and repository writes.

| One million tiny hints | Retained MiB | Wall ms | Large hits after tiny hints | Large hits after 32,768 more large hints |
| --- | ---: | ---: | ---: | ---: |
| Previous map | 222.1 | 487 | 128/128 | 128/128 |
| Bounded, every hint admitted | 13.8 | 357 | 0/128 | 0/128 |
| Bounded, skip tiny hints | 0.8 | 0.84 | 128/128 | 0/128 |

All three policies found 128/128 recent large hints. Skipping tiny hints
protects older large clones from being displaced by small files. A working
set larger than the limit still loses reuse opportunities. The mixed trial
again measured about 4.3 KB of writes for appends with clone handling and
12.8 MB without it. Single-byte edits cost about 9.74 MB versus 8.79 MB.
The 2 TiB sparse oracle verified 4,194,680 references on its final pass.

| 1.3 million dirty paths | Keys | Retained MiB | Build ms | 520,000 lookups ms |
| --- | ---: | ---: | ---: | ---: |
| Previous | 2,712,012 | 245.5 | 1,724 | 564 |
| Compact | 1,356,005 | 142.6 | 1,034 | 439 |

Both indexes skipped the same 245,000 probes and required traversal for
the other 275,000. The compact index saved about 42% of retained memory.
The incoming event list, daemon memory, IPC decoding and repository index
are additional costs. The Data-root stream already groups paths within
a separate budget, so its savings can be smaller.

[The 100,000-file CLI pilot](https://github.com/sclsj/restic/actions/runs/50972988957/job/157362657908)
selected all four requested plans and produced identical trees with
3,655,042 packed bytes added per incremental. The live daemon recorded
16,058 events and no drops. Live backup took 24.01 s, disk replay 15.66 s,
snapshot comparison 83.37 s and the parent walk 29.12 s. The ranking has
varied between pilots. All-file verification, sample restores and the
final pack check passed.

An explicit daemon rejection still requires a full read unless another
independent supported source such as a verified snapshot comparison is
available. Generic disk replay supplies no independent evidence that lost
events are recoverable. The daemon now reports the first observed cause
of lost coverage, with separate diagnostics for the volume, watch roots,
retained history floor and delivery boundary. Older clients can continue
to use the existing full-scan flag.

### Locality results

[Three matched trials](https://github.com/sclsj/restic/actions/runs/50973255417/job/157363522928)
completed all 216 backups. The following are median archive times in
milliseconds. Read counts distinguish precise and coarse event coverage.

| State | Walk | Precise | Summaries | Coarse | Precise / coarse reads |
| --- | ---: | ---: | ---: | ---: | ---: |
| Initial | 564 | 528 | 529 | 568 | 10,000 / 10,000 |
| Fill | 196 | 76 | 80 | 78 | 0 / 0 |
| Validate | 176 | 71 | 5 | 5 | 0 / 0 |
| Warm | 181 | 73 | 4 | 4 | 0 / 0 |
| One edit | 195 | 87 | 92 | 101 | 1 / 100 |
| Ten in one folder | 197 | 90 | 20 | 23 | 10 / 100 |
| Ten in ten folders | 198 | 123 | 123 | 149 | 10 / 1,000 |
| 100 in one folder | 215 | 91 | 34 | 37 | 100 / 100 |
| 100 in 100 folders | 204 | 528 | 519 | 658 | 100 / 10,000 |
| 1,000 in ten folders | 319 | 196 | 189 | 193 | 1,000 / 1,000 |
| 1,000 in 100 folders | 291 | 567 | 580 | 697 | 1,000 / 10,000 |
| Permissions only | 187 | 443 | 504 | 698 | 100 / 10,000 |
| Repeated events, no edits | 192 | 517 | 542 | 675 | 100 / 10,000 |
| Atomic replacements | 223 | 145 | 163 | 157 | 100 / 1,000 |
| Rewrite half | 500 | 700 | 684 | 695 | 5,000 / 10,000 |
| Rewrite all | 710 | 739 | 748 | 739 | 10,000 / 10,000 |
| Exchange two folders | 252 | 100 | 92 | 110 | 200 / 200 |
| Quiet after changes | 205 | 66 | 9 | 13 | 0 / 0 |

The first small edit after a quiet pass can need summaries for children
that were previously covered by a single parent summary. The states
form a sequence, so compare strategies within a row. For example, the
one-edit row cannot predict the steady-state cost of repeating one edit.

Spreading 100 edits across all leaves raised metadata opens from 121 to
10,111 with exact events and summaries. File reads stayed at 100. CPU
rose from 34 to 557 ms. Coarse coverage pushed CPU to 1,088 ms with
10,000 reads. Spreading the edits also changed more directory trees.
The summaries strategy wrote 23,140 bytes for clustered edits and 546,996
for scattered ones. All strategies had similar upload volumes for a given
state. The encrypted caches cost about 42 MiB of additional disk at the
end. Combined peak RSS was 269 to 287 MiB across the three processes.

The results support retaining precise events for as long as the memory
budget allows. Neither the fraction of changed files nor the number of
events alone predicts traversal cost. The parent walk is a useful control.
It cannot replace a required reread after a failed coverage check.

### Paired CLI results

[The 500,000-file comparison](https://github.com/sclsj/restic/actions/runs/50972988957/job/157362658204)
used one Mac for both versions. The columns below show means of two
processes per version, with single runs for the two controls. CPU time is
the sum of user and system time. Peak RSS is the mean of process peaks.

| Path | Wall s | CPU s | Peak RSS MiB | Individual RSS MiB |
| --- | ---: | ---: | ---: | --- |
| Previous full | 114.88 | 153.60 | 621.35 | 587.9, 654.8 |
| New full | 106.54 | 149.15 | 436.50 | 463.3, 409.7 |
| New full, clone handling disabled | 98.97 | 141.62 | 414.10 | 414.1 |
| Previous disk history | 55.86 | 49.62 | 314.85 | 327.0, 302.7 |
| New disk history | 52.55 | 43.67 | 281.95 | 275.8, 288.1 |
| New parent walk | 68.02 | 59.87 | 260.00 | 260.0 |

Full backup peak RSS fell 29.7% on average. Disk-history peak RSS fell
10.4%. The wall time reductions were 7.3% and 5.9% respectively. Both
new full runs used less memory than either previous run. Elapsed times
overlapped, so treat the speed gains as provisional. All five full trees
matched and each added 83,185,682 packed bytes. All five incrementals
matched and each added 18,278,753 packed bytes. All five passed the
all-file oracle, sample restore and encrypted pack check. The parent
and its event cursor came from the previous binary.

This test uses real snapshots and many unique tiny files. It does not
measure a 10-million-file peak or a live cloud upload. The 3 GiB Go
memory target in the larger run, cache eviction, file sizes and the
repository index prevent a reliable linear memory extrapolation.

### Why scattered edits cost more

[A repeat of the 18 states](https://github.com/sclsj/restic/actions/runs/50974966718/job/157369147991)
again found a crossover. With 100 edits in one directory, precise events
and summaries took 41 ms versus 237 ms for the parent walk. With the same
number of edits across 100 directories the times were 498 and 212 ms.

The event check resolves symlinks for each apparently clean sibling.
To isolate that cost, an additional probe ran 10,000 checks with one
dirty file per leaf, once through a normal path and once through a
symlinked ancestor. The experimental version resolved each leaf directory
once and appended the known regular filename. Both versions checked
both path spellings and agreed on every decision.

| Path | Per file, ms | Per parent, ms |
| --- | ---: | ---: |
| Direct | 268 | 74 |
| Symlinked ancestor | 310 | 58 |

These are isolated lookup times. The experiment never authorizes a real
backup skip. The synthetic tree is stable, every leaf is a regular file
and all names remain on one volume. A production implementation would
need to bind the resolved parent to the actual immutable snapshot and
directory, retain both logical and resolved invalidations, and reject
ambiguous paths. In particular a live ancestor can change after the
snapshot was taken. Keep the existing per-file checks until those cases
are covered. The next useful test would compare mounted snapshots under
parent replacement, link retargeting, inaccessible live paths and mount
changes, with a forced reread as the correctness reference.

## Measured short and long intervals

The `Measured APFS incremental profiles` workflow adds two representative
cases alongside the stress tests. The short observation compares two
immutable Data snapshots 77 seconds apart. The longer observation compares
the second snapshot with a live tree about ten days later. The latter is
approximate. The source was active and some metadata was inaccessible.
Unpaired branches were withheld from the change counts. Neither observation
supplies a certified stream of changes or a trace of bytes actually written.

| Input | Short | Long |
| --- | ---: | ---: |
| Selected regular paths at the newer endpoint | 9,065,282 | 9,268,755 |
| Added | 52 | 232,340 |
| Replaced inode | 56 | 52,281 |
| Grew / shrank | 60 / 3 | 821 / 127 |
| Same size with different mtime | 82 | 4,933 |
| Only ctime differed among the checked fields | 1 | 50,958 |
| Removed | 2 | 27,517 |
| Directories added / removed | 14 / 4 | 56,639 / 1,825 |
| Parents with current candidates | 142 | 84,669 |
| Grandparents of candidates | 76 | 23,656 |
| Candidates in all-changed parents | 95 | 305,845 |
| Candidates in newly created parents | 34 | 207,559 |
| Clean siblings in candidate parents | 176,647 | 343,996 |
| Regular paths exposed including ancestors | 177,316 | 697,003 |
| Unchanged multiply linked paths exposed | 49,255 | 50,126 |
| Directories visited, including the root | 254 | 105,692 |
| Total entries reached with precise marks | 204,876 | 890,840 |

### Fixture design

The two TSV files under `packaging/macos/profiles` contain aggregate
counts. The optional reducer `aggregate.py` reads the anonymous directory
table from the handoff and omits directories without comparable endpoints
due to read errors. It propagates activity to ancestors, then groups
identical shapes at each depth. Directory IDs and relationships are
discarded. No original names, event identifiers, timestamps, file contents
or cloud access are needed to run the tests.

The slot column denotes a removed directory (0), a new directory without
or with direct candidates (1 or 2), or a persistent directory without or
with direct candidates (3 or 4). The next five columns are the required
numbers of active children of those respective types. The driver assigns
synthetic names to matching slots at each depth with a fixed shuffle. This
preserves the joint distribution of active depth, fanout, operations and
sibling counts but changes the particular ancestry of individual branches.

Each clean child subtree outside the active region is represented by one
directory with a single clean file. That gives 204,184 current regular
files for short and 745,122 for long. The active paths are at full scale.
The unaffected background is much smaller. A parent walk, recursive
invalidation, cold summary construction or forced reread here is cheaper
than on the full volume. Do not extrapolate those times or choose a backup
strategy from the reduced tree's change percentage. The other nine- and
ten-million-file workloads remain separate scale controls.

Most data is deterministic 32-byte content. Nonregular entries use
synthetic symlinks. Inode changes are modeled as atomic replacements,
growth as extension, and ctime changes as a mix of chmod and same-length
writes restoring mtime. These are possible causes of the metadata
observations. The endpoint scan cannot identify the original operations.

The short case includes four same-size changes in a depth-nine directory
with 146,113 regular paths and 49,252 unchanged multiply linked paths.
It runs once with the remaining edits alone and again with all edits
against the same parent. A separate matched fixture replaces hard links
with independent files holding identical bytes. Groups are synthetic
pairs with a final triple if needed. The long case includes 6,869 changes
and 47,686 unchanged multiply linked paths among 151,264 files in the
widest directory. It puts 2,986 additional linked names among the new
files there. The observation did not identify their original link groups.

### Comparisons and checks

Each fixture creates an initial encrypted repository, then a quiet pass.
Every strategy gets an APFS copy-on-write fork of that same parent and
cache. A new process runs each sample. Walk uses ordinary parent metadata,
precise supplies file-level marks, summaries adds tree and reference
caches, and coarse recursively marks the direct parents of file changes.
The test supplies shallow marks for the active directories. No event
capture or actual replay latency is included. The long case rotates
the order of the first passes. Each warm pass uses the new parent and
zero subsequent edits, in reverse strategy order.

All first-pass roots must match a forced content reread. That reference
also verifies source names, contents, permissions, modification times,
link counts, hard-link inodes and symlink targets. All repositories are
checked for pack integrity. Warm passes must leave the tree unchanged
and add no data blobs. The driver checks actual metadata opens and file
starts against the precise model. Raw logs, JSON and tables are available
in the workflow artifacts. Wall time and CPU measure the archive call.
RSS is the process peak and includes setup. The forced process also
includes verification in its RSS. Event-index construction is timed
separately.

### Large-file and replay controls

[Growth and failure controls](https://github.com/sclsj/restic/actions/runs/50997038520/job/157440885989)
exercise the growth bins above 256 MiB separately from the tiny-file
topology test. The profiles preserve the counts, combined old and new
lengths and maximum final length within each bin. The individual splits,
payloads and placement of writes are synthetic. The short case uses two
dense files. The long case uses six files up to 1 GiB and four above
1 GiB with sparse gaps and deterministic data stripes to bound runner
writes. These ten files span 40,349,802,718 logical bytes at the newer
endpoint. They represent the upper tail of growth, not all 64.13 GiB of
candidate data. Both variants fork the same original repository. The
second variant keeps the extension and also edits old bytes. Every stored
chunk is checked against its logical range and both forks get pack checks.

| Synthetic growth | Combined growth bytes | Archive s | Sent bytes |
| --- | ---: | ---: | ---: |
| Short, extend only | 51,824 | 3.55 | 2,473,903 |
| Short, also edit old bytes | 51,824 | 4.17 | 6,863,683 |
| Long, extend only | 813,456,562 | 1.06 | 140,068,383 |
| Long, also edit old bytes | 813,456,562 | 0.99 | 170,937,121 |

All four subsequent quiet passes started zero file reads. The differences
in sparse allocation and input contents make these timings unsuitable
for predicting cloud throughput. The short case also illustrates why a
small extension can still require processing much more data.

The separate Data-volume replay regression delivers synthetic records
through the production collector, grouping algorithm and resolver. With
1,040,000 records it grouped paths 11 times and retained 51,279 entries
before the final decision. A clean history selected disk replay. An empty
device-relative path followed by further valid delivery and HistoryDone
still forced a full scan. An expired deadline did the same. Neither
failure exposed any dirty entries or authorized daemon pruning. Collection
including generation took 1.95 to 2.25 s. The injected deadline excludes
the actual 15-second wait. No real event journal is read by this test.

### Results with the reduced background

[Run 50997038520](https://github.com/sclsj/restic/actions/runs/50997038520)
matched every incremental root to its independently checked reread. These
are individual measurements on three different hosted Macs. The unit of
comparison is a pair of modes **within** one fixture. Times are seconds.

| Fixture and mode | First wall | First CPU | Peak MiB | File starts | Quiet follow-up wall | Follow-up starts |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Short, walk | 15.64 | 13.19 | 553.0 | 254 | 12.41 | 0 |
| Short, precise | 19.89 | 20.23 | 614.9 | 49,509 | 14.63 | 49,259 |
| Short, summaries | 22.10 | 22.15 | 635.2 | 49,509 | 14.87 | 49,259 |
| Short, coarse | 25.47 | 34.49 | 677.7 | 202,488 | 14.11 | 49,259 |
| Short, single-link summaries | 20.80 | 17.69 | 574.1 | 254 | 2.01 | 0 |
| Long, walk | 135.89 | 147.53 | 690.0 | 341,460 | 79.84 | 0 |
| Long, precise | 117.17 | 129.82 | 882.7 | 391,586 | 52.50 | 53,112 |
| Long, summaries | 211.04 | 157.11 | 894.9 | 391,586 | 46.90 | 53,112 |
| Long, coarse | 193.67 | 202.51 | 845.1 | 744,491 | 49.91 | 53,112 |

Suppressing just the four wide-directory edits still led to 204,876 opens
and 49,509 starts on the linked tree. The single-link control went from
58,544 opens and 250 starts to 204,876 opens and 254 starts with those
edits. Hard links alone can prevent the clean-subtree shortcut. Any
optimization must account for changes through an alias outside the
directory, including an alias outside the selected source. A quiet pass
which rereads linked content can still save zero data blobs.

### Full-volume CLI protocol

The separate `Measured APFS volume CLI` workflow uses aggregate histograms
to populate the untouched background as well. One hosted Mac owns each
profile. A non-writing traversal checks path counts, histogram feasibility,
link quotas and byte sums before setup. A tiny disposable pilot then tests
the real CLI, APFS snapshots, daemon, disk history, full scan, comparison
of two snapshots, pack checks and streaming source oracle on this runner.
Pilot results are stored separately.

The active rows retain the measured joint distributions. Quiet rows are
synthesized from marginal file-width bins, file counts by depth, directory
counts, child fanouts, links and coarse exposure. The generator may move
shallow files to the nearest reachable depth or distribute excess child
directories among available parents. The longer observation has 17 missing
histogram rows, represented by empty directories. The artifact records
actual depth distributions. Unknown inode groupings use pairs or triples.
Symlinks represent other entries and all targets and names are synthetic.
No endpoint records or external credentials are required.

The size model preserves operation counts, aggregate growth by bin and
the upper tail of growing files. Within-bin lengths and edit positions
are synthetic. Unchanged files above 64 GiB are capped and the residual
bytes spread across the upper bin. Small files use dense content and a
mix of independent allocations and APFS clones. Large files use real holes
with data stripes. Some files can be entirely sparse under disk pressure.
Random content is bounded so that the local encrypted repository can fit.
These choices affect deduplication, CPU and bytes sent. Local backend bytes
are useful for comparing the strategies on one fixture, and cannot predict
a cloud upload volume.

The CLI creates a full backup and a quiet incremental to establish the
parent and both kinds of history. Each live trial has its own watcher
running before the parent boundary, so pruning one journal cannot change
another trial. The generator applies the measured changes once and paces
them to reduce event drops. The time intervals describe the input changes.
The simulation does not age the event database for ten days. Test rejected
history separately with the replay controls above.

Every first pass starts from the same repository and cache at the same
paths via mandatory APFS clonefile calls. A warm pass immediately follows
using the first pass as parent with no further mutations. The second round
rotates order. No filesystem cache purge is attempted. A first pass is not
a cold boot. A snapshot comparison alone previously took 79 minutes for
ten million small files. The driver forecasts remaining time before each
pair and assigns excess work to fresh jobs. Their baselines are rebuilt
from the same recipe. Compare tree IDs only within a single runner.

Every successful pass must publish against its specified parent with exact
regular-file and logical-byte totals. A warm pass must leave the root
unchanged and add zero data blobs. The streaming verifier compares the
first incremental tree to the quiescent source, including names, modes,
ownership, timestamps, link identities, lengths, symlink targets and
content hashes. It skips source I/O only for entire chunks independently
confirmed as holes, checking each against the correct zero hash. All other
roots must match that verified content-addressed root. Every working copy
passes `check --read-data` before deletion. A fallback cannot supply a
timing for an unavailable plan.

The build uses a counters-only Go overlay generated on the hosted Mac.
The CLI wall timer, process CPU and peak RSS include planning and startup.
Source counters cover snapshot opens, metadata paths, Lstat calls, archive
file starts, chunk input, clone verification and both sides of snapshot
comparison. They measure application requests, including cache hits at the
OS layer. Backend counts are local loads and saves after restic caching.
The verifier and pack checks run outside those timers. Artifacts contain
metrics and synthetic logs only.

The driver reserves 38 GiB of initial free space for metadata, repository,
cache, verification and unexpected growth. It checks actual volume free
space during generation and execution, requires at least 16 GiB before
each fork, and stops below 9 GiB. The disk log pairs free bytes with APFS
snapshot counts before and after each trial and after deleting the working
copy. It never credits file deletion as reclaimed space. Source free-space
deltas include metadata and any unrelated runner activity. The verifier's
per-path block sum counts aliases and shared clone blocks repeatedly.
Neither value alone measures the unique physical size of shared files.

The first generation attempts on both fixtures reached the 9 GiB guard
despite the block estimate. Generation now samples actual free space every
10,000 paths, varying the rate of independent dense writes, cloning and
sparse allocation for the background. It reserves extra space for edits
and leaves candidate growth sizes intact. The allocation log records the
difference between the estimated block charge and the observed change
on the volume. Different runners may therefore have different physical
payloads even when their logical byte totals match.
