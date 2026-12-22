# Incremental backups from an older macOS Data snapshot

The biggest speedup came **after** the first migration, when restic could
skip clean directories. With 900 edits among nine million small files,
the new parent scan took 887 seconds. Certified device history took 157
seconds with the APFS metadata cache and 117 seconds without it. With a
million metadata changes across every leaf directory, the parent scan
finished in 692 seconds and the same history modes took 891 and 940 seconds.

These are single trials. Small timing differences can reflect snapshot
creation, filesystem caches, background events or runner load. In particular,
the 403-second certified run and 417-second parent scan in the mixed case
are close. They do not establish a general winner for high churn.

## Reading the results

- The old executable was built from [17b0bfbd](https://github.com/sclsj/restic/commit/17b0bfbd58a2d629b47bff18da7535883ce5f36a).
  Each runner used it to initialize and back up its own encrypted local
  repository. The new executable uses the production code of
  [8ab01531](https://github.com/sclsj/restic/commit/8ab015313bb48039782500eb6880787779691932).
  The benchmark branch adds tests and automation. No cloud accounts,
  existing backups or personal data are involved.
- [The matrix](https://github.com/sclsj/restic/actions/runs/50974266994)
  and [append trial](https://github.com/sclsj/restic/actions/runs/51027575681)
  run on separate disposable ARM64 Macs with three CPUs, 7 GiB RAM and real APFS snapshots. The
  executable receives a 3 GiB Go memory target. The CLI runs with
  `--no-scan` and one filesystem, selecting only a synthetic directory
  directly under the Data root. The fixtures leave Time Machine and cloud
  exclusion handling off. The trial measures local work and packed bytes.
  Box latency, throttling, retries and VPN throughput are outside its scope.
- Wall time starts at process launch and includes repository startup, index
  loading, APFS snapshot work, planning and publication. CPU seconds sum
  user and system time from macOS wait4. One fully occupied core is 100%.
  RSS is the per-command peak, excluding the fixture generator, verification
  processes and macOS filesystem services. Packed MiB uses the snapshot's
  `data_added_packed`. The [CSV](legacy-matrix.csv) keeps the actual order,
  split CPU times, disk samples, parent and subtree IDs, and check type.
- The old process writes the real version 4 journal. A hard link keeps its
  inode available after the old process removes its own pathname. The auditor
  borrows a read-only mount of the recorded snapshot. All five audits matched
  every selected regular file. The audit checks metadata and journal layout.
  The separate test verifier checks archived content.
- Each measured incremental starts with an isolated APFS copy-on-write copy
  of the repository and cache at the same paths. The workload stays fixed
  within a scenario. Mode order rotates between scenarios. The OS page cache
  and events outside the fixture can still vary.
- Each backup must publish the expected file count. Every incremental must
  also name the expected parent. The offline audit publishes nothing. The verifier walks
  each distinct fixture subtree for the current phase. It reconstructs every
  small file's name, bytes, permissions and test xattr, and hashes each
  dense source range using stored blob lengths. It also restores two sample
  directories per backup with verification. All backups run a structural
  check. Old full, historical and certified runs additionally read all packs.
  The tests compare the fixture subtree because the Data root's metadata can
  change independently. The clone trial may legitimately split content at
  different boundaries and receives its own verification.

## Modes

| Mode | Parent and behavior |
| --- | --- |
| `old-full` | Old binary, no parent, writes a v4 WAL. |
| `audit` | New offline comparison of the old WAL and its original APFS source. |
| `certify` | Before edits, bootstrap against the old parent to establish a trusted baseline. The fixture subtree must remain identical. |
| `old-scan`, `new-scan` | Ordinary old or new parent traversal against the old full backup after edits. |
| `bootstrap` | New strict per-file metadata checks against the old parent, walking every directory. |
| `historical` | Same walk with historical device events forcing additional rereads. The old WAL never authorizes a directory skip. |
| `certified` | First incremental after the separate clean certification, using device history and the APFS metadata cache. |
| `certified-plain` | Same certified parent with the APFS metadata cache disabled. Both certified runs request a 512 MiB index cache, as does certification. |
| `reread` | New FSEvents mode facing an old parent with no baseline or bootstrap. The CLI confirmed a full read fallback. |
| `clone` | New ordinary scan with clone handling enabled. The old full and other modes have it disabled. |

The certified results assume the baseline already exists. Add the cost of
certification if doing a separate preparatory run. A first bootstrap that
itself saves changes can establish the next baseline in the same pass.

## Workloads and interpretation

Each small file starts with 32 deterministic bytes. Each group contains
100 leaf directories of 100 files each. Eight dense files contain seeded
pseudorandom data. The harness sizes the payload against free space and
reserves room for the WAL, encrypted copies, mutations and verification.

- **Minimal edits** rewrite one file per 10,000 and restore its original
  modification time. Only 1% of leaf directories change. Historical bootstrap
  reused 7,185 fewer files than plain bootstrap and took 25% longer. The
  first cached certified run saw 89,100 summary misses and zero summary
  hits. The uncached result does not predict a later run with warm summaries.
- **Metadata changes** alternate chmod and xattr updates for 25 files in every
  leaf. History grouping widened invalidation. Historical bootstrap reused
  71,700 of the 3,000,008 files eligible under plain bootstrap.
- **Mixed churn** changes 40% of small paths. Each group changes 20 complete
  leaves and 25 files in every other leaf. The five operations are a same-size
  rewrite with restored mtime, an append, a rename, a replacement under a
  new name, and a truncation. Historical bootstrap reused only 19,800 files.
  Device history grouped paths 35 times. Never interpret the grouped count
  as the number of changed files.
- **Scattered writes and appends** overwrite one MiB every four MiB on four
  large files and append 25% to four more. The 2.76 GiB of application writes
  added 5.44 GiB packed in ordinary mode and 5.91 GiB with clone handling.
  The latter changed chunk boundaries relative to an old non-clone parent.
- **Append only** grows each dense file by 25% without changing any small file.
  The source grew from 30 to 37.5 GiB. Every mode added 7,689.1 MiB packed,
  about 9.1 MiB above the 7,680 MiB append. CPU time stayed between 207
  and 231 seconds across the six incremental modes.

## Reproduction

The [workflow](../.github/workflows/legacy-matrix.yml) is restricted to the
benchmark branch and changes to its three benchmark files. A qualifying
push runs the small pilot by default. Include `[large-matrix]` in the commit
message for the four main scenarios, or `[append]` for the dedicated append
trial. The [driver](../packaging/macos/legacy-matrix.py) requires an
ephemeral privileged runner and [the verifier](../internal/archiver/legacy_matrix_darwin_test.go).
Never point this benchmark at a personal repository or source volume.

## Measurements

### [Minimal edits](https://github.com/sclsj/restic/actions/runs/50974266994/job/157366877492)

9,000,000 small files plus 8.56 GiB in eight large files.
The mutation touched 900 paths. The old WAL used 4,643.7 MiB.
The runner started with 93.39 GiB free. The lowest free space sampled at a command boundary was 27.47 GiB.

| Mode | Wall s | CPU s | CPU % | Peak RSS MiB | Packed MiB | Bootstrap reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `old-full` | 1,911.46 | 2,859.61 | 149.6 | 2,050.0 | 10,193.457 | — |
| `audit` | 787.24 | 670.89 | 85.2 | 712.5 | — | — |
| `certify` | 908.03 | 875.58 | 96.4 | 1,033.2 | 0.000 | 9,000,008 |
| `old-scan` | 858.75 | 827.22 | 96.3 | 1,094.1 | 9.469 | — |
| `new-scan` | 887.41 | 847.58 | 95.5 | 1,053.6 | 9.469 | — |
| `bootstrap` | 807.74 | 779.26 | 96.5 | 1,059.9 | 9.469 | 8,999,108 |
| `historical` | 1,011.05 | 995.05 | 98.4 | 1,024.5 | 9.469 | 8,991,923 |
| `certified` | 156.85 | 128.59 | 82.0 | 802.7 | 9.469 | — |
| `certified-plain` | 117.20 | 94.33 | 80.5 | 802.3 | 9.469 | — |

### [Metadata changes](https://github.com/sclsj/restic/actions/runs/50974266994/job/157366877524)

4,000,000 small files plus 19.00 GiB in eight large files.
The mutation touched 1,000,000 paths. The old WAL used 2,062.3 MiB.
The runner started with 93.39 GiB free. The lowest free space sampled at a command boundary was 31.10 GiB.

| Mode | Wall s | CPU s | CPU % | Peak RSS MiB | Packed MiB | Bootstrap reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `old-full` | 986.80 | 1,460.52 | 148.0 | 1,149.2 | 20,092.693 | — |
| `audit` | 332.10 | 278.07 | 83.7 | 371.9 | — | — |
| `certify` | 410.72 | 352.77 | 85.9 | 715.0 | 0.000 | 4,000,008 |
| `old-scan` | 667.68 | 715.51 | 107.2 | 689.0 | 234.221 | — |
| `new-scan` | 691.60 | 731.42 | 105.8 | 663.2 | 234.221 | — |
| `bootstrap` | 624.23 | 662.08 | 106.1 | 641.3 | 234.221 | 3,000,008 |
| `historical` | 888.99 | 1,186.12 | 133.4 | 664.6 | 234.221 | 71,700 |
| `certified` | 891.11 | 1,146.17 | 128.6 | 501.6 | 234.221 | — |
| `certified-plain` | 939.58 | 1,205.67 | 128.3 | 501.3 | 234.221 | — |
| `reread` | 1,118.03 | 1,445.18 | 129.3 | 636.1 | 234.221 | — |

### [Mixed churn](https://github.com/sclsj/restic/actions/runs/50974266994/job/157366877352)

3,000,000 small files plus 16.00 GiB in eight large files.
The mutation touched 1,200,000 paths. The old WAL used 1,546.8 MiB.
The runner started with 93.38 GiB free. The lowest free space sampled at a command boundary was 37.58 GiB.

| Mode | Wall s | CPU s | CPU % | Peak RSS MiB | Packed MiB | Bootstrap reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `old-full` | 396.66 | 635.17 | 160.1 | 939.3 | 16,861.488 | — |
| `audit` | 178.44 | 154.06 | 86.3 | 206.1 | — | — |
| `certify` | 199.71 | 180.88 | 90.6 | 573.7 | 0.000 | 3,000,008 |
| `old-scan` | 466.17 | 527.30 | 113.1 | 813.2 | 263.082 | — |
| `new-scan` | 417.06 | 474.04 | 113.7 | 795.8 | 263.082 | — |
| `bootstrap` | 495.77 | 564.81 | 113.9 | 788.0 | 263.082 | 1,800,008 |
| `historical` | 443.39 | 566.38 | 127.7 | 890.9 | 263.082 | 19,800 |
| `certified` | 402.50 | 530.33 | 131.8 | 768.2 | 263.082 | — |
| `certified-plain` | 438.70 | 570.70 | 130.1 | 823.3 | 263.082 | — |
| `reread` | 737.35 | 964.95 | 130.9 | 769.0 | 263.082 | — |

### [Scattered writes and appends](https://github.com/sclsj/restic/actions/runs/50974266994/job/157366877490)

500,000 small files plus 11.03 GiB in eight large files.
The mutation touched 8 paths. The old WAL used 258.2 MiB.
The runner started with 93.40 GiB free. The lowest free space sampled at a command boundary was 57.18 GiB.

| Mode | Wall s | CPU s | CPU % | Peak RSS MiB | Packed MiB | Bootstrap reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `old-full` | 199.93 | 256.42 | 128.3 | 384.4 | 11,376.482 | — |
| `audit` | 39.58 | 33.75 | 85.3 | 78.9 | — | — |
| `certify` | 67.40 | 45.33 | 67.3 | 236.9 | 0.000 | 500,008 |
| `old-scan` | 101.86 | 129.82 | 127.4 | 267.0 | 5,571.663 | — |
| `new-scan` | 92.68 | 128.01 | 138.1 | 247.4 | 5,571.663 | — |
| `bootstrap` | 95.09 | 129.29 | 136.0 | 266.8 | 5,571.663 | 500,000 |
| `historical` | 113.57 | 134.39 | 118.3 | 279.6 | 5,571.663 | 494,208 |
| `certified` | 49.99 | 89.37 | 178.8 | 273.6 | 5,571.663 | — |
| `certified-plain` | 54.90 | 88.52 | 161.2 | 279.0 | 5,571.663 | — |
| `clone` | 103.00 | 129.01 | 125.3 | 257.0 | 6,053.057 | — |

### [Append only](https://github.com/sclsj/restic/actions/runs/51027575681/job/157543041049)

250,000 small files plus 30.00 GiB in eight large files.
The mutation touched 8 paths. The old WAL used 130.1 MiB.
The runner started with 93.39 GiB free. The lowest free space sampled at a command boundary was 14.16 GiB.

| Mode | Wall s | CPU s | CPU % | Peak RSS MiB | Packed MiB | Bootstrap reuse |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `old-full` | 204.87 | 354.41 | 173.0 | 259.0 | 30,762.749 | — |
| `audit` | 16.69 | 13.62 | 81.6 | 58.0 | — | — |
| `certify` | 26.22 | 16.41 | 62.6 | 160.7 | 0.000 | 250,008 |
| `old-scan` | 135.74 | 209.11 | 154.1 | 255.3 | 7,689.102 | — |
| `new-scan` | 117.25 | 217.27 | 185.3 | 257.3 | 7,689.102 | — |
| `bootstrap` | 136.45 | 220.11 | 161.3 | 261.2 | 7,689.102 | 250,000 |
| `historical` | 135.54 | 219.08 | 161.6 | 291.2 | 7,689.102 | 245,721 |
| `certified` | 103.68 | 207.22 | 199.9 | 269.3 | 7,689.102 | — |
| `certified-plain` | 135.84 | 230.13 | 169.4 | 280.9 | 7,689.102 | — |
