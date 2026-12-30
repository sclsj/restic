# Signed Stable 3 candidate on the two full APFS profiles

The [four-method campaign](https://github.com/sclsj/restic/actions/runs/52764784417) passed on disposable ARM64 macOS 26.7.3 runners, build 25G342. Both indexed backups published selectively without fallback. In each job all four methods published the **same root tree ID**, logical byte count, file count, unique new data and tree blob counts and unpacked amount added. Each repository passed `restic check`. The indexed command ran 3.83× and 2.85× as fast as the guarded walk. Treat these as two single-run observations on local storage.

| Profile | Files at B | Guarded walk | Guarded native | Indexed | Forced reread | Native / indexed | Forced / indexed |
|---|---:|---:|---:|---:|---:|---:|---:|
| [Short](https://github.com/sclsj/restic/actions/runs/52764784417/job/163317178141) | 9,065,282 | 25m01s | 35m52s | **6m32s** | 43m57s | 5.49× | 6.73× |
| [Long](https://github.com/sclsj/restic/actions/runs/52764784417/job/163317178215) | 9,268,755 | 27m48s | 34m08s | **9m46s** | 43m19s | 3.49× | 4.43× |

## What actually ran

* [Harness at 2e2181ba](https://github.com/sclsj/restic/tree/2e2181baec5ef2db53c72f47185f3fe7e8ca54b3/packaging/macos/replication/v3-scale) and [workflow](https://github.com/sclsj/restic/blob/2e2181baec5ef2db53c72f47185f3fe7e8ca54b3/.github/workflows/apfs-v3-scale.yml). The [verified v3 artifact](https://github.com/sclsj/restic/actions/runs/52760384298/artifacts/18244659696) supplied the unchanged, ad-hoc signed universal executable for **both the seed and indexed increment**. Each job checked the signature and SHA-256 `a6a6435d42765894cdb281897612d2e24151c26da19a925431ae42556c8b677f`. See [product and build revisions](apfs-indexed-v3-review.md).
* The CLI normally creates a fresh snapshot. Resume changes the parent and native eligibility rules. To compare the identical B, three controls used a separate ARM64 test build at `03297874225adbeff8622083fed6f9f1489b7e67`. Its production sources match the reviewed patch. The [test patch generator](../packaging/macos/replication/v3-scale/pin.py) binds an existing name and UUID, borrows the pre-mounted read-only endpoint and rejects resume. It also initializes native's separate baseline record from the verified signed seed ID, tree, host, path and A UUID before cloning. It leaves the selectors, archiver and publication checks unchanged. The exact diff is in each artifact.
* Each job generated one synthetic tree using the [Stable 2 fixtures](https://github.com/sclsj/restic/tree/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles) on system Data. Each held A and B at restic's canonical read-only mounts and used identical APFS clones of the baseline repository and cache on a separate volume at the same working paths. Indexed, native and walk all used the same seed parent. Forced reread starts from that repository and ignores the parent by design. Each job ran indexed, native, walk and forced in that fixed order. OS cache warmth, background I/O and single-run variability remain uncontrolled.
* Command wall times include startup through exit and publication. Indexed alone includes B creation. Controls verify and borrow B. The source generator, baseline preparation, mutation, cloning, post-backup checks and restores are outside these command times. All commands used four Go processors, a 3 GiB Go memory target, local storage, automatic compression, one filesystem, sparse handling, no scan, no resume, no clone deduplication, no FSEvents or APFS snapshot-diff, and the same selected subtree. No provider or real personal data was involved.
* Before scaling, the [10,003-file pilot](https://github.com/sclsj/restic/actions/runs/52764784417/job/163314327241) passed the same comparisons and seven source witnesses per method. Indexed took 66.877 s versus 2.066 s for walk, 37.598 s for native and 4.099 s for forced. Volume-wide stream processing can dominate small selections.

## Independent checks

The seed had 9,065,232 short or 9,063,932 long files. Short added 52, changed 202 and removed two. Long added 232,340, changed 109,120 and removed 27,517. No expected paths were passed to the backup planner. After indexed publication the verifier selected eight hard-linked names plus ten mutation witnesses on the held B. The other modes restored **the same 18 paths** for the same profile. Each restore used `--verify`, then compared SHA-256, size, mode, ownership, link groups within the sample, xattrs, ACLs, flags, birth and modification times against B. That is 144 path comparisons over 36 distinct selections. Full-tree equality with forced reread is stronger coverage than this sample for detecting disagreement, but all four methods could share a bug. No complete nine-million-file restore or every-extent comparison was performed.

| Profile | A UUID | B UUID | Common published tree | Logical bytes |
|---|---|---|---|---:|
| short | `7DFB0289-A57C-4169-AA08-89816F199840` | `26C65690-0F0F-4193-9379-2AD5A78473A1` | `56d52581aea13688b082955b61e03ed88af80a9fd9f20b1fde82b24d85dcedb0` | 3178152251294 |
| long | `BF42F965-0F32-4579-AD18-0D9F00B0896D` | `18F47830-7D50-4E8E-922D-44BCB6B7543C` | `bd4638de6fa32a8e2f3cb86339bae80f85e32f2514ab5d6ee5e78abe04fdfcf8` | 3178709857125 |

## Costs

CPU is user plus system in seconds. RSS, process I/O, disk-driver I/O and largest observed free-space drop are GiB. Packed additions are MiB. Time and RSS are for the backup process. Process reads and writes are sampled Darwin resource counters at roughly 100 ms, which can miss the tail. Driver counters include other VM activity. The free-space drop includes APFS accounting and other writers and is an estimate of headroom consumed, not a scratch-only measurement. Packed additions measure repository payload, excluding protocol overhead and other objects.

| Profile | Mode | Wall s | CPU s | Peak RSS | Process read | Process write | Driver read | Driver write | Free drop | Packed MiB |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| short | seed | 3361.309 | 3464.5 | 3.34 | 279.52 | 74.23 | 282.90 | 79.08 | 14.19 | 3451.48 |
| short | indexed | 391.741 | 242.9 | 1.27 | 16.41 | 8.29 | 17.06 | 8.98 | 8.69 | 52.66 |
| short | native | 2152.347 | 1683.4 | 1.25 | 37.79 | 0.15 | 39.69 | 1.79 | 0.92 | 52.66 |
| short | walk | 1500.984 | 1195.1 | 1.19 | 12.89 | 0.07 | 13.14 | 0.19 | 0.07 | 52.66 |
| short | forced | 2636.874 | 3195.5 | 1.22 | 270.56 | 0.07 | 271.08 | 0.31 | 0.08 | 52.66 |
| long | seed | 4240.288 | 4432.1 | 3.48 | 287.30 | 94.70 | 291.36 | 99.90 | 14.01 | 2485.01 |
| long | indexed | 586.059 | 500.9 | 1.99 | 43.87 | 12.39 | 44.24 | 12.90 | 10.96 | 1442.76 |
| long | native | 2047.672 | 1701.8 | 1.29 | 50.16 | 2.62 | 51.11 | 3.48 | 1.84 | 1442.76 |
| long | walk | 1667.623 | 1382.1 | 1.18 | 25.75 | 2.59 | 25.96 | 3.03 | 1.53 | 1442.76 |
| long | forced | 2598.683 | 3210.9 | 1.19 | 277.96 | 2.58 | 278.53 | 3.13 | 1.54 | 1442.76 |

Short added 55,218,034 packed bytes per method. Long added 1,512,846,164 packed bytes except for the walk, which reported 36 more packed bytes. Logical additions and tree IDs agreed. The instrumented counters available in the indexed and native CLI output reported zero upstream load calls and four lists with these seeded local caches. Exact wire traffic, syscall open counts, individual physical file reads, separate snapshot creation cost and a full repository-only phase breakdown are unavailable from this signed binary.

| Indexed measurement | Short | Long |
|---|---:|---:|
| Stream bytes | 1,213,524,009 | 15,362,855,031 |
| Stream IDs | 66,921 | 628,463 |
| Directories visited | 230 | 105,080 |
| Files processed directly | 254 | 341,460 |
| Reused directory roots | 26,723 | 47,396 |
| Individually reused leaves | 177,444 | 367,452 |
| Plan s | 184.991 | 212.197 |
| Archive s | 166.649 | 355.641 |
| Install s | 10.406 | 12.976 |
| Index image bytes A | 4,411,801,600 | 4,911,464,448 |
| Index image bytes B | 4,411,801,600 | 4,966,776,832 |

Reused directory counts are subtree roots, excluding descendants. The short command still incurred 1,250,880 summary cache misses and wrote 8.29 GiB at process level. Long incurred 1,200,211 summary misses and wrote 12.39 GiB. The selective filesystem work is real, but full index handling and repository metadata work remain substantial. The next optimization targets are authenticated incremental index maintenance and reuse of trusted subtree summaries. These profiles had zero resource-fork watches, so they say little about a volume with scattered forks. Retain the opt-in scope and the build gate. The [continuity results](apfs-indexed-data.md#completed-chains-and-a-further-interruption-on-30-december) cover repeated commits separately. Monterey 12.6.7 remains unqualified.

## Reproduce and audit

On the research branch only, the workflow runs on a push touching its workflow or driver paths. It requires the pinned artifact to remain downloadable. If expired, a rebuilt executable requires a new digest and a separately identified experiment. The [short artifact](https://github.com/sclsj/restic/actions/runs/52764784417/artifacts/18262146736) and [long artifact](https://github.com/sclsj/restic/actions/runs/52764784417/artifacts/18262414727) contain the job log, command logs, the control diff and results. The retained [short](apfs-v3-short.jsonl) and [long](apfs-v3-long.jsonl) records omit only periodic RUNNING events from the respective results files. All 28 retained records per profile matched the corresponding archived job log. [Selected CLI lines](apfs-v3-profile-output.txt) include phase and cache counters, native comparison evidence, source IDs and sample outcomes.
