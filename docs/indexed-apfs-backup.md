# Indexed APFS backup

Use `--apfs-indexed-replication` to select an independent incremental method on a supported Mac. It leaves the default backup method, repository format and restore command unchanged. This guide applies to the candidate in this fork. Inclusion in an upstream or stable release is a separate decision.

## Check the source before choosing this method

| Requirement | Supported scope |
|---|---|
| System | ARM64 macOS 15.8.3 build 24H241 or 26.7.3 build 25G342, cgo enabled |
| Source | One absolute canonical directory below a dedicated, locally mounted APFS volume under `/Volumes` with no nested mounts |
| Snapshot service | macOS must be able to create and mount a fresh local snapshot of this volume and read its private replication stream |
| State | A trusted private cache outside the source volume, with room for the current encrypted index, working database, replacement and normal repository caches |
| Selection | Ordinary patterns, resolved exclusion files, size limits, Time Machine xattrs, `--exclude-caches`, and simple basename markers with optional regular-file headers |

The build gate is exact. ARM64 Monterey 12.6.7, the system Data volume, firmlinks, multiple roots, nested volumes and cloud-placeholder filtering are unqualified. Use the existing guarded method for those layouts. This method requires its own parent handling. Do not combine it with FSEvents, native diff, guarded replication, snapshot diff, resumable WALs, dry runs, `--skip-if-unchanged`, atime collection or flags that relax identity or timestamp checks.

This method reads a **volume-wide** private APFS stream. It can consume payloads for unrelated and excluded files on that volume. It archives only selected paths from the frozen filesystem. Choose a dedicated volume whose entire contents the operator is authorized to read. The stream is neither uploaded nor used as file content. No replica volume or second replication pass is needed.

## Invocation

Example for a disposable source with the repository and cache on a separate device. Use the same cache path, host identity, source spelling and selection on subsequent runs.

```sh
restic --repo /path/to/repository --cache-dir /path/to/private-cache backup \
  --use-fs-snapshot --one-file-system --resume=false \
  --apfs-snapshot-volume /Volumes/DeltaLabSource \
  --apfs-indexed-replication /Volumes/DeltaLabSource/src
```

The first invocation without a parent reads all selected content and constructs the mapping during that pass. An existing ordinary parent without a compatible mapping causes an explicit full rebuild. A successful selective backup publishes directly without running the forced verifier. Use `--force` for a fresh full seed. An ordinary forced backup outside this method can also become the selected parent and require a mapping rebuild. Keep credentials, repository storage and cache out of the selected source.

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

This method uses private APFS.framework interfaces. New operating system builds require explicit requalification. No speed advantage over the guarded methods is guaranteed. Verification details are recorded in the [qualification report](apfs-indexed-qualification.md).
