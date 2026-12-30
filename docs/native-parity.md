# Indexed native APFS diff versus default restic

30 December 2026 · synthetic APFS volumes · GitHub-hosted ARM64 Macs

**Raw native ID selection is less accurate than default restic.** A real resource-fork change can leave the ordinary file bytes, size, inode, modification time and status-change time alone. APFS's private snapshot comparison can omit the owner ID. A previous full archive can contain the right mapping for every name and still fail to revisit that file. No signal was suppressed in these experiments.

The [earlier two-profile comparison](native-index-only.md) did not expose this. Both full profiles had zero baseline watches. The fast times from those runs describe raw selection on those workloads. Do not transfer them to a Mac with many extended attributes or hard links.

## Reproduction

The [two-transition stress run](https://github.com/sclsj/restic/actions/runs/52705658438) used [this revision](https://github.com/sclsj/restic/commit/f250140cca110bcf744ff21a1859dae9effa9480). The results agreed on [15.8.3, 24H241](https://github.com/sclsj/restic/actions/runs/52705658438/job/163115350728) and [26.7.3, 25G342](https://github.com/sclsj/restic/actions/runs/52705658438/job/163115350382).

* Start with a file containing ordinary bytes and a 128 KiB resource fork. Clone it. Change the copy's resource fork through its named fork path. One case truncates it to zero then expands it back to 128 KiB, leaving zeroes. Other cases use shared writable mappings and hard-link aliases. The [fixture](../packaging/macos/replication/indexed/pressure.py) checks frozen endpoints. It also exercises sparse files, SQLite, externally held writers, metadata, and split clones.
* At each transition swap 16 directory pairs, exchange 16 directories with paths outside the selection and swap 24 alias pairs. Half use atomic swaps, half use ordinary renames through a temporary name. Several descendant paths keep their spelling while the files they represent change.
* Compare a held native-only tree and a separate held tree that revisits entries with extended attributes or compression. Both use the same private APFS request, reverse index and frozen endpoints. Both are checked against a forced archive using the same parent. A stock-style walk in the fork lets us compare the exact same tree format. No replication records, expected file names or upstream results direct native selection.
* Independently build [unmodified upstream restic v0.20.0](https://github.com/restic/restic/tree/9c88ff768f10c192dc6a87619a65a16374080e33) on the runner. Archive relative target `src` from each read-only snapshot, set the previous upstream snapshot as parent, verify that it was used, restore with verification, and compare every regular file and resource fork to its frozen source. Upstream [refreshes the metadata](https://github.com/restic/restic/blob/9c88ff768f10c192dc6a87619a65a16374080e33/internal/archiver/archiver.go#L527-L539) even when reusing file contents.
* Only the forced-checked replication control advances the common fork baseline. Both native proposals remain unpublished. This avoids poisoning later comparisons. Published control restores receive the separate Mac metadata checks. Upstream's own snapshots form a continuous chain. Its restore comparison covers path presence, ordinary bytes and resource forks. It does not assert full Mac metadata parity between upstream and this fork.

### How to check a single miss

Search for `path=/src/rend-0` at phase B in either job. The normal file data matched. The old and raw resource forks both hashed to `59f410ae5e17962412e2aed4f815918f634932f2abf084f00bb638c4db017850`. The correct source and upstream restore both hashed to `fa43239bcee7b97ca62f007cc68487560a39e19f74f3dde7486db3f98df8e471`. The object was absent from native IDs, and the raw planner did not mark it. The watch list did.

| Stress transition, per OS | Raw path differences | With xattr and compression watches | Stock-style walk | Resource forks missed by raw and correctly restored by upstream |
|---|---:|---:|---:|---:|
| A to B | 44 | 8 | 8 | 36 |
| B to C | 32 | 8 | 8 | 24 |

Count one observation per path per transition. Hard links and repeated writes are included. These 60 observations represent 36 distinct paths, including alias names. For all 60, the raw fork hash was the previous value, the expected value differed, and the unmodified CLI restored the expected hash. The watched tree had no fork differences. There were no observed path swaps missed by native alone in the tested namespace operations.

### Why the stock-style count differs from a stock restore

The remaining eight differences at each transition were SQLite shared memory and seven unchanged names of hard-linked files whose bytes had changed through a mapping. Both the stock-style walk and the xattr-watched native proposal had the same eight differing paths. At B the upstream restore had 15 stale names, including both aliases in seven pairs. At C the upstream restore had only one stale name, `db-shm`. Recreating a hard link can propagate one archived alias's contents to the whole group. Counts of stale archived paths and stale restored paths are different measurements.

## Rechecking all hard-link aliases

The [follow-up run](https://github.com/sclsj/restic/actions/runs/52706776602) at [91ffc1f2](https://github.com/sclsj/restic/commit/91ffc1f2d8f82c8616ae34bee02f62649c1453cd) added all previously archived multiply linked regular files to the watch list. No hard-link name from the fixture entered the plan. It also ran upstream `restic dump` separately on each of 24 linked paths at each transition, after creating the archive. These checks explain the observed restore differences.

* In both [15](https://github.com/sclsj/restic/actions/runs/52706776602/job/163118996312) and [26](https://github.com/sclsj/restic/actions/runs/52706776602/job/163118996080), the upstream archive stored stale data under seven `right` aliases at B and C. Their renamed counterparts held current bytes. For example, B's `swapped/2` had the correct data in the archive, yet its restored bytes were stale. At C, `right/2` was stale in the archive but correct after restoration. The path-specific dumps separate the backup error from the restore behavior.
* With the expanded watches, the only difference versus forced in either step was `db-shm`, also stale in both upstream restores. The trial fails if this candidate misses any path that the fork's stock-style control got right. Raw native reproduced the same 44 and 32 differences. All 60 resource-fork discrepancies were again independently confirmed. This is a repeat, not 60 additional kinds of failure.
* The larger watch list had 258 and 269 keys, up from 41. Both Macs opened 385 and 386 entries instead of 1,444 and 1,445 for the stock-style control. They started 281 and 282 reads instead of 237 and 249. Both reused 32 directories. The held archive stage took 364/323 ms on 15 and 399/349 ms on 26, versus 279/218 ms and 344/232 ms for the stock-style walk. These small trials show **no speed advantage**. The held stage excludes discovery, index setup and publication, and the control includes publication. These figures do not estimate total backup speed.

## Additional chain checks

The [original six-transition trial](https://github.com/sclsj/restic/actions/runs/52705175246) did not supply completed evidence. It was cancelled after over 30 minutes to free hosted Mac slots for other work. The Actions service returned BlobNotFound for both cancelled jobs. A [second six-transition trial](https://github.com/sclsj/restic/actions/runs/52707709977) uses the expanded watches and releases the old mounts without deleting snapshots on the runner. Neither trial contributes to the counts above.

GitHub's web UI did retain partial output, even for the two cancelled jobs. [Selected lines with runner timestamps](native-parity-partial.txt) capture both versions of the experiment. The four logs each show four completed transitions, B through E, followed by the fifth comparison, F. No completed F or G was visible when these excerpts were taken. The native candidates were held throughout. The counts below are consistent across both builds and both runs.

| Transition | Raw differences | Watched differences | Stock-style differences | Unmodified upstream result |
|---|---:|---:|---:|---|
| B | 1 | 1 | 1 | Stale SQLite shared memory |
| C | 6 | 0 | 0 | All six changed forks restored correctly |
| D | 0 | 0 | 0 | No stale forks |
| E | 3 | 0 | 0 | All three changed forks restored correctly |
| F, partial | 1 | 1 | 1 | Unavailable |

At C and E all nine missing resource-fork updates have matching old and raw hashes and different matching expected and upstream restore hashes. The upstream chain still had stale SQLite shared memory from B through E. The fork comparisons use a verified baseline for each transition, so an old error in the upstream chain does not automatically recur in those comparisons.

In the cancelled run both logs ended just after the phase F shared-memory differences at line 340. In the revised run macOS 26 last showed the same comparison at line 343 at 08:08:10 UTC. On 15 the last visible line was 347 at 08:06:47 UTC, reporting publication of the **replication control** after the forced restore. This is a last observed message, not proof of which operation stopped or why. The fifth native-only comparison had already returned on both systems. The runs are inconclusive for six-transition continuity.

## Recommendation

Keep the raw version out of the supported choices. The observed loss is relevant even to users who accept ordinary restic's limitations. The best candidate from this experiment combines native IDs with an authenticated reverse index and mandatory revisits of extended attributes, compressed files and all hard-link aliases. This still leaves silent ordinary writes, including the observed shared-memory case. The watched variant has not been shown equivalent to stock in general. A single counterexample is enough to reject raw parity. Successful fixtures only establish the tested cases.

Before considering support, validate chains that advance the native candidate's own index, including safe handling of lost snapshots, incomplete mappings, interrupted publication, policy changes and volume boundaries. Ensure the archiver cannot accept two inconsistent aliases. Measure realistic watch density and hard-link fan-out with repeated end-to-end trials. The ARM64 Monterey 12.6.7 target is still untested here. No production code, backup settings or release branches were changed.

[Selected diagnostic lines](native-parity-evidence.txt) retain the build numbers, counts, example hashes, upstream summaries and individual hard-link dump checks from the four completed jobs. The jobs remain test-only. To inspect each experiment, open the linked commit's `.github/workflows/native-index-only.yml` and `packaging/macos/replication/native-only/` scripts. The checkout pins the upstream commit, the fork fixtures and the candidate. Use `DIFF`, `GAP`, `STOCK_FORK`, `DUMP`, `UPSTREAM` and `WATCHED_GAP` lines in the Actions logs. Green means the diagnostic and its checks completed, including withholding the two native candidates. It does not mean those candidates matched a forced reread.
