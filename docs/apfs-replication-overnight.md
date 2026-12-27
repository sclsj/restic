# Overnight APFS replication tests, 27–28 December 2026

This is a run index for the [selective traversal experiment](apfs-replication-shadow.md). The branch starts at [efdba931](https://github.com/sclsj/restic/commit/efdba931089194b52237996487f418cc6bbaab6b). All test sources, APFS snapshots, repositories and restores are synthetic and confined to disposable GitHub runners. Nothing here enables selective traversal in a released binary.

## Where to look in the morning

| Run | What to inspect |
|---|---|
| [Overnight comparisons and stress tests](https://github.com/sclsj/restic/actions/runs/52123117097) | The final report job writes a summary on GitHub and uploads summary.md and measurements.csv. It flags missing or rejected comparisons. The [Linux race job](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172357062) passed three shuffled passes through the APFS and archiver packages. |
| [Extended mutations and consecutive backups](https://github.com/sclsj/restic/actions/runs/52122891957) | Four independent macOS jobs. Check OBSERVED and EFFECT for each mutation family, then CHAIN, ROLLBACK_OK, RESTORE, DARWIN_METADATA_OK and CHAIN_OK. Look for the first differing generation or named path if verification fails. |
| [Historical controls on macOS 15](https://github.com/sclsj/restic/actions/runs/52122561625/job/161170584612) and [macOS 26](https://github.com/sclsj/restic/actions/runs/52122561625/job/161170584322) | Both controls passed. Each applied 722 of 723 operations, verified 71 previously stale files including 26 silent changes in each of four restores, and rejected the deliberately incomplete proposal. Name exchange was unsupported. The two separate extended-fixture jobs in that first run stopped on an overlong attribute name before creating the first snapshot. The second run uses a 120-byte key and retains the value-size boundaries. |

The [overnight matrix](../packaging/macos/replication/overnight.py) checks the two historical job IDs, revisions and outcomes before releasing the Mac comparisons. The [workflow](../.github/workflows/replication-overnight.yml) limits concurrent large jobs to three and other Mac jobs to two. The runs have no recurring schedule. Individual jobs retain their logs and measurements for 30 days. The composite action requests artifact upload even after a test failure. Runner loss or a hard job timeout can prevent that upload.

## Extended fixture results

[macOS 15](https://github.com/sclsj/restic/actions/runs/52122891957/job/161171655644) and [macOS 26](https://github.com/sclsj/restic/actions/runs/52122891957/job/161171655974) both passed three incremental transitions. All 12 combined restores matched the frozen source and the forced control, including independent checks of ACLs, flags, creation times and modification times. Each restore covered 491 descendants plus the root. The counts below are per build. A case is stat-silent when bytes or inspected attributes changed at a shared path without a change in its recorded stat fields or monitored ACL. A case can recur across transitions.

| Transition | Cases examined | Changed | Stat-silent | Same | Unsupported |
|---|---:|---:|---:|---:|---:|
| A to B | 81 | 79 | 5 | 1 | 1 |
| B to C | 81 | 51 | 11 | 29 | 1 |
| C to D | 81 | 10 | 0 | 70 | 1 |

Both builds rejected hole punching on the resource fork with errno 25. This operation remains unverified. The last transition includes closing mappings and was not assumed to have identical source metadata. See the retained [macOS 15 events](../packaging/macos/replication/coverage-15.log.txt) and [macOS 26 events](../packaging/macos/replication/coverage-26.log.txt) for exact outcomes.

## What each comparison establishes

* [Short](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172460902) and [long](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172460964) replay the full anonymous nine-million-file distributions on macOS 15. The previous selective experiment used macOS 26. [Short warm](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172460934) and [long warm](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172460956) test a quiet incremental on macOS 26 after applying the initial changes. Each job creates its own endpoints, so compare methods within a job first.
* [Ten million files](https://github.com/sclsj/restic/actions/runs/52123117097/job/161172460959) applies one million changes split between concentrated and distributed edits. The extra stress jobs exercise 2 TiB sparse data, file growth, multi-process writers, change locality, aliases, exclusion removal, resource forks and six additional random seeds on each Mac version. The restart and CLI jobs exercise guarded replication recovery separately.
* The four-way jobs compare a forced reread, guarded walk, indexed selection and a broader selection that also revisits neighboring entries. The optimized trees must match the independent reference before publication. The reported candidate time omits the cost of that mandatory reference. At large scale, published tree comparison is the check. Only jobs with restore evidence independently compare the restored source, links and metadata.
* The [24-generation experiment](../packaging/macos/replication/generations.py) seeds once and reopens the index after each accepted backup. Four cycles mix split clones, hard links, moved directories, held descriptors, detached data and resource-fork writes, SQLite WAL updates, sparse changes, replacements and quiet snapshots. Each transition verifies rollback of an uncommitted index-parent change and requires two restores. Transaction rollback is a controlled test. It does not simulate a power failure.
* The [extended fixture](../packaging/macos/replication/coverage.py) records observed frozen changes separately from unsupported operations and operations with no visible effect. A successful job cannot prove completeness of private APFS behavior or verify Monterey 12.6.7.

If a job fails, retain result.log and compare the first failed assertion with the per-phase control. A red setup job supplies no correctness result. An explicit rejection or fallback supplies no speedup result. Rerun only the affected jobs after checking for active runs.
