# Silent writer integrity tests

Run only on disposable GitHub-hosted Macs through [event-silence.yml](../../../.github/workflows/event-silence.yml). The test creates APFS snapshots and synthetic data as root. No remote backup service or credentials are needed. The runner is discarded with the synthetic repository and retained test mounts.

## Evidence and interpretation

Each comparison starts with a real v4 journal and parent from the old writer at `17b0bfbd`. A second parent is certified before any mutations. Ordinary incremental and both bootstrap modes select the legacy parent explicitly. Certified disk history selects the matching newer parent. The harness checks parent equivalence, snapshot publication, the selected strategy, the immutable endpoint name and UUID, directory listings and restored bytes. It compares the forced restore against the mounted source and checks the synthetic repository with `check --read-data`.

The runner instruments only its own disposable checkout. It pins the comparison endpoint, records traversal and replay, and seeds an exclusion dependency through `RecheckParent`. This exercises dependency processing without pretending to test a real cloud provider. The controlled job supplies a successful replay containing only the closed-file and sibling events. The native job uses macOS device history. The enumeration job samples only synthetic process IDs. It intentionally omits a child in one pass to simulate partial visibility.

The comparison jobs report failure on a stale published tree even when restic exits successfully. Check the following evidence in each artifact's `probe.log`.

- `PUBLISHED` gives the actual mode, snapshot ID, tree ID and processed file count. A count alone cannot certify content.
- `RAW`, `EVENT` and `VISITED` distinguish new events, older overlap events, recursive invalidations and directories actually listed. A successful replay that lists every directory does not exercise silent subtree reuse.
- `IDENTITY` compares inode, size, mtime, ctime and content across both pinned endpoints. `ROOT EQUAL` compares published trees on the same endpoint. `DIFF` covers restored bytes and selected metadata, including hard-link groups and the synthetic extended attribute.
- `SQLITE` tests the committed row and database integrity on independent copies with and without the restored shared-memory file. A valid database can still be missing a transaction. Raw byte differences are counted even when SQLite recovers the correct rows.
- `CONTROL` challenges existing comparators with changed permissions and rewired hard links of equal size, content and link counts. Other metadata such as ctime may also change. `ORACLE` records their verdicts on actual incremental publications.
- `closed` replays from the same certified parent after releasing writers. The source remains the same frozen endpoint. This isolates additional invalidations available later. It does not repair any previously published snapshot.

## First hosted run

[Run 51079843087](https://github.com/sclsj/restic/actions/runs/51079843087) used the initial 15-file fixture on macOS 15 and 26. Both hosts produced the same differences.

| Strategy | Controlled event omissions | Native replay with recent setup |
| --- | --- | --- |
| Forced reread | Matched source | Matched source |
| Ordinary incremental | SQLite shared-memory bytes | SQLite shared-memory bytes |
| Strict metadata bootstrap | SQLite shared-memory bytes | SQLite shared-memory bytes |
| Historical bootstrap | SQLite shared-memory bytes | Matched forced reread |
| Certified FSEvents | Eight paths | Matched forced reread |

The eight paths were append, overwrite, restored mtime, both writable mappings, metadata, SQLite WAL and SQLite shared memory. The sibling, recheck and hard-link directories were visited. The native runs included fixture creation events and visited every directory. This test does not establish a production incidence rate or show that a particular backup is affected.

Both enumeration jobs missed the descriptorless mapping in the numeric writable descriptor set. Both missed a writer that started and exited between samples. Only one path for a hard-linked inode was reported, and the choice differed between hosts. A rename also invalidated the first sample's path.

## Policy implications

Keep FSEvents as the preferred fast path for eligible incrementals. Require a matching certified parent, selection and source volume. Retain periodic full reads and conservative fallbacks for invalid, incomplete or ambiguous history. Treat enumeration as a reason to reread matching objects and resolve every alias on the frozen endpoint. A quiet or partial sample cannot establish that a subtree is unchanged.

Suggested warning for a new backup, with bootstrap options omitted:

> macOS can delay reporting changes to open or memory-mapped files. A fast backup may save an older version. For a fresh backup that rereads file contents, use `--force --resume=false`. An earlier snapshot will stay as it was.

## Follow-up controls

[Run 51206377874](https://github.com/sclsj/restic/actions/runs/51206377874) adds a 16th file, a mapping first dirtied before creating the parent, then modified again after its descriptor was closed. It also exercises both existing oracles and SQLite transaction recovery. On macOS 15 the hot mapping and SQLite shared memory both changed bytes while inode, size, mtime and ctime matched. Ordinary and strict bootstrap restored stale bytes for both. The transaction was present in those restores. Even after 100 seconds the native replay included fixture creation events.

The `[settled]` workflow variant therefore requires an actual preflight replay showing no fixture invalidations at either the historical rewind or the current device boundary. It creates bounded batches of unrelated empty names on the runner to advance the device journal. It never omits a callback or replaces a parent cursor. Inspect the actual backup replay separately. If the supposedly quiet directory was listed, the silent-directory precondition failed.

## Verified real-replay reproduction

[Run 51217021363](https://github.com/sclsj/restic/actions/runs/51217021363) tested commit `df4ca1f7` on [macOS 15.8.3](https://github.com/sclsj/restic/actions/runs/51217021363/job/158197425504) and [macOS 26.7.3](https://github.com/sclsj/restic/actions/runs/51217021363/job/158197426007). Both jobs completed all comparisons and failed the integrity assertions. The earlier preflight timeout in run 51211556697 was a harness error. The corrected preflight runs after Go initialization.

Both hosts passed both quiet-window checks on the fourth attempt. No events were injected or removed. While writers remained open, the only fixture paths in certified replay were the closed file, the metadata change, the restored-timestamp file and the sibling beacon. Each mode used the same frozen endpoint within its job. Both hosts produced these results.

| Published backup | Paths different from forced restore | Committed SQLite row |
| --- | ---: | --- |
| Ordinary incremental | 2 | Present |
| Strict metadata bootstrap | 2 | Present |
| Historical bootstrap | 2 | Present |
| Certified disk history with open writers | 7 | Missing |
| Certified disk history after close and unmap | 0 | Present |

The two common differences were the previously dirtied mapping and SQLite shared memory. Both had changed bytes with identical inode, size, mtime and ctime. The seven differences also included append, overwrite, two other mappings and the SQLite WAL. Sibling and exclusion rechecks, the restored timestamp with a real event, permissions, xattrs and hard-link topology matched the reference in this run.

Both stored and regenerated shared-memory variants of the stale database returned an empty result with a successful SQLite integrity check. The forced restore contained the row. The repository data check succeeded in both jobs. Repository consistency and SQLite structural validity cannot establish that the source version was captured. After closing the writers, a new comparison using the original parent and same immutable endpoint matched the entire forced tree.

Both existing comparators detected these mixed failures. In the [isolated controls](https://github.com/sclsj/restic/actions/runs/51206377874), the blob comparator missed permission changes and rewired hard links. The logical comparator rejected both, but it reported directory timestamps in the link test. Keep a direct link-group comparison and independent xattr checks.

Opening every directory is insufficient for a byte-level verification option. Keep a forced content reread independent of metadata reuse. Preserve periodic full reads, fail closed on known coverage gaps, and describe a periodic sweep as a check of the new snapshot only. The tests do not measure prevalence on other macOS releases or establish any loss in existing backups.
