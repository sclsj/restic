# Stable 3 for macOS · release candidate

Stable 3 adds indexed APFS replication as an independent, opt-in incremental method and fixes symlink mode restoration under a restrictive umask. Existing repositories, ordinary backups and restore commands keep their existing formats. No conversion is needed. This candidate is staged for review and has not been published as a release.

## Choose a method

| Use case | Selection for a new backup | Limits |
|---|---|---|
| General use, including resumable Data backups | Keep the guarded walk. Enable `--use-fs-snapshot`, leave event and comparison modes off. | Walks selected directories and can reuse file content. |
| Additional change IDs from APFS | Add [`--apfs-native-diff`](native-apfs-diff.md) and `--one-file-system`. | Keeps the guarded walk. An unusable comparison can require a full read. |
| Large, mostly unchanged selections | Follow the [indexed guide](indexed-apfs-backup.md) for `--apfs-indexed-replication`. Use `--resume=false` and keep the cache private. | Requires an eligible ARM64 build, a complete mapping and a retained source snapshot for selective reuse. Processes the volume-wide stream. |
| Reference or fresh content recovery | Start a new `--force --resume=false` backup without bootstrap or change shortcuts. | Reads the selected content again. A newer source cannot prove that an older snapshot was complete. |

Use the first method by default. Keep [FSEvents](data-volume-incrementals.md) for explicit compatibility only. A successful replay can retain stale bytes, including closed sparse hole punches. Writer sampling missed five real punches on each tested build. Native IDs alone missed mapped writes. The separate `--apfs-replication-diff` research flag adds checks during a walk. It does not select the indexed planner.

## Before switching

Finish any pending ordinary resume using its original command. Indexed mode does not resume a partially archived snapshot. Its first backup or a switch from an ordinary parent can require reading the whole selection. A successful selective run skips eligible subtrees without a mandatory second read. If interrupted, check which snapshot was published and start the same indexed command again. A missing source, index, or matching parent can cause a rebuild. Never treat an error after publication as proof that no snapshot exists.

The private APFS interface is restricted to ARM64 with cgo on builds 24H241 and 25G342, plus the Monterey 12.6.7 pilot on 21G651. The universal executable also contains Intel code for other modes. Limit indexed use to the [tested source configurations](indexed-apfs-backup.md#check-the-source-before-choosing-this-method). System Data is a separate pilot. For a whole personal Data selection, keep guarded backups until the intended exclusions, nested mounts, storage budget, publication and restore have been validated. Repository checks alone cannot find content missed during selection.

## Evidence

* The [signed package review](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-v3-monterey-review.md) records the code patch, compatibility checks, recovery tests and Monterey synthetic restores.
* On [two synthetic nine-million-file profiles](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-v3-signed-scale.md) indexed replication matched the forced tree and ran 5.12× and 2.98× as fast as the guarded walk. The small pilot favored walking. These are single measurements on local hosted storage.
* The [strategy comparison](https://github.com/sclsj/restic/blob/38984abede2a72f21bc37aedaeb1cfac115203ff/docs/apfs-v3-strategies.md) documents the negative controls and the paired verification of all three incremental methods on the same frozen sources.
