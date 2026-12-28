# Guarded native and replication comparisons on one APFS pair

28 December 2026. Research branch only. No release or Monterey runtime qualification.

## What the options mean

The guarded walk remains the default. The [experimental CLI](../cmd/restic/cmd_backup.go) can use either comparison alone or both together with `--use-fs-snapshot --one-file-system`. The combined form adds `--apfs-native-diff --apfs-replication-diff`. It still visits directories, checks file identity, generation and repository references, and handles metadata in the regular archiver. It does not use the [selective traversal experiment](apfs-replication-mutation-coverage.md).

The two sources are vetoes. A native inode hit, a replication hit on the current stream or a mapped owner, or a generation veto is sufficient to reread. An absent hit never certifies unchanged data. The comparison sources both depend on APFS and the same frozen data. Neither can establish what a snapshot failed to capture. No test demonstrates complete discovery across all operating system versions.

The [combined loader](../cmd/restic/replication_backup.go) uses the replication baseline with both mode bits included in the authenticated selection. It does not consult a second native cursor. Both comparisons receive the same old and current snapshot handles. A failed or missing comparison discards any partial result. Owner validation must also succeed. An unavailable baseline or failed comparison forces a read with a diagnostic, subject to current source validation. Invalid current sources abort. Existing strict native preconditions, resume and dry-run restrictions remain. No older mode shares the combined baseline. No repository format change is needed.

## Results

The [signal test](https://github.com/sclsj/restic/actions/runs/52258930455) built the CLI before adding a test-only synthetic ID constructor to the disposable checkout. On Linux and both Macs it exercised eight combinations of three signals against a deliberately inconsistent parent. After publication it reloaded each snapshot and its blobs. Seven combinations with at least one positive signal recovered the correct bytes. With every signal suppressed it read zero bytes and retained the stale parent. That last case is an intentional negative control, not a claim about a real kernel sequence. The suite also checks scope separation, cancellation, missing and partial comparisons and a missing owner index.

The [five-way test](https://github.com/sclsj/restic/actions/runs/52260993330) ran the existing synthetic seed 9127 on two disposable Apple silicon runners. Each applied 722 of 723 operations. Name exchange was unsupported. All five published tree IDs matched within each job without fallback. Each of the ten restores verified 1,539 descendants against frozen B, including bytes, hard-link relationships, symlink targets, xattrs, ACLs, flags, ownership, modes, birth time and mtime. All 71 historical witnesses changed, including 26 silent cases. These are overlapping sets. The verifier checks these names after restore. They do not enter selection. Atime and ctime restoration are outside the guarantee.

In separate fault-injection arms with generation evidence removed, the walk and the deliberately empty native signal each had 26 differences. The actual replication stream left zero. In the ordinary arms all strategies matched. This demonstrates a reason to add replication without establishing that native always supplies additional coverage over replication.

| Method | [macOS 15.8.3, 24H241](../packaging/macos/replication/combined-evidence/161614512993.txt) | [macOS 26.7.3, 25G342](../packaging/macos/replication/combined-evidence/161614513431.txt) |
|---|---:|---:|
| Guarded walk | 0.212 s | 0.293 s |
| Guarded native | 47.829 s | 41.137 s |
| Guarded replication | 37.750 s | 37.179 s |
| Guarded combined | 85.288 s | 77.961 s |
| Forced reread | 0.345 s | 0.465 s |

The [checker](../packaging/macos/replication/combined-check.py) sums each archive through publication, its applicable discovery and join costs, and the owner commit where applicable. It charges the combined mode both separately metered queries on the same frozen pair. These are component totals from a shared experiment, not independent CLI wall times. They exclude shared setup, repository copying and restore verification. B capture alone took 9.259 and 17.937 seconds. Combined CPU was 20.97 and 18.70 seconds, with 2.12 and 1.80 GB of process reads. Machine-wide driver traffic and cumulative process peak RSS are recorded separately. The streams cover the Data volume including background activity. These small synthetic timings do not predict the cost on a particular production volume.

The [real CLI checks](https://github.com/sclsj/restic/actions/runs/52261114444) seeded both flags together, confirmed that the next backup acquired both comparisons, verified a restore and hard links, then changed data and corrupted only the synthetic owner file. Both builds logged a forced reread, restored the updated bytes and hard links and passed `check --read-data`. Those recoveries are fallback results.

## Release decision

Keep this optional and experimental. It offers additional detection at a substantial cost. For a release candidate, require real same-pair tests on the exact target with authenticated recovery, cancellation and resumed backups, a compatibility policy for private APIs and measurements that justify the extra query. Monterey 12.6.7 (21G651) remains outside the replication allowlist. Leave that runtime work for the agreed final handoff. A separate case for skipping directories would require trustworthy negative evidence and a complete, durable, independently checked mapping. The [interrupted 24-generation comparison](https://github.com/sclsj/restic/actions/runs/52217721501) remains unresolved and was not retried here.

## Reproduction

All builds, mutations and tests ran on disposable GitHub-hosted runners. See the [signal workflow](../.github/workflows/apfs-guarded-signals.yml), [single-pair workflow](../.github/workflows/apfs-guarded-pair.yml) and [CLI recovery workflow](../.github/workflows/apfs-combined-cli.yml). The pair workflow pins fixture revision `7c7a0a6adc796738d3608e971a39f3c2ff2c8358`. The linked evidence files contain selected output lines only. The full logs and measurements are retained temporarily as Actions artifacts. No personal data or raw APFS stream was uploaded.
