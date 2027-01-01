# Stable 3 signed candidate on the full short and long profiles

**Indexed replication matched forced reread and was the fastest incremental method on both full profiles.** It saved 21m46s on short and 19m14s on long compared with the guarded walk. Each method published exactly the same root tree and logical byte count within each profile. No fallback occurred. The pilot shows why the guarded walk should remain the default. See the [v3 strategy decision and counterexamples](apfs-v3-strategies.md).

| Profile | Files at B | Guarded walk | Guarded native | Indexed | Forced reread | Walk / indexed | Native / indexed | Forced / indexed |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| [pilot](https://github.com/sclsj/restic/actions/runs/53131084393/job/164527531412) | 10,003 | 0m02s | 0m36s | 1m01s | 0m04s | 0.03× | 0.59× | 0.06× |
| [short](https://github.com/sclsj/restic/actions/runs/53131084393/job/164529069654) | 9,065,282 | 27m03s | 30m21s | 5m17s | 44m02s | 5.12× | 5.75× | 8.34× |
| [long](https://github.com/sclsj/restic/actions/runs/53131084393/job/164529069632) | 9,268,755 | 28m57s | 36m12s | 9m43s | 42m10s | 2.98× | 3.73× | 4.34× |

The pilot took 1.548 s for walk, 35.966 s for native, 61.452 s for indexed and 3.562 s for forced. Indexed processed four files directly but spent 43.787 s planning. A small selection can still require an expensive volume-wide replication stream. Only the full jobs used the synthetic nine-million-file forests. The pilot imports the short generator's settings before creating its own tiny fixture, so ignore its preliminary PROFILE line.

## Benchmark identity and fairness

The [campaign](https://github.com/sclsj/restic/actions/runs/53131084393) ran on fresh ARM64 macOS 26.7.3 hosted runners, build 25G342. We used the [signed Monterey-review package](https://github.com/sclsj/restic/actions/runs/53117883148/artifacts/18393172668) for each seed, indexed increment, snapshot listing, check and restore. The [driver](https://github.com/sclsj/restic/tree/2fbae02f7335787063a243ec264a5a35701e5e8c/packaging/macos/replication/v3-scale) verified the archive, receipts, checksums, code signature and executable SHA-256 `a2fb6eccaabb671b7b1129e7e8fbd0b79309f71a3221aa2977d42d9dfd94429b`. This is the same ad-hoc signed executable used in the [Monterey review](apfs-v3-monterey-review.md). The [previous scale campaign](apfs-indexed-v3-scale.md) tested an earlier binary.

The three control backups used a separate ARM64 build from [the exact product source](https://github.com/sclsj/restic/tree/439935c86b23545b6b6c056311e01d26e96df69b) with a [test-only patch](../packaging/macos/replication/v3-scale/pin.py). The ordinary signed CLI creates a fresh snapshot each time. The patch lets the controls borrow the identical read-only endpoint by name and UUID without entering resume mode. It also binds native's baseline record to the original seed without publishing another snapshot. Each artifact includes the control diff. No method receives the expected changes.

Each job builds one [synthetic source](https://github.com/sclsj/restic/tree/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles) on system Data, holds A, mutates the tree and holds B. The repository and cache are APFS clones of a common seeded pair on a separate local volume, rotated through fixed paths. Incrementals use the identical parent. Forced starts from the same repository and ignores the parent. All use four Go processors, a 3 GiB Go memory target, automatic compression, sparse handling, one filesystem, no scan, no resume, no clone shortcut and no event replay. The short profile adds 52 paths, changes 202 and removes two. Long adds 232,340, changes 109,120 and removes 27,517.

The timers cover CLI launch through publication and exit. Indexed pays for B capture. Native, walk and forced validate and borrow B. The order was indexed, native, walk, forced. Source creation, mutation, repository cloning, independent checks and restores are timed separately or outside these command measurements. This is a single run per profile on local storage. Filesystem caches, concurrent system activity and execution order can affect the result. There is no whole-Mac, Monterey or provider speed claim.

## Correctness and scope

| Profile | A UUID | B UUID | Common root tree | Logical bytes |
|---|---|---|---|---:|
| pilot | `F76798C2-DA1D-473F-9A07-8E65C304AC7F` | `AD40A20A-4DE7-4205-AA23-5DC4F9887985` | `1a71db59b6edba1e1f1849fdc86f95cebc5e5fc51cd8e15fc198616fbe6bc36d` | 20,020 |
| short | `EC384FF6-3C7D-4EBD-A8E0-E2EF07821232` | `65491A7C-A489-4B50-8172-BBF8F0AE63D7` | `36a51679b3e464428809f2831e6b6c650f0dbab5b20a6ec778dcf6285f617b8e` | 3,178,152,251,294 |
| long | `A7C42C7A-F1E8-4CD8-9214-9161AC2133E9` | `5D67D03D-5A45-45E4-9E2F-0DC0C32A1BB9` | `c29c23bac6e0156a67f7aa5a5551c53cb72ef618884081af3a19e7f917ce038f` | 3,178,709,857,125 |

The job compared each complete published tree with forced reread, required the intended parent, file count and logical byte count, rejected fallback and ran `restic check` per repository. Within each profile the four results also agree on the number of new data blobs, new tree blobs and unpacked bytes added. Packed additions matched exactly on short and varied by at most 72 bytes on long.

The independent [witness check](../packaging/macos/replication/bounded-profiles/verify.py) restored the same 18 names per full profile per method after publication, covering eight hard-linked names and ten mutation witnesses. All **144 full-profile path comparisons** matched the frozen source for hashes, size, mode, owner, group, hard-link equivalence within the sample, flags, ACLs, xattrs, birth time and mtime. The pilot adds seven names per method. These are sampled restores. We did not restore every file in either large profile, compare every sparse extent or rule out a bug common to all four methods. Separate [adversarial tests](apfs-v3-strategies.md#same-workload-with-the-three-candidate-methods) restore all files in a small source with mapped, held, SQLite and punched sparse writes.

## Costs

Wall and CPU (user plus system) are seconds. RSS, read, write and free-space measurements are GiB. Packed additions are MiB. Process I/O uses Darwin disk counters sampled approximately every 100 ms and can miss the tail. Driver I/O covers the entire machine, including other writers. Peak free-space drop includes APFS accounting, cache and repository growth, and concurrent activity. It is an estimate of headroom consumed. Values shown as 0.000 may be positive before rounding.

| Profile | Method | Wall s | CPU s | Peak RSS | Process read | Process write | Driver read | Driver write | Free drop | Packed MiB |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| pilot | seed | 7.225 | 3.5 | 0.129 | 0.040 | 0.017 | 0.089 | 0.051 | 0.018 | 1.366 |
| pilot | indexed | 61.452 | 12.5 | 0.093 | 0.882 | 0.007 | 1.050 | 0.072 | 0.065 | 0.024 |
| pilot | native | 35.966 | 11.5 | 0.117 | 0.800 | 0.004 | 0.850 | 0.063 | 0.035 | 0.024 |
| pilot | walk | 1.548 | 1.3 | 0.093 | 0.008 | 0.000 | 0.026 | 0.003 | 0.002 | 0.024 |
| pilot | forced | 3.562 | 2.5 | 0.114 | 0.039 | 0.000 | 0.056 | 0.009 | 0.011 | 0.024 |
| short | seed | 3831.676 | 3965.3 | 3.495 | 279.991 | 74.375 | 283.285 | 78.917 | 14.068 | 3457.761 |
| short | indexed | 316.790 | 207.9 | 1.315 | 16.149 | 8.293 | 17.013 | 9.087 | 8.706 | 58.134 |
| short | native | 1820.999 | 1416.2 | 1.220 | 37.970 | 0.136 | 39.214 | 0.983 | 0.624 | 58.134 |
| short | walk | 1623.227 | 1263.1 | 1.215 | 13.117 | 0.085 | 14.285 | 1.136 | 0.823 | 58.134 |
| short | forced | 2642.200 | 3196.7 | 1.256 | 270.702 | 0.093 | 271.208 | 0.331 | 0.107 | 58.134 |
| long | seed | 4712.477 | 4650.5 | 3.551 | 287.220 | 94.985 | 291.485 | 101.535 | 14.268 | 2480.291 |
| long | indexed | 583.065 | 486.7 | 1.988 | 43.806 | 12.380 | 43.931 | 12.862 | 10.972 | 1445.564 |
| long | native | 2172.208 | 1740.5 | 1.231 | 50.074 | 2.732 | 50.456 | 3.207 | 1.685 | 1445.564 |
| long | walk | 1736.705 | 1421.9 | 1.225 | 25.735 | 2.602 | 26.098 | 3.076 | 1.546 | 1445.564 |
| long | forced | 2529.612 | 3113.4 | 1.143 | 277.914 | 2.595 | 278.246 | 3.073 | 1.539 | 1445.564 |

Indexed used less CPU than the walk, but more process reads, writes, peak RAM and working space on both full profiles. Its final index image was 4.11 GiB on short and 4.65 GiB on long. Budget separately for the old and replacement images, working database, repository caches and snapshots. The seed cost includes reading all selected content and constructing the index in that pass.

| Profile | Method | Plan s | Archive s | Install s | Dirs visited | Files processed directly | Reused subtree roots | Reused leaves | Stream IDs | Stream bytes | Image bytes |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| pilot | seed | 0.067 | 1.824 | 0.050 | 101 | 10,002 | 0 | 0 | — | — | 2,097,152 |
| pilot | indexed | 43.787 | 0.542 | 0.164 | 4 | 4 | 97 | 300 | 308 | 94,803,521 | 2,097,152 |
| short | seed | 0.042 | 3808.632 | 11.091 | 1,315,247 | 9,065,232 | 0 | 0 | — | — | 4,408,377,344 |
| short | indexed | 152.727 | 146.011 | 8.606 | 230 | 254 | 26,723 | 177,444 | 67,804 | 907,920,338 | 4,408,377,344 |
| long | seed | 0.041 | 4669.719 | 15.947 | 1,306,192 | 9,063,932 | 0 | 0 | — | — | 4,916,297,728 |
| long | indexed | 224.306 | 341.766 | 11.434 | 105,080 | 341,460 | 47,396 | 367,452 | 644,345 | 15,352,140,496 | 4,994,809,856 |

The three reported phases exclude some startup, snapshot and repository overhead. The signed CLI does not isolate snapshot acquisition, discovery, mapping work and repository operations individually. File counts describe planner and archiver work, not system calls or physical file reads. The volume stream includes background changes. Both large profiles had zero fork watches. Indexed still recorded 1,250,880 and 1,200,211 summary misses respectively. Avoiding most source traversal leaves substantial index and repository metadata work. The available upstream counters reported zero loads and four lists for both indexed increments and both native increments. Packed additions measure repository payload. No wire-traffic claim is possible on this local backend.

| Profile | Method | Witnesses | Restore, verify and cleanup s | Repository check s |
|---|---|---:|---:|---:|
| pilot | indexed | 7 | 1.07 | 0.90 |
| pilot | native | 7 | 1.01 | 0.94 |
| pilot | walk | 7 | 0.83 | 0.81 |
| pilot | forced | 7 | 0.90 | 0.85 |
| short | indexed | 18 | 11.21 | 59.07 |
| short | native | 18 | 13.97 | 62.58 |
| short | walk | 18 | 15.38 | 84.73 |
| short | forced | 18 | 12.29 | 87.17 |
| long | indexed | 18 | 11.06 | 79.70 |
| long | native | 18 | 11.12 | 80.75 |
| long | walk | 18 | 9.39 | 59.92 |
| long | forced | 18 | 10.85 | 75.56 |

## Reproduction and retained records

Use the [pinned workflow](https://github.com/sclsj/restic/blob/2fbae02f7335787063a243ec264a5a35701e5e8c/.github/workflows/apfs-v3-scale.yml) on the research branch. A push touching its workflow or scale driver triggers the small gate, then two independent six-hour jobs. Reproduction requires the exact signed package while its artifact is retained. A rebuilt package must be identified separately. The runner generated synthetic bytes only. No private stream was uploaded.

All 84 retained JSON lines matched both the archived job output and the uploaded benchmark logs. Only periodic RUNNING entries are omitted. The [selected command output](apfs-v3-current-output.txt) preserves source IDs, mode, phases, generator validation, native counts, verification and cache statistics.

* [pilot records](apfs-v3-current-pilot.jsonl) ([archive](https://github.com/sclsj/restic/actions/runs/53131084393/artifacts/18398094545))
* [short records](apfs-v3-current-short.jsonl) ([archive](https://github.com/sclsj/restic/actions/runs/53131084393/artifacts/18407742487))
* [long records](apfs-v3-current-long.jsonl) ([archive](https://github.com/sclsj/restic/actions/runs/53131084393/artifacts/18409381315))
