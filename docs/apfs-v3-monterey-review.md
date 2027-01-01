# Stable 3 review with the Monterey pilot and symlink mode repair

The updated candidate is an opt-in third incremental method. Keep the guarded walk as default. This review does not change a release branch. The [operator guide](indexed-apfs-backup.md) describes prerequisites, conflicting options, whole-volume replication costs, the narrower system Data pilot and recovery from the last committed parent.

## Build identity

[Product source 439935c8](https://github.com/sclsj/restic/tree/439935c86b23545b6b6c056311e01d26e96df69b) was applied as a code and test patch on clean Stable 2 at 93aaf3088e1984797d4bf9e8ee6331d33bd308b5. The [build job](https://github.com/sclsj/restic/actions/runs/53116329369/job/164481354451) verified the patched tree, built both slices, and checked minimum OS and signature. For integration, use the reviewed patch and operator docs, leaving research workflows on their own branch. Revalidate a changed integration base.

The [verified review package](https://github.com/sclsj/restic/actions/runs/53117883148/artifacts/18393172668) includes the ad-hoc signed test executable, source patch, checksums and receipts. It is unpublished. The build gate for indexed replication requires ARM64 and cgo. The hosted runtime builds were 24H241 and 25G342. Separate local testing covers 21G651. An Intel slice does not qualify indexed mode on Intel.

| File | SHA-256 |
|---|---|
| restic-macos | a2fb6eccaabb671b7b1129e7e8fbd0b79309f71a3221aa2977d42d9dfd94429b |
| restic-macos12-v3-review.zip | 34a3e45b1963a07b696072863821ab2f8a4303cde1d3bad57802fb7b837bc811 |
| indexed-apfs.patch | 10477ffdecd5f358f08aa23c93fc744093d419d95bce765005aaf3b95c76745c |
| receipts.txt | 4ae6fc34c5bb3a8a9a4b08599f7093c2db267bf47d081a5273d9b94760b86aa5 |

## What failed, and the qualifying rerun

All 18 build, smoke and process jobs in the [initial review](https://github.com/sclsj/restic/actions/runs/53116329369) passed. The [aggregate verifier correctly failed](https://github.com/sclsj/restic/actions/runs/53116329369/job/164486699558). The new fixture flushed every mapping before capture and produced zero paths with changed bytes but equal inode, size, mtime and ctime. Passing restore checks alone did not exercise the intended failure class.

The [targeted rerun](https://github.com/sclsj/restic/actions/runs/53117883148) mixed dirty and explicitly flushed mappings in both the pre-split and initially shared groups. It rechecked the original executable digest and code patch, repeated the Linux and both Mac smoke and race checks, ran the two revised scenarios, and verified the previous twelve unchanged process jobs by conclusion, digest and receipts. The original receipt verifier and silent-write threshold were preserved. The old synchronized-only split runs are excluded. For a fresh full run, push a change to the review harness on its research branch with no special selector. The historical targeted selector requires the original run's retained artifacts.

The new workload creates 48 real APFS clones with two aliases under the selection and a third outside it. Each shared writable mapping comes from the outside name with the descriptor then closed. Half the clones split before the seed. Three write rounds touch separate regions. The middle round moves one directory and replaces sixteen aliases. A final capture follows mapping closure. All four increments per build were selective. Both the [macOS 15 job](https://github.com/sclsj/restic/actions/runs/53117883148/job/164486621178) and [macOS 26 job](https://github.com/sclsj/restic/actions/runs/53117883148/job/164486621190) measured **48, 16, 40** same-metadata path changes over the three write transitions. Paths include aliases and repeated identities. The witness checker inspected every clone at every endpoint after publication. Both the mutation and split-map restores used umask 077.

## Evidence and scope

The [final verification](https://github.com/sclsj/restic/actions/runs/53117883148/job/164487968831) accepted [60 paired publications](apfs-v3-monterey-receipts.txt), including 12 seeds, 32 selective results, 14 intentional rebuilds and two interrupted publications whose repository results had to be rediscovered. Two selective results are instrumented fork controls. There were 120 verified restores and eight additional Stable 2 restores. The normal invocations used the extracted package. Identical frozen controls and fault injection used a separate instrumented binary. Recovery, rollback, missing state, snapshot loss, dynamic exclusions, scattered resource forks, the 722 applied mutations and local rclone transition are included. No real cloud account was used. No fallback is credited as selective.

The [nine-million-file scale results](apfs-indexed-v3-scale.md) are for the earlier executable. They provide historical performance evidence only. The updated package does not expand support to other OS builds, untested mount layouts, unrestricted Data-root archives, real provider transitions or resume of partial indexed jobs. Keep forced reread as the test oracle and recovery path. There is no mandatory forced comparison on a successful normal selective backup.

## Signed package on ARM64 Monterey 12.6.7, build 21G651

The same signed executable (digest above) ran as separate processes on a private synthetic subtree under the Data volume's /private firmlink. It used the normal snapshot acquisition path, same-volume cache outside the selection, two isolated local repositories seeded from the same empty repository, no scan, one filesystem, sparse handling, no resume, no FSEvents, no snapshot diff and no clone shortcut. The [hosted control](https://github.com/sclsj/restic/actions/runs/53092228438) with SHA-256 cfc96d258ef46ac11ab9fe4b067da79ad643c10eaaa263503f731363678505a9 ran the forced leg on each identical frozen UUID. Only the fixture was archived. A volume-wide replication stream can contain unrelated changes. No streams were retained.

| Step | Actual indexed mode | Silent path differences | Selected entries restored per method |
|---|---|---:|---:|
| A | Seed | — | 109 |
| B | Selective | 48 | 110 |
| C | Full rebuild after damage | 16 | 109 |
| D | Selective after recovery | 40 | 111 |

Use the split-map fixture described above through the third write stage. In this variant, add a cache signature, a header marker hard-linked outside the selection, an xattr-excluded directory, a resource fork with an ACL and a flagged file. At B change the marker through the outside name, reveal the cache and excluded directory, and replace the fork. At C move the mapped directory and replace sixteen aliases, restore the marker header to nonmatching, exclude the directory again and append a trailer to only the disposable encrypted index. Confirm the unexpected-trailer diagnostic and a full rebuild. At D reveal the excluded directory and remove the fork. Both B and D required actual selective mode and subtree reuse. The C recovery was not selective.

At all four endpoints, actual published trees and summary totals matched forced reread. Eight restores under umask 077 matched the selected frozen source including contents, both directions of hard-link identity, symlink targets, mode, ownership, flags, ACLs, xattrs, birth times and mtimes. Both repositories passed full data checks. Silent counts describe same-path regular files with equal inode, size, mtime and ctime but different bytes. Counts can include both aliases. In this small case, planning took about 340 seconds per selective invocation, with under one second for each archive phase. Another read-only audit ran concurrently. There is no claim of a Monterey speedup from these timings.

This supports the opt-in method on the specific tested configuration. The Monterey suite exercised corruption recovery, not every hosted fault injection or a production cloud deployment. Keep the guarded default and the exact platform checks.
