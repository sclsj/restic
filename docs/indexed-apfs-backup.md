# Indexed APFS backup

Use `--apfs-indexed-replication` to select an independent incremental method on a supported Mac. It leaves the default backup method, repository format and restore command unchanged. This guide applies to the candidate in this fork. See [Stable 3 strategy and qualification notes](macos-stable-3.md).

## Check the source before choosing this method

| Requirement | Supported scope |
|---|---|
| System | ARM64 with cgo on 15.8.3 build 24H241, 26.7.3 build 25G342, or the [12.6.7 build 21G651 research pilot](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-indexed-monterey-lab.md#follow-up-with-a-monterey-origin-snapshot-chain) |
| Source | A single canonical directory below a dedicated APFS mount under `/Volumes` without nested mounts. For the separate system Data pilot see below |
| Snapshot service | macOS must be able to create and mount a fresh local snapshot of this volume and read its private replication stream |
| State | A trusted private cache outside the dedicated volume, with room for the current encrypted index, working database, replacement and normal repository caches |
| Selection | Ordinary patterns, resolved exclusion files, size limits, Time Machine xattrs, `--exclude-caches`, and simple basename markers with optional regular-file headers |

The build gate is exact. The Monterey pilot covers a synthetic Data subtree and requires the updated branch binary. Multiple roots and crossing nested volumes remain unsupported. Real cloud-provider placeholder transitions and unrestricted system-wide archives have not been qualified. Use the existing guarded method for production Data backups. This method requires its own parent handling. Do not combine it with FSEvents, native diff, guarded replication, snapshot diff, resumable WALs, dry runs, `--skip-if-unchanged`, atime collection or flags that relax identity or timestamp checks.

This method reads a **volume-wide** private APFS stream. It can consume payloads for unrelated and excluded files on that volume. It archives only selected paths from the frozen filesystem. Use this only with authority to process the entire volume, even when the selection is tiny. The stream is neither uploaded nor used as file content. No replica volume or second replication pass is needed.

## Invocation

Example for a disposable source with the repository and cache on a separate device. Use the same cache path, host identity, source spelling and selection on subsequent runs.

```sh
restic --repo /path/to/repository --cache-dir /path/to/private-cache backup \
  --use-fs-snapshot --one-file-system --resume=false \
  --apfs-snapshot-volume /Volumes/DeltaLabSource \
  --apfs-indexed-replication /Volumes/DeltaLabSource/src
```

The first invocation without a parent reads all selected content and constructs the mapping during that pass. An existing ordinary parent without a compatible mapping causes an explicit full rebuild. A successful selective backup publishes directly without running the forced verifier. Use `--force` for a fresh full seed. An ordinary forced backup outside this method can also become the selected parent and require a mapping rebuild. Keep credentials, repository storage and cache out of the selected source.

## System Data pilot

Keep the repository, credentials, backend, storage profile, host, compression, cache, selected path and exclusions unchanged. No repository conversion or remote rewrite is needed. Finish any ordinary resume with the original method first. For a **new** run on a qualified test build, make these changes to the backup arguments.

* Add `--apfs-indexed-replication` and use `--resume=false`. Omit `--require-resume`, `--resume-journal` and `--keep-apfs-snapshot-on-error`. The indexed mode never resumes a WAL mid-archive.
* Keep `--use-fs-snapshot --apfs-snapshot-volume /System/Volumes/Data --one-file-system --use-fsevents=false --apfs-snapshot-diff=false`. Leave native and guarded replication comparison off. Use `--no-scan --apfs-sparse=true --apfs-clone-dedupe=false`.
* Preserve the original archive spelling. For a Data-root backup the single target is `/System/Volumes/Data`. Never add `/Users` as a second target. A subtree under `/Users` or `/private` can also be selected by itself, subject to matching physical and logical identities. Avoid symlink spellings such as `/var` or `/tmp`.
* Use static path exclusions for nested mounts and the full cache base. An absolute pattern under `/Users` alone does not exclude its Data-root spelling. For example, with a cache under `/Users/example/.cache/restic-state`, retain both `--exclude '/Users/example/.cache/restic-*'` and `--exclude '/System/Volumes/Data/Users/example/.cache/restic-*'`. Protect other work files, logs and any local repository separately. Inspect the live mounts before each backup. A translocated application can introduce a nested mount below the Data spelling of `/private/var/folders`. Close that application normally or explicitly exclude the translocation directory if it is outside the desired selection. Avoid broadly excluding application state. A typical Data-root selection also excludes `Volumes`, `home`, `private/var/run`, `private/var/vm` and temporary directories under that root. Keep the existing application and user exclusions too.
* Allow normal parent selection. A fixed historical `--parent` on every run can repeatedly invalidate the mapping. Expect a full read to establish the index when switching from an ordinary parent. Deduplication still applies to uploaded data. A failed run cannot continue from its last file.

The Data pilot checks `--exclude-cloud-files=true` against frozen Darwin flags. It does not contact a provider to discover placeholder state. Remote repository storage and cloud placeholders in the backup source are separate issues. See the [Data and firmlink evidence](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-indexed-data.md) before considering a larger trial.

## Read the result

* `indexed mode=seed` means a full initial read. `indexed mode=rebuild` means the method could not certify reuse and read the selection in full. The fallback message gives the reason.
* `indexed mode=selective` means the validated pair and mapping were used. This can still involve significant work when the volume changes heavily. Directory and file counters describe source traversal. Regular-file counts and bytes in the snapshot summary include inherited content.
* `--json` emits `apfs_indexed` diagnostic records with a `message` field alongside restic's summary. Treat a nonzero exit or a missing final summary as incomplete command confirmation. A snapshot can already exist if local state installation failed.
* `--quiet` suppresses ordinary informational output. Fallback warnings remain visible in text mode.

## Recovery

A normal run holds an exclusive local state lock. Wait for another owner to finish. After a crash, first inspect the repository snapshots. Follow normal restic procedures for stale repository locks only after confirming that the owning process has stopped. Rerun the same invocation. The CLI selects its parent again. It can reuse the previous committed mapping if that exact parent is still selected. A missing APFS endpoint, a mismatched or damaged mapping, a policy change, or an unsupported stream triggers full rebuilding when the current source is safe. Failure to verify the current source, aborts during archiving, and cache or repository failures can stop the command. Do not assume an interrupted publication was rolled back. Resume is at the level of the last published parent, without continuation of an in-flight archive.

The head and encrypted image are disposable local acceleration state. Keep the cache private. The temporary database is unlinked and the directory synced before it receives mapping bytes. This prevents a named plaintext database from remaining after a killed process. It does not encrypt working memory or promise forensic erasure. Repository encryption protects the retained index. A missing or unverifiable head never authorizes selective reuse.

## Cost and limitations

Every run still consumes the full incremental replication stream, authenticates and rewrites the mapping, verifies referenced repository data against the index and checks conservative watches. A quiet selection on a busy volume can be slow. Files with only a small resource fork can be checked by reading the fork directly. Changed, compressed, tracked or ambiguous files retain conservative handling. The image is capped at 8 GiB. Positive alias postings and stale watches can accumulate. A forced fresh seed removes obsolete history. If a post-publication image exceeds the limit, the backup can exist even though the command reports a cache installation error. Switch to the guarded method if the mapping cannot fit.

This method uses private APFS.framework interfaces. New operating system builds require explicit requalification. No speed advantage over the guarded methods is guaranteed. Verification details are recorded in the [qualification report](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-indexed-qualification.md).
