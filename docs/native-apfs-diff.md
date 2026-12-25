# Native APFS comparison for incremental backups

The experimental `--apfs-native-diff` option asks APFS for changed object IDs between two local snapshots and checks them during a directory walk. An ID on the list forces a content read. Every selected directory is still visited. This preserves normal path selection and covers renames, deleted names, and aliases without resolving an inode to a single pathname. A native query scans the whole Data volume even if you select one folder. It can take minutes and may be slower than a normal walk.

## Usage

```sh
restic -r "$REPOSITORY" backup --use-fs-snapshot --one-file-system --apfs-native-diff /System/Volumes/Data
```

This example backs up the Data volume. Keep your normal exclusions, repository, host, target spelling and cache location. A directory within that volume is also supported. As with other snapshot backups, the command can create a local Time Machine snapshot even with `--dry-run`. Allow space for retained blocks.

The private read-only request is enabled only on Apple silicon builds with cgo and macOS build numbers 21G651, 24H241 and 25G342. Check the build with `sw_vers -buildVersion`. Other builds reject this option before creating a source snapshot. The flag requires strict file identity checks, `--use-fs-snapshot` and `--one-file-system`. It cannot be combined with FSEvents, bootstrap, `--apfs-snapshot-diff`, stdin, `--ignore-inode`, `--ignore-ctime` or `--with-atime`.

## How it works

The first run reads all selected files. A complete, published backup records the source snapshot name and UUID, repository snapshot ID, host, selection and volume identity in a separate encrypted local baseline. A complete unchanged run can refresh that binding under `--skip-if-unchanged`. Dry runs, resumed runs and incomplete backups do not advance it. The option has its own resume scope. The repository format is unchanged.

A subsequent run with a matching parent borrows the previous immutable view. Mounts that already belong to another backup are left in place. Both mounts, identities and transaction IDs are checked before and after pagination. The code rejects malformed entries, duplicate IDs, invalid order, incorrect continuation, failed pages and changes beyond the 4,096,000-object budget. The index stores 1,000 sorted IDs per page, with up to 31.25 MiB of ID payload plus bookkeeping. A blocking kernel call can delay cancellation. A partial result is never used.

If the old snapshot is unavailable, the baseline fails verification or the comparison fails, the backup requires a full read. Without a local cache every run requires a full read. Loss of the current source before publication is fatal. Holding an open mount descriptor helps resist unmounts but does not control Time Machine retention. See [checkpoint recovery](directory-checkpoints.md).

Normal text output identifies the path taken. Look for `apfs [native]: full directory walk` with the number of IDs and pages or `apfs [native]: full read required`. The native mode checks single-link regular files against strict parent metadata, the native set, the generation check described below and repository references. It rereads hard-linked files. It never skips a directory based on the absence of a native change record.

## File generation check

When an APFS snapshot backup would reuse an individual regular file based on its metadata, restic also compares the generation on the frozen source with the live generation. This check also applies to ordinary APFS parent walks, bootstrap, and files individually visited during an event-based scan. It uses only the current snapshot and live metadata. It reads no live file contents. Zero, disagreement, a missing identity, or an unavailable query causes restic to read the file from the frozen snapshot. The check cannot run inside a directory skipped wholesale by FSEvents or a completed checkpoint.

Writable mappings can change frozen bytes while inode, timestamps and both snapshots' stored generation counters stay the same. A live counter of zero can signal a writable mapping. An unmap after capture can instead advance the live value. Neither equal counters nor an empty driver response proves byte equality. The [Apple File System Reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=76) permits the 32-bit generation to wrap. [Apple's XNU code](https://github.com/apple-oss-distributions/xnu/blob/xnu-8020.140.41/bsd/kern/ubc_subr.c#L2022-L2066) explains why a notification may arrive at unmap.

For a fresh full content reread use `--force --resume=false` without bootstrap. Use application exports or quiesce writers when a consistent transaction across several files matters. A successful repository check cannot establish that every source change was captured.

## Validation

The [native compatibility tests](https://github.com/sclsj/restic/actions/runs/51351111646) exercised multi-page change lists, open mappings, hard links, xattrs, committed SQLite WAL transactions, restores using Stable 1 and the candidate, and repository checks. The [retention tests](https://github.com/sclsj/restic/actions/runs/51351106556) injected loss of the previous and active snapshots separately and verified the restored resume. These hosted tests used synthetic data on newer Macs. They do not establish end-to-end Monterey or live cloud behavior.

## Experimental exclusion lookup performance (December 25, 2026)

This branch changes only metadata-path exclusion lookup: it preserves the original live Lstat check and reuses a successful per-call no-follow frozen identity query instead of a redundant Lstat. No sample is carried across files, no subtree is skipped, and all missing/ambiguous lookup paths retain the existing resolver and Lstat. The archive generation guard is unchanged.

- Bulk diagnostic [51800758234](https://github.com/sclsj/restic/actions/runs/51800758234): 100,000 regular-file generation/device/inode results agreed on live and frozen views. Across 1,011 directories, bulk lookup was slower (live 560 ms versus direct 101 ms; frozen 617 versus 125 ms), so bulk alone is not an optimization for that shape. Guarded walk 6.698 s versus device events 4.596 s and forced 23.315 s; all matched on this fixture, but events failed the separate mutation fixture.
- Descriptor-relative diagnostic [51800961426](https://github.com/sclsj/restic/actions/runs/51800961426): all regular/symlink generation samples in the mutation fixture matched on both supported hosted OS versions; 49 live zeros retained. 100,000-file relative queries were 118.807 ms versus 120.178 ms absolute on live, 122.120 versus 157.876 ms frozen, excluding descriptor/lstat/path verification costs. No reuse decisions changed. Event replay still missed 51 mutation paths.
- The initial CLI benchmark compared full snapshot roots, incorrectly treating the changing ambient ancestors as selected data. Corrected [v1 51807331322](https://github.com/sclsj/restic/actions/runs/51807331322) and [v2 51807333244](https://github.com/sclsj/restic/actions/runs/51807333244) authenticate raw tree blobs by ID, compare the exact selected root node and recursively hashed subtree, audit ambient differences, and compare forced restore to an independently collected source manifest. Both passed 20,000-file narrow and wide workloads for two alternating candidate/baseline trials. Each forced manifest contained 20,201 or 20,001 entries with zero differences; source unchanged. Only ambient ancestor timestamps and derived subtree digests differed. The manifest intentionally does not assert symlink restore mtime, the separately known restore limitation; exact selected archive metadata still matches.

| Variant/shape | Baseline CLI wall (s), two trials | Candidate (s) | Forced (s) |
|---|---:|---:|---:|
| v1 narrow |14.86 / 12.76|18.75 / 6.97|27.98|
| v1 wide |17.46 / 11.31|16.24 / 13.39|4.62|
| v2 narrow |26.14 / 21.56|18.99 / 10.79|12.79|
| v2 wide |3.96 / 19.07|12.63 / 22.17|12.34|

The full CLI timings include snapshot acquisition and are noisy; no reliable end-to-end improvement is established. The isolated v2 lookup microbenchmark (four alternating rounds, 10,000 paths, same-volume synthetic mapping) reports median narrow 118.96 to 75.23 ms and wide 129.90 to 85.07 ms. This is approximately 37% and 35% less lookup time, respectively, not total backup time. Prefer the narrower v2 change for future validation; do not merge without verifying actual Monterey behavior and reproducing a benefit on realistic workloads, with strict mutation and metadata checks.

### Larger controlled validation

[Run 51808523395](https://github.com/sclsj/restic/actions/runs/51808523395) completed all three jobs. The exact baseline and v2 binaries were temporarily instrumented identically during CI; the source snapshot acquisition/mount and archive calls were timed separately. The CLI backed up 100,000 regular files, one changed, in narrow (100 files per directory) and wide (100,000 siblings) shapes. Two reversed-order incremental pairs used identical selected content and a pinned repository parent, with one forced control per shape. Selected node metadata and authenticated subtree ID were identical to forced every time. Independent forced restores found zero differences across 101,001 and 100,001 entries respectively; source manifests were unchanged. Ambient ancestor-only timestamp/subtree differences were separately recorded as expected. The comparisons used distinct snapshots of the unchanged source after the one mutation, not one shared mounted snapshot; snapshot acquisition therefore varies.

| Shape / trial | Baseline setup / archive s | V2 setup / archive s | Baseline / V2 peak RSS MB |
|---|---:|---:|---:|
| narrow 0 | 1.04 / 16.94 | 11.56 / 7.89 | 99.1 / 102.9 |
| narrow 1 | 17.90 / 6.48 | 8.03 / 6.73 | 101.8 / 102.4 |
| wide 0 | 24.22 / 8.81 | 3.88 / 17.39 | 375.7 / 381.5 |
| wide 1 | 14.20 / 10.72 | 13.94 / 10.22 | 385.1 / 378.4 |

Forced narrow setup/archive/RSS was 2.98 s / 13.45 s / 179.7 MB and wide was 16.12 s / 14.55 s / 370.2 MB. Total measured wall (baseline → candidate) was narrow 19.39 → 20.97 s, 25.70 → 16.14 s; wide 34.60 → 22.98 s, 26.43 → 25.52 s. The archive alone varied significantly on identical workloads. No reliable end-to-end speedup or memory reduction is established. The repeat isolated metadata-filter microbenchmark median was narrow 103.47 → 71.04 ms and wide 113.99 → 91.69 ms. This is a targeted improvement in path lookup work only; a whole-drive speed estimate from it would be misleading.

The separate two hosted macOS 15/26 jobs ran all 20 strategy modes, with existing 723-operation mutation workload and independent forced/restore checks. Guarded walk/native exactly matched forced, with zero byte/link mismatches across 1,539 restored entries. Raw device events still had 51 wrong file contents; events with writer detection missed five; the prior 17 restore metadata discrepancies remain on this pre-metadata-repair branch. Timed archive on macOS 26: walk 232.6 ms, forced 385.5 ms, raw event replay control 311.7 ms (incorrect); macOS 15: 260.9 ms, 391.9 ms, 172.8 ms (incorrect), excluding event acquisition. These are mutation-fixture timings, not the separate 100k CLI workload. The full CLI test did not claim a valid identical FSEvents cursor and therefore did not measure event-only there.

**Conclusion:** keep v2 as an isolated candidate, not an approved production speedup. Do not broaden the lookup shortcut or weaken generation, live identity, or full-tree-walk safety checks. Large changes in snapshot preparation and archive timing dominate the relatively small verified metadata lookup improvement. No claim of Monterey 12.6.7 correctness or performance and no change-proportional subtree proof has been established.
