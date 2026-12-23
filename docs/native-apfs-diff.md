# Experimental native APFS incremental backups

The native comparison is opt-in. It uses private read-only filesystem operations observed on macOS 12.6.7 arm64, build 21G651, with cgo. Other builds reject the backup option before starting a backup. Read-only inspection also supports arm64 builds 24H241 and 25G342. The regular backup, FSEvents and exact snapshot-comparison modes keep their existing defaults.

**Known limitation.** On hosted macOS 15 and 26, changed bytes in an unflushed writable mapping were absent from native change records. Both frozen snapshots reported equal nonzero generations, sizes, inodes, mtimes and ctimes. Even a full directory walk with strict metadata checks reused stale data. Ordinary file writes and explicitly synchronized mappings behaved differently. The production backup gate stays limited to the original experimental build. Passing an ABI check does not establish backup correctness on any build. Use a forced content reread of the frozen source when byte fidelity is required.

## Inspect existing mounts

```sh
restic --json apfs-snapshots diff "$OLDER_MOUNT" "$NEWER_MOUNT"
```

Pass the two existing read-only Time Machine snapshot mount roots of the same Data volume, oldest first. The command needs access to both mounts. It opens directory descriptors for the duration of the inspection and closes them on return. It never creates, mounts, unmounts or deletes snapshots and does not open a restic repository.

The result covers the whole volume before backup exclusions. The digest is over ordered little-endian 64-bit object IDs followed by one change-kind byte each. Counts refer to objects. A rename can mark two paths and hard-linked files can mark many. The extra link count includes both views. The path count excludes shallow Data-root marks because that root is always visited. The command prints no changed filenames.

## Enable native comparison for a backup

A real backup still creates a fresh local snapshot through the existing snapshot workflow, even when the repository operation is a dry run. Allow space for retained blocks. Use the inspection command above when only comparing existing mounts.

```sh
restic -r "$REPOSITORY" backup --use-fs-snapshot --one-file-system --apfs-native-diff --exclude-caches --exclude-cloud-files --exclude-tm-excluded /System/Volumes/Data
```

This is a minimal syntax example. Keep the same host, cache location and full selection policy across runs, including custom path exclusions. The single exact Data root is required. The mode rejects relaxed stat checks, access-time capture, custom marker filters, stdin, --use-fsevents and --apfs-snapshot-diff. The built-in cache marker, Time Machine and cloud exclusions remain supported. It never authorizes skips based on event silence.

1. A first run reads the selected source in full. A completed publication saves an encrypted, repository-bound baseline using a separate native selection domain. The record binds the host, parent snapshot, selection, volume UUID, APFS name, snapshot UUID, transaction ID and exclusion dependencies. A successful unchanged run may bind a fresh source to the same parent.
2. A matching parent permits a comparison with the prior local snapshot while it still exists. The old mount is released if this comparison acquired it. An existing comparison mount stays in place. A resumed source keeps its checkpoint behavior, avoids parent reuse and does not seed a new native baseline.
3. The driver enumerates changes between the two verified XIDs. The code verifies the pins, live volume, inventory and snapshot identities before and after the enumeration. The observed comparator checks inode identity, change time and write generation. This is a metadata-based trust policy. It does not independently establish equality of every byte.
4. With complete path coverage, the archiver can reuse validated parent subtrees. It marks old and new names, expands regular-file hard links, recursively invalidates moved, created and removed directories, and widens cache-marker changes to their containing directories. Prior exclusion dependencies and old and current mount paths are revisited.
5. If a changed object has no resolvable name, the archiver visits every selected directory. It checks the complete set of native changed IDs and only considers parent content reuse for unchanged single-link regular files with strict identity, timestamp, size and repository checks. This can cost more than an ordinary parent walk. A hidden, unlinked object is never assumed harmless solely because name resolution returned ENOENT.
6. Missing or mismatched baselines, unsupported coverage, driver failures, bad links, malformed pages or exceeded budgets require a full read. Cancellation abandons the plan. Failed, dry-run and resumed backups cannot advance the native baseline. A failed comparison followed by a successful, fully covered read can seed the next run.

## Boundaries and validation

The current limits are 1,000 records per request, 1,048,576 changed objects or unique paths, 96 MiB of unique path text and 65,536 links per object. Those are input bounds, not a limit on total process memory. Cancellation is checked between calls and records. A blocking kernel call may take minutes. The current implementation compares the full volume even if most paths will later be excluded.

The hosted workflow builds a universal binary and tests the planner, archiver and rejection of unknown builds. It also verifies inspection against paginated synthetic changes on allowlisted disposable systems. It does not call the private ABI on unverified systems. The local read-only inspection on the supported build matched an independent probe's 492 ordered object IDs and change types, including six unresolved IDs. That pair would select the full directory walk. The synthetic repository test compares both paths with a forced reread, including a writer held open during the backup, cross-directory hard links, a moved directory and a changed ID whose stat fields still match. The synthetic tests and the real read-only comparison do not establish full end-to-end production backup or restore equivalence on Monterey. Before broad deployment, validate real publications, no-op refresh, old-source purge, interrupted backups and restores on a disposable supported machine.
