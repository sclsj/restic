# Native APFS IDs without a full metadata walk

[Hosted run 52507509662](https://github.com/sclsj/restic/actions/runs/52507509662) · [test revision b28058ab](https://github.com/sclsj/restic/commit/b28058ab3600634afd35528abcff1305fc2d641d) · ARM64 macOS 26.7.3 (25G342)

**Indexed native matched the stock-style control on both full profiles and on the 722-operation fixture. Both missed the same 26 changed files on the latter.** The native-only proposal containing stale files was withheld. Both full profiles matched the forced root without fallback. These results demonstrate a fast candidate on this workload. They cannot guarantee stock parity for new workloads or builds.

## Comparison

| Method | [Short, 9,065,282 names](https://github.com/sclsj/restic/actions/runs/52507509662/job/162468058412) | [Long, 9,268,755 names](https://github.com/sclsj/restic/actions/runs/52507509662/job/162468058399) | Missed paths on [mutation](https://github.com/sclsj/restic/actions/runs/52507509662/job/162444652252) |
|---|---:|---:|---:|
| Indexed native, excluding forced verification | **3m18s** | **5m48s** | **26** |
| Stock-style metadata walk | 39m03s | 40m57s | 26 |
| Guarded native with walk | 40m45s | 50m41s | 0 |
| Forced reread | 63m51s | 65m46s | Reference |
| Indexed native plus required forced archive | 67m09s | 71m35s | Candidate withheld |
| Indexed replication, excluding forced verification, earlier profile run | 2m29s | 9m38s | 0 |
| Guarded walk, earlier profile run | 34m19s | 37m21s | 0 |

Times are summed measured stages, rounded to seconds. Each new profile used one immutable pair, a common full seed and separate local copies of its repository. The stock-style control is the fork's `legacy-stat` decision logic with the generation check disabled. It uses the fork’s archiver. The comparison charges native discovery once to each native method even though they share the same ID pages. The last two timing rows come from a [separate run](apfs-indexed-bounds-and-ranges.md) with the same synthetic distributions on other VMs. All mutation counts in the table are from the new mutation job. Runner performance, ordering and filesystem cache state can affect timings. No head-to-head speed advantage over replication is established.

## What the test does

The [branch-only workflow](../.github/workflows/native-index-only.yml) applies a [test overlay](../packaging/macos/replication/native-only/prepare.py) on disposable runners. The ordinary full archive seeds the authenticated reverse index. The candidate queries APFS native snapshot differences, looks up each ID in the index, marks matching names and their ancestors, lists affected directories and reads selected files. It inherits unvisited entries from the baseline. The test omits the unconditional xattr watch loop to isolate native selection. No FSEvents, replication records or expected changed-path list feed that selection. The archived tree audit remains enabled. This is a research test and adds no shipping CLI mode.

The [10,003-file pilot](https://github.com/sclsj/restic/actions/runs/52507509662/job/162444651750) passed. The separate mutation job added 8,192 quiet files across 128 directories to the original fixture. Its native-only proposal came first. The job compared its exact tree and per-path differences to a forced archive and to the legacy control. The ordinary replication candidate and both guarded modes also ran. The stale native-only tree did not become a published snapshot. Green status here means the diagnostic completed. It does not imply every method was correct.

In that job the native candidate visited 698 directories and reused 195. Its 26 differences were 24 mapped writes, the detached mapping at `control-gap/data` and SQLite `db-shm`. It captured the SQLite WAL and all five hole punches. All 26 affected paths had different source bytes without changes in inode, size, mtime or ctime, and no direct native ID. Replication covered all 26. Native-only took 586 ms through construction of the withheld tree, excluding publication and durable index commit. The stock-style archive took 907 ms. The following names were logged by both native-only and legacy controls.

```text
/src/control-gap/data
/src/map-fresh-detached-active-0/data
/src/map-fresh-detached-active-32769/data
/src/map-fresh-detached-reader-0/data
/src/map-fresh-detached-reader-32769/data
/src/map-fresh-detached-readonly-0/data
/src/map-fresh-detached-readonly-32769/data
/src/map-fresh-fd-active-0/data
/src/map-fresh-fd-active-32769/data
/src/map-fresh-fd-reader-0/data
/src/map-fresh-fd-reader-32769/data
/src/map-fresh-fd-readonly-0/data
/src/map-fresh-fd-readonly-32769/data
/src/map-hot-detached-active-0/data
/src/map-hot-detached-active-32769/data
/src/map-hot-detached-reader-0/data
/src/map-hot-detached-reader-32769/data
/src/map-hot-detached-readonly-0/data
/src/map-hot-detached-readonly-32769/data
/src/map-hot-fd-active-0/data
/src/map-hot-fd-active-32769/data
/src/map-hot-fd-reader-0/data
/src/map-hot-fd-reader-32769/data
/src/map-hot-fd-readonly-0/data
/src/map-hot-fd-readonly-32769/data
/src/sqlite/db-shm
```

## Full profile detail

| Indexed native | Short | Long |
|---|---:|---:|
| Full seed with index, s | 5,108.554 | 3,564.779 |
| Shared snapshot B preparation, s | 2.902 | 0.609 |
| Recover working index, s | 8.720 | 8.343 |
| Native ID discovery, s | 158.004 | 139.070 |
| Plan, s | 0.072 | 1.915 |
| Archive and tree audit, s | 24.999 | 191.319 |
| Publish and reload, s | 0.039 | 0.016 |
| Commit and seal, s | 6.298 | 7.692 |
| Total excluding forced check, s | 198.133 | 348.355 |
| CPU, s | 71.794 | 277.276 |
| Native IDs / pages | 426 / 1 | 513,457 / 514 |
| Marked paths | 424 | 186,903 |
| Reused directories | 26,723 | 47,396 |
| Opens, indexed / legacy | 484 / 10,693,343 | 469,273 / 10,966,589 |
| File starts, same in both | 254 | 341,460 |
| Process reads / writes, GB | 11.365 / 3.692 | 27.681 / 7.315 |
| VM driver reads / writes, GB | 11.569 / 3.871 | 27.906 / 7.795 |
| Archive backend sent / received, MB | 52.23 / 33.31 | 1,545.18 / 178.20 |
| B index, GB | 3.622 | 4.057 |
| Cumulative process peak RSS, GB | 3.797 | 3.761 |

In each profile the four complete roots agreed. The indexed snapshot could be published only after forced equality. Each of the four published snapshots passed repository checks and a restore of the same 18 selected paths against frozen B, including bytes, hard links, ownership, permissions, ACLs, flags, xattrs, creation and modification times. This is sampled restore coverage. The large profiles had zero baseline xattr watches. A fuller selection, changed exclusions, multi-generation behavior and ARM64 Monterey still need separate qualification.

The profile logs call indexed native `indexed` and guarded native `native`. In the mutation log, `native-only` means the withheld proposal and `indexed` means replication. The profile sums omit seed, snapshot preparation, driver setup, repository checks and restores. Backend traffic is for archive creation before final indexed publication. RSS includes earlier seed activity. VM totals include unrelated traffic. Decimal units are used. For evidence see the four linked jobs and their run artifacts.
