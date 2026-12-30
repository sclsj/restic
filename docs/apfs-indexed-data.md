# Indexed replication on the macOS system Data volume

This is a hosted compatibility pilot on the research branch. The [invocation guide](indexed-apfs-backup.md#system-data-pilot) covers the switch from an ordinary backup. There is no change to the repository format. No production backups, third-party storage, credentials, File Provider accounts or Monterey machines participated.

## Why the dedicated-volume checks needed changes

1. The original CLI rejected Data, a same-volume cache and cloud filtering. The snapshot reader already maps Data and known firmlinks into a pinned view. The CLI now accepts the exact Data mount or a single canonical subtree, including verified paths under `/Users` and `/private`. It preserves the requested spelling in the archive and policy binding. Symlink shortcuts, ambiguous spelling, cross-volume roots and multiple targets are outside this scope.
2. In the [initial root and Users pilot](https://github.com/sclsj/restic/actions/runs/52722250315), the Data mount, its parent and a directory under `/private/tmp` shared a device number. Python's parent-device mount heuristic was false. The harness checks the diskutil UUID, mount point and exact APFS device in the mount table. The candidate checks the live mount inventory, filesystem IDs, canonical directory names, identities at both spellings, and the pinned snapshot's backing mount, UUID and device.
3. The live Data mount exposed inode `0x0fffffff00000002`. The standalone frozen root was inode 2. That live value is an observation on the test builds, not a documented file-ID conversion. Only the exact validated Data mount root can use this exception. Child inodes are never masked or shifted. Snapshot inode 2 is the value of `ROOT_DIR_INO_NUM` in Apple's [File System Reference, p. 96](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=96).
4. A real Users incremental fell back on catalog set record kind 10 with an 8-byte key and 32-byte value. Apple's [directory statistics format, pp. 80–84](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=81) identifies this as accounting data. The indexed decoder requires that precise shape for sets and a bare key for deletion. Both receipt projections keep the key ID. A nonzero chained parent is also invalidated. Counts and sizes never establish unchanged contents. Invalid lengths, unrecognized shapes and missing receipts still prevent selective publication.
5. Static exclusions are evaluated in the selected archive namespace. The CLI projects live mounts and the same-volume cache into that namespace and rejects unexcluded boundaries. A case or normalization ambiguity cannot authorize a skip. The live root and same-volume cache IDs are bound into the local head scope and rechecked with the frozen directories. The cache must remain private. The lock and encrypted index installation checks remain active. Dynamic exclusions inspect frozen no-follow metadata. A lookup error prevents publication.

## What the fixtures check

The [CLI workflow](../.github/workflows/apfs-indexed-cli.yml) runs a clean candidate, then a separately instrumented forced reader pinned to the exact same APFS snapshot UUID. Both publish to synthetic local repositories. The harness checks the published root trees and summary totals and independently restores each snapshot. It compares the synthetic selection, bytes, symlink targets where present, hard-link groups, modes, ownership, flags, ACLs, birth and modification times and xattrs. It removes only successful job-owned restore outputs. A missing terminal marker fails the job.

The Data-root fixture uses anchored patterns that admit one exact child at each ancestor leading to a random synthetic directory under Users/Shared. It verifies that no other names appear on this chain in either restore. This tests the actual system Data mount and snapshot path without archiving the runner's unrelated contents. The volume-wide stream is decoded incrementally and never uploaded. The verifier checks synthetic descendants independently. Ancestor metadata agreement comes from comparing published trees.

The fixture exercises a shared mapping after closing its descriptor. Changes through the opposite spelling include a separate hard-link alias, replacement, resource-fork changes, directory movement, marker removal and Time Machine xattr changes. The same-volume cache sits beside a selected sibling. Removing the Data-root spelling of the cache exclusion or mounting a real read-only snapshot inside the selected directory must fail before another publication. The warm run must reuse a directory. A rebuild never satisfies a selective assertion.

## Hosted results

Use the [Data and Users run](https://github.com/sclsj/restic/actions/runs/52724085243) at `48246db1` and the [transition and private run](https://github.com/sclsj/restic/actions/runs/52751276272) at `71603980`. The latter changes only the test driver to write through a hard link under the excluded cache pattern. Both runs use the same candidate code. The first also runs the APFS, archiver and CLI package suites on Linux and both Mac builds. All Mac jobs use ARM64 and a disposable local repository. The storage profiles select settings for Box and OneDriveB without contacting either service.

The first column of times covers the seed or explicit migration rebuild. The next three observations in each cell are the first change, second change and quiet endpoint. Seconds cover the entire indexed CLI invocation including acquiring a new snapshot and closing the repository. They exclude fixture delays, the separate forced control and restores. MB means decimal bytes consumed from the private replication interface, including changes outside the selection. The log separates planning, archiving and state installation. This is a correctness workload of only a few KiB, with no controlled timing comparison against the other methods.

| Job | macOS build | Initial seconds | Selective seconds | Stream MB | Reused directories |
|---|---|---|---|---|---|
| [data-root](https://github.com/sclsj/restic/actions/runs/52724085243/job/163176847963) | 24H241 | seed 18.47 | 74.94 / 72.05 / 59.52 | 180.1 / 362.1 / 398.1 | 2 / 3 / 4 |
| [data-users](https://github.com/sclsj/restic/actions/runs/52724085243/job/163176847478) | 24H241 | seed 16.94 | 52.69 / 55.21 / 55.20 | 155.1 / 293.9 / 180.7 | 2 / 3 / 4 |
| [data-root](https://github.com/sclsj/restic/actions/runs/52724085243/job/163176847815) | 25G342 | seed 6.64 | 56.61 / 47.12 / 46.33 | 108.0 / 248.7 / 187.2 | 2 / 3 / 4 |
| [data-users](https://github.com/sclsj/restic/actions/runs/52724085243/job/163176847890) | 25G342 | seed 9.10 | 61.21 / 50.13 / 45.39 | 109.9 / 257.9 / 178.7 | 2 / 3 / 4 |
| [data-transition](https://github.com/sclsj/restic/actions/runs/52751276272/job/163268579874) | 24H241 | rebuild 21.19 | 68.38 / 62.51 / 48.24 | 294.4 / 399.3 / 244.5 | 3 / 3 / 5 |
| [data-transition](https://github.com/sclsj/restic/actions/runs/52751276272/job/163268579830) | 25G342 | rebuild 6.41 | 75.63 / 60.58 / 55.55 | 133.2 / 302.9 / 321.6 | 3 / 3 / 5 |
| [data-private](https://github.com/sclsj/restic/actions/runs/52751276272/job/163268579367) | 24H241 | seed 15.48 | 75.13 / 43.36 / 64.43 | 162.3 / 285.6 / 273.7 | 3 / 3 / 5 |
| [data-private](https://github.com/sclsj/restic/actions/runs/52751276272/job/163268579890) | 25G342 | seed 15.66 | 79.32 / 43.61 / 55.84 | 122.8 / 285.4 / 205.8 | 3 / 3 / 5 |

All eight jobs finished. The 32 paired publications include six seeds, two deliberate full rebuilds and 24 selective increments. All 64 restores matched their frozen selections. There were 12 expected refusals before publication. Both transition jobs first created a normal resumable backup. They kept that parent intact, detected the absent indexed head and rebuilt once, then made three selective backups. The changed selection in the excluded-alias test was visible through the included name. No expected change list was passed to the planner.

The dominant cost on this tiny source was outside the actual archive creation. Even the quiet Data-root selections consumed 398.1 and 187.2 MB of changes. Background activity, earlier verification and local repository/cache writes all share the volume. These measurements do not predict throughput for a multi-terabyte archive, remote backend or a typical day of user activity. Full Data backups can encounter inaccessible objects, extra mounts, new stream formats and much larger payloads. The build gate, strict refusal paths and explicit full rebuilds remain necessary. No provider placeholder transitions, live cloud backends or arbitrary firmlink pairs were validated.

To reproduce on this research branch, use the CLI workflow's `[data-pair]` selector for root and Users and `[transition]` for migration and private. These are push selectors for GitHub-hosted synthetic jobs. The newer driver also includes the excluded-alias case on fresh root and Users runs. Read the job's `MOUNT`, `REFUSED`, `indexed delta`, `indexed mode`, `ELAPSED`, `VERIFIED` and `COMPLETE` records. A successful restore after fallback does not qualify as a selective measurement.

## What the older runner failures established

The GitHub job annotations for the earlier runs report lost communication. The Chrome 118 log recovery helper retrieved partial output after the step archives were unavailable. These are observations of progress, with no assertion about the blocking operation.

| Run and attempt | Last available evidence |
|---|---|
| [macOS 15 continuity](https://github.com/sclsj/restic/actions/runs/52515968127/job/162473799831), attempt 1 | Partial web output through H planning |
| [macOS 26 continuity](https://github.com/sclsj/restic/actions/runs/52515968127/job/162473799927), attempt 1 | Partial web output through H independent commit and forced archive measurements |
| [macOS 15 checkpoints](https://github.com/sclsj/restic/actions/runs/52531125873/job/162524584553), attempt 1 | Last archived acknowledgement G at 2026-12-29 13:35:44 UTC. No later acknowledgement in the recovered J step. |
| [macOS 26 checkpoints](https://github.com/sclsj/restic/actions/runs/52531125873/job/162524584135), attempt 1 | Last archived acknowledgement J at 2026-12-29 13:37:52 UTC. No later acknowledgement in the recovered M step. |

These four interrupted jobs contribute no completed-run results. The revised continuity harness deletes each job-owned restore directory immediately after the verifier succeeds, records release markers and free space, and retains the existing checkpoint artifacts. This tests a proposed mitigation. It cannot determine why the earlier runners disappeared.

The [macOS 15 mitigation run](https://github.com/sclsj/restic/actions/runs/52723291408/job/163174192643) archived checkpoint M at 2026-12-30 09:47:52 UTC (12 transitions, four methods per transition). The recovered step 23 output ended with snapshot XID 9270, a 09:48:54 snapshot date and 41,363,972 KiB free. GitHub reported lost communication and ended the job at 10:33:52 UTC. There is no S acknowledgement. Immediate cleanup did not eliminate the interruption. This was a separate, longer dedicated-volume harness.
