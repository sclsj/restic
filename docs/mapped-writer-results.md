# APFS change discovery with active writable mappings

On disposable arm64 macOS 15.8.3 and 26.7.3 runners, the two frozen views of a mapped file could contain different bytes with identical inode, size, mtime, ctime and nonzero ATTR_CMN_GEN_COUNT. Neither native snapshot diff nor a metadata-only parent traversal detected these writes consistently. Treat equal counters as insufficient evidence of identical contents in this case.

## Reproducing the observations

The [matched writer run](https://github.com/sclsj/restic/actions/runs/51283307734) used commit `1bdcd213` on `test/native-map-coverage`. The [previous paired run](https://github.com/sclsj/restic/actions/runs/51281784913) measured the native controls with the same setup isolation. The small experimental workflow uses a test-only Go overlay and two real frozen APFS endpoints per trial. Keep it on disposable hosted Macs. Source creation, mounts, archive work and independent hash checks are outside the acquisition timer.

Each runner executes four cases. The first leaves writers active, the second waits ten seconds before the second snapshot, the third repeatedly changes a mapped file while committing SQLite transactions, and the fourth closes all long-lived writers before taking the second snapshot. The open cases have 23 file paths apiece including unchanged controls and a hard-link alias. The older and newer APFS views are mounted read-only. Each archive starts with its own copy of the same seeded repository. File payloads in the resulting tree are checked against hashes of the frozen newer source. An additional comparison checks the entire root against a forced reread. A green experiment job indicates that the measurement and its forced control succeeded. The negative controls intentionally report stale bytes.

The replay starts at the fork's conservative Data-volume event boundary computed before the older snapshot. Setup creates the fixtures and then emits unrelated events outside the selected source until the device history advances beyond a marker. All eight final boundaries passed the marker. A second diagnostic uses only events newer than the marker. This distinction matters because [the preliminary experiment](https://github.com/sclsj/restic/actions/runs/51280436593) reported full replay coverage even for quiet files due to earlier setup activity.

## Results

All eight final native acquisitions resolved every ID and selected directory pruning. No native measurement here includes a full-walk or full-reread fallback. In all six trials with active writers, the numbers below were identical for each method. All methods matched the forced control when the long-lived writers were closed.

| Method | Stale paths per open trial | Matching root trees out of 8 |
|---|---:|---:|
| Device history only | 13 | 2 |
| Ordinary parent walk | 9 | 2 |
| Native snapshot diff only | 7 | 2 |
| Device history plus open writable descriptors | 5 | 2 |
| Native diff plus writable mappings | 1 | 2 |
| Device history plus writable descriptors and mappings | 0 | 8 |
| Native diff plus mappings and device history | 0 | 8 |
| Native diff plus a live-generation check on each fixture file | 0 | 8 |
| Native diff plus a physical-layout check on each fixture file | 0 | 8 |

The seven stale native paths were six mapped data files and SQLite shared memory. The raw native stream also omitted two names for a changed hard-linked inode, which restic reread because of its hard-link handling. SQLite WAL bytes were captured by native diff here. A stale shared-memory file alone does not establish loss of committed transactions.

| Change acquisition | Median | Range |
|---|---:|---:|
| Whole Data native enumeration, path resolution and index | 31.544 s | 22.286–48.349 s |
| Device history replay and index | 34.43 ms | 26.96–46.44 ms |
| Replay plus two writer samples, alias resolution and a second index | 53.83 ms | 37.57–58.98 ms |

These are comparisons on short windows with small synthetic writer sets. The native operation examines the host volume, while replay cost depends on retained activity. The last line sums measured components for each individual trial before taking the median. It excludes IPC between the fixture and test program and the fixture-only filtering of sampled IDs. The augmented planner resolves names against the frozen mount before native enumeration or an inventory of file contents. It resolved 17 writer IDs into 18 names in each open case. The resulting archives started 22 file reads for 23 paths. These numbers cannot estimate whole-machine timing or the miss rate on ordinary personal files.

## Why the counters differ

The fresh mapping with explicit synchronous flush went from generation 2 to 3. The previously dirtied mapping with an explicit flush went from 3 to 4. Unsynchronized mappings instead showed 2 to 2 or 3 to 3, despite changed frozen bytes. Their live generation was typically zero, an invalid value. The gap case created a mapping after the first writer sample and closed it just after the snapshot but before the second sample. Both frozen generations were 2 while the later live generation was 3. A close-related event reached replay in that case, so combining the signals helped. The clone ID did not distinguish the equal-generation mapped changes. The physical extent layout did change. Treat a layout difference as a reason to reread, never use equality alone to certify reuse.

## Next gate

The mapping and descriptor prototype samples the synthetic writer process only. It uses the known fixture domain to filter object IDs and expands aliases on the frozen endpoint. It cannot certify coverage for processes outside that domain. Before considering a shipping option, test multiple concurrent writers, process exit and PID reuse, permission denials, incomplete or truncated region enumeration, mount changes, a writer starting and closing between samples, delayed event delivery, hard links crossing selected and excluded paths, and a large quiet background. Count the cost of discovering all relevant processes and regions. Any failed or incomplete sampling must be explicit. Retain the forced reread as a correctness control. This branch does not enable writer sampling in the production CLI.
