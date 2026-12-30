# Indexed APFS qualification on 30 December 2026

## Decision

The fork's research branch supports `--apfs-indexed-replication` as an independent, opt-in third incremental strategy **within the [operator guide's scope](indexed-apfs-backup.md)**. This is a scoped release candidate for integration with Stable 2. It is not in main or a stable release. The default guarded walk, guarded native comparison and WAL behavior are unchanged. The private macOS API carries no public compatibility promise from Apple.

The qualified implementation is [f24c62e7](https://github.com/sclsj/restic/commit/f24c62e7e0bcad634b38a5400197ba06df5370d0). Scope is ARM64 with cgo on macOS 15.8.3 (24H241) and 26.7.3 (25G342), one canonical directory on a dedicated APFS mount under `/Volumes`, and the listed options. Monterey 12.6.7, system Data sources, firmlinks and interrupted traversal continuation are outside this decision. In particular, this candidate is not ready for the requested Monterey production deployment. No native machine or personal data was used.

## Evidence

The [qualification run](https://github.com/sclsj/restic/actions/runs/52714700897) passed all 13 jobs. Three package jobs covered Linux and both Macs. Ten fresh-process jobs tested real APFS snapshots. [Guarded signal regression](https://github.com/sclsj/restic/actions/runs/52714700951) passed on all three systems and the [independent Linux damage suite](https://github.com/sclsj/restic/actions/runs/52714700925/job/163145281435) passed. macOS FUSE integration is excluded. Every synthetic APFS job used a new hosted volume. The runner built the unmodified candidate before creating a second instrumented executable for controls, abrupt exits and pinned forced reads.

| Scenario | macOS 15 job | macOS 26 job | Pairs per build |
|---|---|---|---:|
| Mutations and closed writers | [15](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281550) | [26](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145282296) | 3 |
| Recovery and publication | [15](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281524) | [26](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281453) | 5 |
| Lost snapshots and replay | [15](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145282070) | [26](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281623) | 5 |
| Dynamic selection | [15](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281889) | [26](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281569) | 4 |
| Scattered forks | [15](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281559) | [26](https://github.com/sclsj/restic/actions/runs/52714700897/job/163145281652) | 4 |

For **42 published comparisons and 84 verified restores**, the driver compared the actual candidate and forced tree IDs, checked the stored file and byte totals, restored each snapshot by ID with verification, then compared the restored selection to the exact read-only source. The source checks cover bytes, reciprocal hard-link group membership, symlink targets, types, modes, ownership, ACLs, flags, xattrs, creation times and modification times to nanosecond precision. A final repository data check is required. The forced comparison runs after the candidate and never supplies its change list. The fixture's independent selection check covers the exercised rules. It is not a complete implementation of every restic filter.

The [receipt audit](https://github.com/sclsj/restic/actions/runs/52717549657/job/163154883866) verified the matrix and source revision, counts, publication IDs, paired tree and endpoint receipts, mode sequences, explicit fallback counts and repository check results. See the [retained receipt list](apfs-indexed-qualification-receipts.txt). There were 10 seeds, **16 ordinary successful selective runs**, two selective listing controls, two interrupted publications and 12 rebuilds. No seed, control, interruption or fallback contributes to the 16. Repeated controls use the same source UUID.

* Each [pinned mutation fixture](https://github.com/sclsj/restic/blob/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles/mutations.py) applied 722 of 723 operations. The legacy exchange call returned error 45. The corpus includes randomized operations, mmap with closed descriptors, sparse writes and punching, truncate/regrow, SQLite WAL and SHM, clones, aliases, directory changes and metadata. On each Mac, 26 files changed content with the same inode, size, mtime and ctime. The candidate selected and restored the correct result both with writers open and after closure. Writer observations from the fixture are not given to the selector. This run counted metadata-equal changes, not omissions from native diff. The [earlier comparison](apfs-indexed-standalone.md) separately measured the historical 71-case set.
* For each build, an abrupt process exit before archiving preserved the previous parent. A second exit between durable image replacement and head replacement left one valid published backup. The driver independently verified that snapshot before moving on. Mismatched local state then triggered a rebuild. An appended image trailer triggered another. Lock contention was rejected and no named plaintext working database remained after either exit.
* Removing the exact prior synthetic APFS snapshot forced rebuilding. The next selective command succeeded. Replaying an older, correctly encrypted head and image was rejected because the selected parent had advanced. Removing the head forced a third rebuild. The last fallback and summary were checked in JSON mode.
* A rejected marker was written through an out-of-tree alias. A second marker was shorter than its required signature. Cache tags, size eligibility, file and directory Time Machine exclusions and the resolved exclusion file all changed. The policy change required an explicit rebuild.
* The quiet fork case visited one selected source directory versus 129 for the same-pair listing control. It still read 128 fork values. Changed forks, ordinary data changes and a moved directory required five directories. The [earlier counterbalanced study](apfs-indexed-cli.md) measured a 24% and 15% median command-time reduction against the listing control on wider directories. Those timings predate this candidate. No speed ranking against the guarded strategies is inferred.

## Integration

[Download the review bundle](https://github.com/sclsj/restic/actions/runs/52717549657/artifacts/18226043258) or recreate the source and test patch from the two immutable Git objects with the following command.

```sh
git diff --binary --full-index 93aaf3088e1984797d4bf9e8ee6331d33bd308b5 f24c62e7e0bcad634b38a5400197ba06df5370d0 -- cmd internal go.mod go.sum > indexed-apfs.patch
```

The hosted patch SHA-256 is `57a186b93ce331b60ddf2db21b3f9dc38ec791d2cd5e453327b0f6954aba2a22`. The patch covers the fork's code and tests, including the earlier additive replication mode and its dependencies. It excludes research workflows, profiles, documentation and evidence. Carry the [operator guide](indexed-apfs-backup.md) separately when integrating. The [packaging workflow](https://github.com/sclsj/restic/actions/runs/52717549657) checked that the applied code and tests were identical to the qualified candidate and ran builds and package tests on clean disposable Stable 2 checkouts. No branch or release was updated by those checkouts.

For a future revision, use the [CLI matrix](../.github/workflows/apfs-indexed-cli.yml) with `[qualify] [cli-only]` on a matching push. Update the three immutable run IDs and candidate SHA in the [verification workflow](../.github/workflows/apfs-indexed-qualification.yml) only after the required suites complete. Older artifact IDs cannot qualify a new source revision. If artifacts expire, rerun the suites to produce fresh evidence. Do not widen the build gate based only on successful compilation.

## Remaining engineering work

The private producer is trusted for supported records and frozen endpoints. The implementation checks framing, length, CRC, identity, ordered inventory, catalog shapes, alias postings, ownership, changed repository trees and watch obligations. No mandatory second content pass is performed. Unsupported preflight evidence causes a logged full rebuild when safe. An invalid current source or ambiguous error after archive startup stops the command. Unexpected observed mismatches must block promotion of the affected case.

This scope does not establish a performance win at nine million files. Prior [large profile results](apfs-indexed-bounds-and-ranges.md) used a different benchmark publication path. Every current invocation can still process unrelated volume activity and copy the complete index. A follow-up should measure cold repository summaries, long-term posting growth, and the whole command on the full profiles. The required native Monterey handoff remains deferred.
