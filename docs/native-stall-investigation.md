# Why did the fifth incremental backup stop logging?

**The fifth mutation and a fixed snapshot count do not explain the failures. Removing each verified restore tree immediately let both full-size trials finish.**

Disposable GitHub-hosted ARM64 Mac tests, December 30, 2026. A is the seed. B through G are six incrementals, so F is the fifth backup after the seed.

The [first comparison](native-parity.md) reproduced a silent-write gap even before the logging issue. Keep those two results separate. On the [revised long run](https://github.com/sclsj/restic/actions/runs/52707709977), both [macOS 15](https://github.com/sclsj/restic/actions/runs/52707709977/job/163122090006) and [macOS 26](https://github.com/sclsj/restic/actions/runs/52707709977/job/163122090409) ultimately received GitHub's hosted-runner communication-loss annotation. The last retained output was at 08:06:47 and 08:08:10 UTC. GitHub marked the jobs failed at 08:51:31 and 08:53:09 UTC respectively, about 45 minutes later. Neither reached the six-hour timeout. The earlier pair was cancelled and does not have that diagnosis.

## Controlled changes

Each job uses the same frozen-source workflow with separate repositories and a stock restic v0.20.0 control. Completed checkpoints require the forced comparison, restored controls and upstream readback. All native proposals remain withheld. The diagnostics split checkpoints across Actions steps so the completed sections have downloadable step logs. During each checkpoint a shell process separate from the Python and Go workers prints elapsed time and free disk space every five seconds.

* The [late mutation](https://github.com/sclsj/restic/actions/runs/52713552047/job/163141444956) swaps the quiet stage with the original fifth mutations. The first four checkpoints finished. Immediately before F there were five snapshots on the synthetic volume and five on Data. The next snapshot completed. Output stopped after the shell heartbeat at five seconds in the F step. The old F block did not run. The last logged free space was 96,967,888 KiB.
* The [four extra captures](https://github.com/sclsj/restic/actions/runs/52713552047/job/163141444482) move capture six to the **first** incremental. B through E finished. The original F operations then ran with nine snapshots on each volume before the tenth capture. F reached the forced restore verification, then the replication control's publication and start of restore. The last heartbeat showed 96,299,560 KiB free.
* The two original jobs each kept just one prior source snapshot before F. The revised pair retained five. The count of outstanding snapshots differs from the total number of capture calls.

These timings rule out a requirement for F's specific mutations and a fixed sixth-capture limit as explanations for all observed stops. The heartbeats also ceased. A hang of the Go worker alone would normally leave them running. The last line received by GitHub cannot identify what the machine did next. After preserving both partial logs the experimenter requested cancellation of the two unresponsive diagnostics, so neither is a completed chain or an independent confirmation of the runner failure annotation.

### Is the original fifth mutation sufficient?

[The reordered experiment](https://github.com/sclsj/restic/actions/runs/52715021534/job/163146368178) prepared the preceding file state before the seed and applied the exact stage-4 block at B. This removes the preceding incremental history. The block removes links and a clone, deletes and re-creates a resource fork, moves a surviving alias over an existing file, removes an xattr, checkpoints the SQLite WAL with truncation and rewrites the sparse file. The job completed B and a quiet C on 26.7.3. All eight published control restores passed. At B raw and watched native and the stock-style walk all missed the SQLite shared-memory change. Nothing differed at C with a verified parent. This shows that the stage-4 operations alone are insufficient to reproduce the interruption. It does not exclude an interaction with older state.

### Working mitigation at the original size

| Hosted job | Seed regular files | Result |
|---|---:|---|
| [Smaller quiet population with debug enabled, 26](https://github.com/sclsj/restic/actions/runs/52713552047/job/163149581685) | 1,160 | All six checkpoints and 24 control restores |
| [Remove each verified restore tree immediately, 26](https://github.com/sclsj/restic/actions/runs/52715021534/job/163146367798) | 5,128 | All six checkpoints and 24 control restores |
| [Same cleanup, 15](https://github.com/sclsj/restic/actions/runs/52718128545/job/163156829162) | 5,128 | All six checkpoints and 24 control restores |

The small case reduced 128 extra untouched directories to four, each containing 32 files. Only this job was rerun with GitHub's debug option. The reduced workload and extra logging are confounded. In both full-size cleanup jobs the mutation order, all small background files, every restore check and all seven snapshot captures were retained. The workflow leaves the snapshots to VM disposal. The change was to delete each *temporary restore output* on the hosted runner immediately after that output's checks. The previous harness retained Go test directories until the test ended and all upstream restore directories until the VM was discarded. Neither source snapshots nor repositories are removed by this mitigation.

Four transitions before F produce 16 full control restores. The extra upstream CLI restores the seed and each of the four transitions. Those 21 retained restore trees represent roughly 112,000 directory entries before F, estimated from the manifests. The source fixture is only about 5,300 entries. Retained scratch entries, paths touched, filesystem metadata churn and timing are plausible contributors. Removing objects also changes timing and operating-system work. No specific runner limit, VM failure mechanism or APFS fault is established.

For both full-size passes the held raw native difference counts from B through G were 1, 6, 0, 3, 1, 0. The native watch list and fork's stock-style walk both had 1, 0, 0, 0, 1, 0 differences. Each of their two misses was SQLite shared memory. The unmodified upstream chain retained stale shared memory even during later quiet steps. The comparison proposals used the latest verified parent, so errors did not propagate between proposals. Neither held native proposal was published. The 48 verified restores here are for four controls per transition across both jobs, separate from the unmodified upstream CLI checks.

### Capture scheduling

The [all-mounted trial](https://github.com/sclsj/restic/actions/runs/52717499135/job/163154708798) captured all seven endpoints before starting the comparison. It retained seven source mounts and the original restore-directory behavior. After the seed, GitHub's web history showed B's forced restore verification, then the replication control's restore copy. The separate shell heartbeat stopped at 09:08:37 UTC. The job was cancelled after the retained output remained unchanged for over five minutes. This attempt did not finish its first incremental and cannot establish a specific failure cause.

The [first pair-only attempt](https://github.com/sclsj/restic/actions/runs/52718736377/job/163158852031) mounted A under a different directory name than the worker recognized, causing a second mount attempt and a resource-busy error before the seed. It is excluded. The [corrected job](https://github.com/sclsj/restic/actions/runs/52719702389/job/163162097400) remounted snapshots using the standard directory names after verifying the volume, snapshot UUID, name and transaction ID. It logged only two active source pins at B, following seven successful captures. The last visible heartbeat was at 09:23:11 UTC after the forced restore started. The experimenter requested cancellation after more than three minutes without another five-second heartbeat. This also put the loss of progress in the first incremental. Thus neither seven simultaneous source mounts nor four previous restore cycles are necessary for an apparent interruption in the staged version. Pre-capturing changes the timing and snapshot workload as well as the lifetime of the snapshots.

## Interpretation

Use the normal interleaved schedule and immediately remove verified, disposable restore outputs. Preserve the verification results before advancing. Keep independent progress records in finished Actions steps. For this test suite that is a demonstrated way to finish, with no reduction in correctness checks. A single successful full-size trial per OS is insufficient to guarantee reliability. The two staged trials make a universal retained-entry threshold unlikely. The evidence cannot distinguish a fault in APFS, filesystem activity on Data, a VM or runner resource constraint, and a service or transport failure. The shell polls job files and disk space, so a blocked filesystem could silence that heartbeat too. Only GitHub can correlate host telemetry with the exact lost-agent timestamps.

[Selected records](native-stall-evidence.txt) include the original step logs through E for the quiet and padded experiments, partial web history for interrupted steps and summaries of completed trials. See the [diagnostic overlay](../packaging/macos/replication/native-only/isolate.py) and [progress checker](../packaging/macos/replication/native-only/checkpoint.sh). The archived snapshots and all source data in these experiments are synthetic. This investigation did not change a production backup method or establish native-only correctness.

## Recovering output after runner loss

GitHub's [Actions REST API](https://docs.github.com/en/rest/actions/workflow-jobs#download-step-logs-for-a-workflow-run-job) has separate job and step downloads. The same authenticated GitHub CLI could download a successful job and the completed build steps of the interrupted jobs. For the affected jobs the full download redirected to storage returning `BlobNotFound`, and the interrupted comparison step had no downloadable file. The cancelled run's downloaded ZIP had zero entries. A different token is unlikely to help when the log file is absent.

Completed checkpoints in these experiments can now be fetched individually, even when the next checkpoint failed. Use the original numeric job ID, not the workflow-run ID. For example, on a machine with GitHub CLI:

```sh
gh api --allow-escape-sequences \
  repos/sclsj/restic/actions/jobs/163141444956/steps/12/logs \
  -H 'X-GitHub-Api-Version: 2026-03-10' | grep -E 'BEFORE_FREEZE F|BARRIER E checked'
```

GitHub's signed-in web view also exposes a per-step history URL, independently of those downloads. For the public job tested, an ordinary HTTPS GET to that exact web URL returned the same 341 records as the signed-in page. The anonymous job page did not supply this URL and the documented REST job record does not contain it. It uses an internal job number different from the printed Actions job ID. This is an undocumented, potentially temporary web interface. History can end early or contain only a suffix. Treat it as diagnostic evidence and never as proof a job finished.

[Runner debug logging](https://docs.github.com/en/actions/how-tos/monitor-workflows/enable-debug-logging) can be enabled for one retry using [`gh run rerun --job ID --debug`](https://cli.github.com/manual/gh_run_rerun). No repository-wide debug variables or secrets were set. The extra runner messages can identify the last successful step or an action failure. Once runner communication is lost the server cannot be assumed to receive any later debug text.
