# Stable 3 indexed replication review

See the [subsequent Monterey-enabled review](apfs-v3-monterey-review.md) for the updated executable and symlink repair. The evidence below describes the earlier candidate.

## Recommendation

Include `--apfs-indexed-replication` as an opt-in third strategy for the qualified ARM64 configurations. Keep the guarded walk as the default. Retain the exact build gate. The system Data path has a narrower pilot scope. The [operator guide](indexed-apfs-backup.md) and [Data evidence](apfs-indexed-data.md) describe the supported inputs, exclusions and recovery behavior.

This is an unpublished review candidate. The universal binary includes ARM64 and x86_64 slices targeting macOS 12.0, with an ad-hoc signature. Indexed replication only runs with cgo on ARM64 builds 24H241 and 25G342. No Monterey or Intel runtime qualification took place. A user on ARM64 Monterey 12.6.7 should continue using the existing guarded backup. A future Monterey evaluation must validate the private stream and frozen identities in the deferred native handoff before adding that build to the gate.

## Integration

The [successful run](https://github.com/sclsj/restic/actions/runs/52760384298) built the [verified review artifact](https://github.com/sclsj/restic/actions/runs/52760384298/artifacts/18244659696) with 17 successful jobs. Download the final artifact while retained. The intermediate inputs contain an extra Stable 2 test binary. Only the final artifact carries the completed evidence check.

* Base `93aaf3088e1984797d4bf9e8ee6331d33bd308b5` is Stable 2.
* Candidate `8d07e9444f2ada91c795afad33121f9f1b61fd16` supplies only `cmd`, `internal`, `go.mod` and `go.sum` changes. The workflow applied that patch to a clean, detached Stable 2 tree and compared those paths against the candidate before building. The CGo build used the Stable 2 packaging script.
* [Review revision](https://github.com/sclsj/restic/commit/03297874225adbeff8622083fed6f9f1489b7e67) adds the test workflow and driver. Integrate the reviewed code patch and the operator documentation separately. A wholesale merge would bring unrelated research fixtures and workflows. Revalidate if the base or product code changes.
* The ZIP is a test build. Release tagging, distribution, the actual release build and final release regression are separate decisions. No branch promotion or remote migration is required to review the patch.

The [build log](https://github.com/sclsj/restic/actions/runs/52760384298/job/163299334493) records these SHA-256 digests.

```text
a6a6435d42765894cdb281897612d2e24151c26da19a925431ae42556c8b677f  restic-macos
bb6d29d49574758c1795505285e9f35b0f68cbfd9077bb78add0d47e038ca240  restic-macos12-v3-review.zip
7d755570f02aaa717eeb8254351cdc739b4ae9a59c68a7e71040add887e79945  indexed-apfs.patch
```

## Verification

[Final verification](https://github.com/sclsj/restic/actions/runs/52760384298/job/163307596567) matched the executable digest, exact Mac builds, expected modes, snapshot IDs, tree IDs, source UUIDs, processed totals and paired restores. The [50 synthetic receipts](apfs-indexed-v3-receipts.tsv) include 10 seeds, 24 selective results, 14 deliberate full rebuilds and 2 interrupted publications that had reached the repository. The 24 selective results include two instrumented fork controls on repeated endpoints. There were 100 paired restores and 8 extra independent reads and restores with Stable 2. Rebuilds never count as selective.

Normal candidate invocations and restores used the same extracted binary. A separate instrumented binary pinned the forced reader to the exact frozen UUID, disabled the direct fork check in a comparison leg, and injected abrupt exits. The pre-publication exit left no new snapshot. The post-publication interruption required independently finding and verifying the saved result. Damaged, rolled-back or missing mappings and retired snapshots were explicitly exercised.

| Evidence | macOS 15 | macOS 26 |
|---|---|---|
| 722 applied mutations out of 723 attempts, including 26 metadata-silent writes | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234869) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234755) |
| Stable 2 parent and restore over local rclone | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234805) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234835) |
| Process recovery and corruption | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234831) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234922) |
| Previous snapshot loss and stale state | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234895) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234982) |
| Dynamic exclusions | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234863) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234791) |
| Scattered resource forks | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234919) | [Job](https://github.com/sclsj/restic/actions/runs/52760384298/job/163301234929) |

The name-exchange operation returned unsupported on both builds. The Linux and Mac package jobs included focused race checks. Mac jobs also tested the ordinary CLI. The [subsequent four-method scale comparison](apfs-indexed-v3-scale.md) ran the signed indexed CLI and same-source pinned controls on both full profiles. All published trees matched the respective forced reread.

## Operational limits

The transition fixture used two disposable local rclone repository paths, an empty configuration and the OneDriveB storage profile. A clean Stable 2 build made an ordinary resumable parent. The candidate kept it, rebuilt its local index on the first run and completed three selective increments. Stable 2 restored each successor against the frozen selection. No live provider, cloud account, personal data, real placeholder transition or unrestricted Data tree was tested.

The [Data-root fixture](apfs-indexed-data.md) selects only synthetic content. Even its quiet rclone increments consumed 184.9 MB in 48.13 seconds on macOS 15 and 283.1 MB in 60.01 seconds on macOS 26. Elapsed time includes the entire candidate command. The replication stream includes unrelated changes on the same volume. The index is still authenticated and rewritten. These results establish compatibility within the tested scope. They do not establish a general speed advantage.

The indexed method requires `--resume=false`. It recovers from the last committed parent, without resuming a partial traversal. Keep interrupted ordinary jobs on their original method until complete. The subsequent [24-transition continuity experiments](apfs-indexed-data.md#completed-chains-and-a-further-interruption-on-30-december) completed on both hosted builds. One further macOS 26 interruption is excluded. These internal tests are separate from the signed release review and the deferred Monterey handoff.
