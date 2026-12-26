# Checking incremental Mac backups

The [Stable 2 campaign](https://github.com/sclsj/restic/actions/runs/51961140388) compares the guarded directory walk and the optional native APFS comparison with a full read. All three archive the same frozen source, using separate copies of a common repository with the same parent. Only synthetic fixtures on disposable GitHub-hosted runners are in scope.

## What counts as a pass

Each phase must finish once. The driver must successfully query APFS, publish all three test results with the expected parent, and verify each published tree. A reported fallback, missing phase, mismatched content or failed source validation fails the job. File chunks may have different boundaries only when the reconstructed streams match and the remaining metadata agrees. The large fixtures compare the stored trees. They do not restore every file.

The mutation and writer-series cases also restore each result, including the full read, then compare the restored files directly to the frozen source. These checks include file contents, hard-link groups, symlink targets, ownership, permissions, extended attributes, Mac access rules, flags, creation and modification times, and the expected committed SQLite rows. Access times and change times are outside this restore guarantee. The mutation workload allows only the previously unsupported name exchange to be unavailable. Inspect the recorded case count.

GitHub runs the full Go suite, privileged APFS tests, checkpoint scale, portability, Stable 1 compatibility, upgrade, writer boundary and loss-of-source checks in separate workflows. The release-checks job requires completed successful jobs on the same commit. A push that skipped scale tests cannot replace a full scale run. An experimental writer probe passing means the experiment ran successfully. It cannot certify that event delivery finds every edit.

## Reading the results

Each Mac job uploads its log and available measurements even after ordinary step failures. Abrupt runner loss may prevent artifact upload. A missing result is an open check. In each successful artifact, results.json records one row per method and phase. Compare archive time plus native query time within a phase. CPU and allocation counts are for archiving. The time tool reports overall driver resource usage, not memory for an individual method. Repository bytes cover the synthetic local backend. The large profiles compare archival work and exclude real network traffic.

The fixture and production revisions are fixed in the [campaign file](../packaging/macos/regression/campaign.json). The CLI is built from the production revision before copying four test-only Go files into a disposable checkout. The workflow starts on a change to the campaign file on the test branch. For a new candidate, run the required release workflows for its exact revision and update the candidate value. Preserve the fixture revision for comparisons. Retry failed jobs alone for transient runner failures. Changes to the harness require a new run. Keep the previous evidence and identify any narrower rerun explicitly.

## Limits of the evidence

Neither method can recognize a change if all observations used for skipping are identical to those of an unchanged file. The [synthetic missing-signals test](https://github.com/sclsj/restic/actions/runs/51961484443) deliberately creates this input at the archive boundary. The initial view returns one different byte. All stat information stays fixed. The test supplies a quiet native result and a silent guard, then tests the guard, native change and forced read individually. It reloads the published data. The deliberately silent trials are diagnostic controls. This model cannot establish whether a particular macOS build produces those observations in practice.

A future strict verification mode should independently enumerate the selected frozen source and compare it with the staged backup before publication. Check for missing and extra paths, compare file bytes, links and specified attributes, and reject source loss, unreadable paths and incomplete checks. Strict stored-data verification needs authenticated readback of referenced data, or an explicit assumption that previously verified storage remains intact. Two matching incremental decisions alone cannot prove completeness.

Keep the exact tested binary separate from the published Stable 1 version until the Monterey 12.6.7 runtime check. A hosted test on newer macOS cannot replace it.
