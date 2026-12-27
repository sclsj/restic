# Can APFS replication replace the filesystem walk?

27 December 2026 · ARM64 GitHub-hosted experiments only

**The speed opportunity is real. Independent completeness is unresolved.** Using a disk index and Apple's private source stream we obtained exactly the forced restic tree while opening 484 paths on the short profile and 469,273 on the long profile. The unverified work was 9.58× and 5.38× faster than the guarded walk. Both full-size tests used fresh controls on 25G342. A separate forced read still gated each proposed snapshot. With that guard the experimental path costs more than walking.

The ordinary CLI retains all existing safety gates. Only the disposable test archiver can propose skipping work. Neither an omitted ID nor a quiet stream authorizes a production skip. Keep the indexed approach for controlled comparisons. Do not replace the guarded strategy.

## Full-size measurements

[Same-run short and long jobs](https://github.com/sclsj/restic/actions/runs/52088935801). Times in minutes and seconds rounded to the nearest second. The indexed and neighborhood columns include acquiring the stream, owner lookup, planning, archiving and publication. They exclude creating the forced reference. The final column adds the measured forced and indexed work to show the cost of the current safety gate. It excludes common setup and separate restore tests.

| Synthetic profile | Guarded walk | Indexed proposal | Neighborhood proposal | Forced | Indexed + forced |
|---|---:|---:|---:|---:|---:|
| [Short, 9,065,282 files](../packaging/macos/replication/shadow-evidence/161063024481.txt) | 33:13 | 3:28 | 4:31 | 59:20 | 62:48 |
| [Long, 9,268,755 files](../packaging/macos/replication/shadow-evidence/161063024654.txt) | 36:11 | 6:43 | 9:18 | 58:37 | 65:20 |

The full-size tests compared published trees. They did not restore nine million files. Across all 20 successful four-way matrix jobs, 33 pairs produced 132 matching published tree IDs within their respective pair, with no fallback counted. There were 92 independent matrix restores plus 6 in a separate three-increment test. Twelve additional deliberately incomplete proposals were withheld. These counts include repeated probes on different builds. The fitted repairs differ between experiments. No one mode demonstrated universal coverage.

| Indexed cost or count | Short | Long |
|---|---:|---:|
| B capture / shared mount / repo fork, s | 22.79 / 0.22 / 7.33 | 0.51 / 0.21 / 5.71 |
| APFS stream, s | 190.50 | 222.47 |
| Old stream-owner join, s | 0.22 | 0.35 |
| Name lookup and marking, s | 0.075 | 1.388 |
| Archive including repository, s | 17.20 | 179.07 |
| Indexed with measured setup, s | 238.33 | 409.71 |
| Guarded walk with measured setup, s | 2,020.81 | 2,175.97 |
| Seed including mapping work, s | 3,561.92 | 3,804.31 |
| Path DB + exception file, decimal GB | 2.596 + 0.112 | 2.532 + 0.164 |
| Directories visited / names listed | 230 / 204,650 | 105,080 / 884,120 |
| Walk opens → indexed opens | 10,693,343 → 484 | 10,966,589 → 469,273 |
| Content starts in each of walk and indexed | 254 | 341,460 |
| Walk CPU → indexed CPU, s | 1,648.69 → 66.74 | 1,924.82 → 322.53 |
| Stream / included payload, decimal GB | 0.218 / 0.213 | 15.193 / 15.067 |
| Walk driver reads → indexed, GB | 13.77 → 6.65 | 28.12 → 35.95 |
| Walk driver writes → indexed, GB | 0.172 → 0.150 | 3.22 → 3.16 |
| Walk backend loads → indexed | 1,315,244 → 217 | 1,304,368 → 48,442 |
| Walk received → indexed, MB | 1,045.52 → 11.07 | 1,056.25 → 48.72 |
| Sent by each, approximately MB | 52.20 | 1,545.59 |
| Process high water including earlier phases, GB | 2.69 | 3.25 |

The decisive gain came from avoiding millions of filesystem opens and repository tree reads. The long case still consumed **more device reads** because the volume stream includes write payloads. Indexed selection retained the same file-start count as the walk. Broadening to immediate neighbors increased those counts to 176,978 and 691,450. Listing a wide directory remains a separate cost even if its files are not opened. The previous full-walk replication flag in [the first report](apfs-replication-backup.md) had none of these traversal savings.

## Where this helps and where it loses

| Additional run | Walk s | Indexed s | Indexed opens / walk opens |
|---|---:|---:|---:|
| [Parallel, 2,000,256 files](../packaging/macos/replication/shadow-evidence/161054580912.txt) | 138.64 | 46.96 | 481 / 2,020,746 |
| [Reduced short, edits](../packaging/macos/replication/shadow-evidence/161054580882.txt) | 27.60 | 38.88 | 484 / 231,744 |
| [Reduced long, edits](../packaging/macos/replication/shadow-evidence/161054580895.txt) | 164.25 | 180.52 | 469,273 / 938,959 |
| Reduced long, warm | 174.75 | 43.54 | 1 / 938,959 |
| [2 TiB sparse rewrite](../packaging/macos/replication/shadow-evidence/161054580834.txt) | 4.27 | 30.87 | 17 / 129 |

The reduced profiles preserve much of the changed structure but have fewer quiet entries to bypass. The fixed cost of comparing a whole hosted volume can dominate. The parallel candidate spent 46.82 seconds acquiring changes and 0.14 seconds archiving. Extra stream payload checks, OS cache effects and unrelated VM activity limit generalization. There is no demonstrated O(changes) bound on APFS generation.

In the [namespace challenge](../packaging/macos/replication/shadow-evidence/161053174071.txt), swapping same-shaped directories, moving subtrees in and out, changing resource forks and xattrs, replacing entries in an 8,192-file directory, editing links and writing a detached split clone produced the same tree and restored bytes and metadata. Indexed opened 126 paths but listed 8,326 entries. The neighborhood variant opened 8,327. The [722-operation trial](../packaging/macos/replication/shadow-evidence/161049725474.txt) verified all 71 earlier Time Machine witnesses, including the 26 silent changes, against both endpoints after restore. The [open-writer series](../packaging/macos/replication/shadow-evidence/161054580835.txt) and all five sparse phases passed the independent checks. The large tests have no separate source manifest or restore.

## What was actually skipped

This [branch](https://github.com/sclsj/restic/tree/test/apfs-replication-shadow-20261227) descends from the [guarded replication experiment](apfs-replication-backup.md). It builds the ordinary CLI first. Only the disposable test checkout gets the [archiver instrumentation](../packaging/macos/replication/shadow.py). There is no command-line switch that can select an unverified tree. The original flag still walks the full tree.

1. During the full A archive, insert every selected inode and archive path into a disk-backed [bbolt index](../packaging/macos/replication/shadow.go.txt), including directories and every alias. Also keep the prior guarded mode’s stream exceptions. This is a synthetic research index. Its paths are plaintext and its mapping is not cryptographically authenticated. It must not be used for personal backups.
2. Drain the private APFS delta from A to B, check framing, endpoint IDs and CRC, then add old owners for changed non-inode streams. For each candidate ID, seek all matching old paths. Mark each hit and its ancestors. Directory record additions and deletions carry parent IDs, so a new name can be discovered in a selected parent even when the child has no index entry. No native IDs, FSEvents or known mutation list feed the proposal. The runner collects separate diagnostics outside its timer.
3. The **indexed** proposal lists the root, marked directories and newly discovered directories. It rereads positive or new files from the frozen source and carries old nodes for other entries, without opening those entries for archiving. A directory replaced at the same path with a different inode cannot inherit old children. The **neighborhood** proposal additionally opens direct children of affected directories. Both still pay for listing visited directories and processing their restic trees. A single change in a wide directory can therefore be expensive. Opening fewer files is different from doing work proportional to the number of changes.
4. The plan is made before the forced reference. Both proposals operate on separate copies of the same A repository and use the same pinned B. Neither receives the oracle's contents or expected changes. Immediately before `data.SaveSnapshot`, the test requires the complete candidate tree ID to equal the independently published forced tree ID. If it differs, the code returns a diagnostic tree without saving a snapshot. Test packs may already have been written to the disposable fork. A matching candidate is published without a partial summary, reloaded and checked. The archiver does not count skipped descendants in its trial summary. Restore tests use the unchanged CLI.
5. Dropping a record from an otherwise plausible plan can make a skipped subtree stale. The only general affirmative check implemented here is the **independent whole-tree oracle**. It costs a full reread. The fast timings below exclude that check's reference-generation cost and are experimental estimates of an unverified path. They are not timings of an independently safe replacement.

## Real counterexamples and targeted repairs

| Case | Evidence with the identified dependency omitted | Repair tried |
|---|---|---|
| [Split and shared clones](../packaging/macos/replication/shadow-evidence/161049725451.txt) | Without the old stream-owner join, four wrong paths, including both names of one linked clone. Same outcome on [24H241](../packaging/macos/replication/shadow-evidence/161051501855.txt). | Expand to every known owner and every selected name before choosing directories. |
| [Time Machine exclusion removed](../packaging/macos/replication/shadow-evidence/161053173997.txt) | The ordinary A index had zero hits. One newly eligible file and one subtree were missing. The [fixture](../packaging/macos/replication/edges.py) used the existing exclusion predicate on the frozen path. | Keep the identity and path of rejected entries and revisit the parent on a hit. This covers the tested removal. Dynamic selection policies can have other dependencies. |
| [Detached mmap of a resource fork](../packaging/macos/replication/shadow-evidence/161052173556.txt) | Exactly one changed byte with identical inode, length, mtime and ctime. Zero ordinary owner hits. The candidate lost the fork edit. | Revisit the large-xattr owner from A even on a quiet stream. The 1 KiB diagnostic threshold is not a sound general boundary. The separate chain experiment watches every archived xattr owner. |
| [Intentionally empty selection of IDs](../packaging/macos/replication/shadow-evidence/161049725474.txt) | The 722-operation fixture produced 1,032 tree differences. This is injected evidence about a blind planner, not a real Apple omission. | The publication check refused the result. No speedup credit. |

The first three are actual captured deltas with diagnostic omissions in *our interpretation*. They do not establish that APFS failed to replicate the changes. In the opposite direction, a successful replay on these cases does not establish that all possible features are understood.

### Can an ordinary seed learn resource-fork IDs?

[Apple's filesystem reference](https://developer.apple.com/support/downloads/Apple-File-System-Reference.pdf#page=106) describes a separate object identifier for streamed xattrs. On both [24H241](../packaging/macos/replication/shadow-evidence/161056467484.txt) and [25G342](../packaging/macos/replication/shadow-evidence/161056467468.txt) we created 65 external resource forks between Z and A. A dedicated diagnostic parsed type-4 keys in the older replication stream. A→B carried exactly one write under one of the 65 fork IDs and **zero** repeated owner records for those forks. Adding the prior association found the owner and produced the exact forced tree. The control without that association was rejected. Z→A was a real extra stream and only covers forks established in that window.

The [attribute probe](../packaging/macos/replication/forkprobe.go.txt) tried both path variants on `/..namedfork/rsrc`, then `fgetattrlist(ATTR_CMNEXT_CLONEID)` and `fstat` on the open fork. Neither path variant returned a usable ID. Both descriptor probes returned the ordinary inode on 65 of 65 and the required ID on zero. The ordinary path control also yielded the inode in this fixture. A safe conservative approach is to revisit owners of possibly external metadata, including their aliases, and refuse unsupported cases. The cost grows with that set. Stream coverage for arbitrary forks, compression and other hidden filesystem features remains unproven.

## Carrying state across backups

The [chain experiment](https://github.com/sclsj/restic/actions/runs/52089179907/job/161063721296) seeded once and used its own accepted B as the basis of C and C as the basis of D. It indexed ordinary and split stream IDs, remembered excluded names and recorded xattr owners for unconditional checks. After each accepted restore the [driver](../packaging/macos/replication/chain.go.txt) committed its delta, bound the state to the parent restic ID and APFS UUID and reopened the database. The index grew from 2,180 to 2,202 keys and remained 524,288 bytes. Each commit, close and reopen took 6–8 ms.

| Increment | Change | Indexed opens / content starts | Forced opens | Listed names | Visited directories |
|---|---|---:|---:|---:|---:|
| A→B | Unexclude a directory, create a split clone and alias, move and delete | 30 / 21 | 2,182 | 245 | 9 |
| B→C | Detached writes on the new split clone, prior resource fork and a moved file | 9 / 4 | 2,182 | 195 | 5 |
| C→D | No intentional change | 3 / 1 | 2,182 | 145 | 2 |

All six [restores and metadata checks](../packaging/macos/replication/shadow-evidence/chain-161063721296.txt) passed. This variant retains old postings conservatively, with a one-million-key test cap. Unbounded churn would require pruning and independent integrity checks. It has no production crash recovery protocol. It counts archiver opens, excluding metadata queries by the selection filter. The large matrix uses independent A seeds per pair, so its timings do not include advancing this chain index.

## Measurement scope

The [TSV](../packaging/macos/replication/shadow.tsv) and [reduced job logs](../packaging/macos/replication/shadow-evidence/) retain the full controls. Time includes the shared A→B stream, prior owner join, planning and archiver call through publication for each proposal. The walk and forced controls need only their own archive call. `with_setup_ms` adds B capture, shared mount and a local baseline repository fork/open. It is an estimate from operation timings. There is no charge for an oracle inside a proposal time. Obtaining the actual safety gate would require at least the forced work as well. Validation, restore and fixture generation are outside the timing. In the special fork-ID probe, Z→A and attribute experiments are extra work outside the proposal timing. The log reports Z→A separately.

* The [hosted driver](../packaging/macos/replication/shadow.sh) uses pinned Stable 2 synthetic generators, APFS views, local repositories and a common seed. Fixed order is forced, walk, indexed, neighborhood. OS caches and other activity can affect the single observations. Full static CLI validation, production state management, crash-safe staging, policy handling across all data types and representative backend latency are outside these times.
* CPU is process user plus system. Disk counters include process-charged bytes and separate VM-wide storage driver deltas. Neither isolates host SSD traffic. RSS is the cumulative process high water through that phase. Repo blocks may include shared space. Path DB file length and owner file length are distinct. No raw stream is spooled. System scratch and APFS snapshot block retention are unmeasured.
* The index is proportional to selected names and path lengths. The main in-memory plan is capped at two million marked paths, with additional ancestor and parent storage. The experiment stops on an exceeded limit. A deployed implementation would need a reliable fallback. Archiver opens include directories. File starts are content callbacks. Listing counts do not include descendants of reused subtrees. Sparse verification compares the union of reported data extents and logical lengths, with metadata checked separately.
* Summaries and elapsed time for the two candidate rows exclude the skipped descendants' accounting. There is no full audit of the old repository's reachable blobs at every skip. An ordinary backup would also need to ensure availability of reused trees and data. Tree identity alone cannot certify the health of the storage backend, application consistency, or live writes not visible in the snapshot.
* Runtime tests cover disposable ARM64 24H241 and 25G342 only. On Monterey 12.6.7 the earlier [static trace](https://github.com/sclsj/restic/blob/64021b7fe6e55b51785d1bf17c13ab3049bbd5b3/docs/apfs-replication-investigation.md) is the extent of the evidence. No private ABI is promoted to a supported interface.

## Reproduction and limitations

The [workflow](../.github/workflows/replication-shadow.yml) uses branch-scoped synthetic stages, prior job gates, independent macOS jobs, fail-fast disabled, and artifact capture on failure. The [evidence check](../.github/workflows/replication-shadow-report.yml) regenerates the TSV from the [reducer](../packaging/macos/replication/shadow-report.mjs) on Linux and requires matching tree IDs and rejection of the diagnostic omissions. Numeric text filenames are GitHub job IDs. The chain is reported separately. On a disposable runner with repository access, the original step log can be obtained while retained with `gh api repos/sclsj/restic/actions/jobs/JOB_ID/logs`. To reconstruct the table from the retained evidence run `node packaging/macos/replication/shadow-report.mjs`.

* [First gates](https://github.com/sclsj/restic/actions/runs/52084771425) and [second seed, second build, parallel](https://github.com/sclsj/restic/actions/runs/52085343762). Two early setup jobs across the latter run and the [fork-gap run](https://github.com/sclsj/restic/actions/runs/52085560615) failed because Python on Darwin lacked os.setxattr. They did not produce comparisons. The retries use Darwin libc.
* [Corrected namespace, exclusion, 2 TiB, writers, reduced profiles and parallel scale](https://github.com/sclsj/restic/actions/runs/52085884157). [Fork-owner association](https://github.com/sclsj/restic/actions/runs/52086249215) and [independent descriptor probes](https://github.com/sclsj/restic/actions/runs/52086913906). [Three incremental generations](https://github.com/sclsj/restic/actions/runs/52089179907).
* [Full-size synthetic profiles](https://github.com/sclsj/restic/actions/runs/52088935801) are separate from the reduced short and long cases. No real Mac contents were involved.

**What would change the decision?** A validated contract or a separate affirmative check for unchanged subtrees, plus coverage of every external stream and selection dependency, a durable authenticated index with pruning, and repeated native validation. Without those, retain the guarded walk and forced verification for high assurance. Never let a quiet event window or absent ID alone select a production subtree for reuse.
