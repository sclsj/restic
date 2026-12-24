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
