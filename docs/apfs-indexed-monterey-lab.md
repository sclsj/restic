# Indexed replication on ARM64 Monterey 12.6.7 (21G651)

## January 1, 2027 · synthetic evidence

Monterey produced three usable APFS replication streams from a transported snapshot chain. A fixture-bound build of the indexed CLI matched forced rereads for all three incremental pairs. Normal snapshot acquisition and a Monterey-origin chain still need qualification. Keep the existing build gate.

### What ran where

* The [unpublished v3 review binary](https://github.com/sclsj/restic/actions/runs/52760384298/artifacts/18244659696) rejected indexed operation on 21G651 before publication. On a separate synthetic image remounted read-only at each endpoint, ordinary non-snapshot backup and forced reread agreed at the baseline, mutation and quiet stages. All six independent restores and both full pack checks passed. This check covered a closed-descriptor shared mapping, a clone split, hole punching, truncate and regrow, a moved hard-link alias, closed SQLite, a resource fork, ACLs, flags and timestamps. It did not exercise a snapshot guard.
* Direct snapshot creation on the local disposable image returned EPERM. No local Time Machine snapshot command was used. The [first hosted attempt](https://github.com/sclsj/restic/actions/runs/53084972191) demonstrated why command exit status alone is insufficient. The image was excluded and the requested snapshot was absent from the inventory.
* The [portable fixture](https://github.com/sclsj/restic/actions/runs/53086285009/job/164387300592) used a dedicated synthetic GitHub-hosted volume on macOS 15.8.3 (24H241). The `mutation-fuzz-9127` driver applied 722 of 723 cases. Name exchange was unsupported (errno 45). A is the seed, B captures mutations with outstanding writers and C follows writer closure. Apple Software Restore copied A and then two deltas to the portable image. The three snapshot UUIDs survived transfer. The destination XIDs were 5, 20 and 39. This experiment compares against the exact **transported** endpoints, so changes lost in transport would be outside this check.
* On Monterey the image was mounted read-only with ownership enabled. The private APFS.framework functions `APFSStreamCreatePrepare`, `APFSStreamCreateRead` and `APFSStreamCreateFinish` ran locally. An independent probe checked framing, ordered endpoint UUIDs, record boundaries, final length, CRC32C and EOF. Observed opcodes were 2, 6, 7, 8, 9, 10 and 12. Observed catalog kinds were 3, 4, 5, 6, 9 and 12. No raw streams were saved.
* The [hosted lab build](https://github.com/sclsj/restic/actions/runs/53086820549/job/164389020875) used the [review sources](https://github.com/sclsj/restic/tree/03297874225adbeff8622083fed6f9f1489b7e67) and [fixture-only changes](https://github.com/sclsj/restic/blob/9c4385d62240c571215edbf6267e56a1c50e72ec/.github/workflows/apfs-monterey-lab.yml). It accepts only the pinned path, read-only volume UUID, endpoint pairs of name and UUID, and build 21G651. The image provided no FSEvents history UUID, so the probe used its hard-coded APFS volume UUID after a fresh diskutil check. The probe mounted existing snapshots under private scratch. It left the stream decoder and indexed planner unchanged. This does not qualify the normal volume-identity path.

### Reproduction and results

Use the [carrier workflow](https://github.com/sclsj/restic/blob/c7982245ef32e604445108039ba80d9c8872d087/.github/workflows/apfs-portable-pair.yml) and the lab build linked above. Both keep artifacts for five days. A new carrier requires rebinding the lab build to its new volume and snapshot identifiers. Verify the checksums and inventory before using the carrier. Start each trial with two copies of one empty repository, separate private caches, the same fixed host, the same single `src` root and one CLI process per backup. Pin both arms to the same frozen UUID. Use `--no-scan --one-file-system --use-fs-snapshot --resume=false --use-fsevents=false --apfs-snapshot-diff=false --apfs-clone-dedupe=false --apfs-sparse=true --exclude-tm-excluded=false --storage-profile none --compression auto` and select either `--apfs-indexed-replication` or `--force`. No expected path list enters the planner.

| Trial | Pair | Mode | Stream bytes | Payload bytes | IDs | Dirs visited | Dirs reused | Files visited |
| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Sequential | A to B | selective | 17,875,364 | 17,637,376 | 1,472 | 727 | 38 | 714 |
| Sequential | B to C | selective | 1,467,239 | 1,441,792 | 200 | 263 | 464 | 264 |
| Skip B | A to C | selective | 18,016,688 | 17,764,352 | 1,580 | 735 | 30 | 721 |
| Damage after A | A to B | forced rebuild | — | — | — | 766 | 0 | 765 |
| After rebuild | B to C | selective | 1,467,239 | 1,441,792 | 200 | 258 | 469 | 259 |

Each trial seeded from A. Appending `test-damage` to `index.enc` between processes triggered `unexpected indexed image trailer`. This rebuild is excluded from selective results. The sequential encrypted images measured 524,288 bytes each. These are correctness checks on a small, high-churn fixture. The counters do not measure physical I/O or establish a speedup.

The signed review binary inspected published snapshots, restored each ID with `--verify` and checked all packs with `check --read-data`. All eight pairs of published tree IDs and file and byte totals matched. With restore umask `022` all 16 restores passed independent comparisons of full path sets, regular-file bytes, hard-link groups in both directions, symlink targets, mode, UID/GID, flags, xattrs, ACLs, birth time and mtime in nanoseconds. This checks sparse logical contents, not physical extent layout. All six repository checks passed. A separate comparison after publication found **26 paths** with different bytes between A and B despite equal inode, size, mtime and ctime. All 26 survived the selective backup. This does not imply all 26 were detected by the same stream record type.

| Endpoint | Entries including root | Regular files | Published root tree |
| --- | ---: | ---: | --- |
| A | 1,534 | 762 | `7caf2ce4d66c6bcfef853e665babdf3174e596343fcf73b6a1b7cbdbd0a75da8` |
| B | 1,540 | 765 | `3b5071533235f6be62f8519d82ede3b2961b0a511455cfa886197f50b55c97ad` |
| C | 1,538 | 763 | `dfc7836b6cf357f8ed8ee1e1e0b80aa59a6ee962ca0afd4b3cccb30979b1ac30` |

### Restore failure

A separate initial trial under umask `077` failed the independent comparison even though `restore --verify` succeeded. Both methods stored `symlink-drop/sub/alias` as `0755` pointing to `../data`. Both restored it as `0700` under `077` and `0755` under `022`. The shared restore code skipped symlink chmod. Changing the umask can conceal this failure and is not a general fix. A native no-follow test on Monterey verified that `lchmod` changed existing and dangling symlinks while preserving the target's mode, contents and ctime.

[Research fix ae47bf2e](https://github.com/sclsj/restic/commit/ae47bf2eacf9712b100ffd1a0ced170e912457d5) applies and verifies the link's own mode for snapshots with Darwin metadata, before final ACLs and restrictive flags. It rejects a non-link, an identity change or a mismatched mode. The [hosted checks](https://github.com/sclsj/restic/actions/runs/53087860340) passed for ARM64 24H241 and 25G342 under umasks `077` and `022`. The ARM64 artifact built on 24H241 then restored **all 18 previously published archives** on Monterey under `077`, including both original failure reproductions. All 18 matched their independently mounted frozen source trees. No backup was regenerated for that retest. The original review binary still has the restore defect. The fix does not enable indexed operation on another OS build.

### Checksums and next qualification step

| SHA-256 | Input |
| --- | --- |
| `a6a6435d42765894cdb281897612d2e24151c26da19a925431ae42556c8b677f` | Signed review executable |
| `bea45a3787e42c2f917029af7fa494eb9c6f5f7a1ab780fa817ff8ce05029f3a` | Portable sparse image |
| `1b63ab830dd9a8e891f62f20e4083b18a16357da3b593d38542c9a50a9d94b39` | Fixture-bound backup executable |
| `fc1051287dc64219c8c5c534cac153b63265421e04b7fc77022b1f0e16a58cfc` | Fixture-only patch |
| `08dd999030fd4caca172d18cde1d455a52e0b2e46fa7688fafd3c3e7c90188bd` | Restore retest executable |

The next qualification requires a disposable ARM64 21G651 machine or VM that can create and retain its own snapshots. Run the mutation chain there with the normal volume-identity checks, then exercise Data and firmlink paths, exclusions, interrupted publication, parent loss and recovery. No live Data volume, cloud repository or local Time Machine settings participated in the Monterey trial. Keep the guarded default for production Monterey backups pending those tests. Rebuild and rerun release checks before distributing any binary with the restore fix.

## Follow-up with a Monterey-origin snapshot chain

The [research branch pilot](https://github.com/sclsj/restic/commit/3afa4d5547fe336da7f1bc3206a2755332c194dc) adds exactly 21G651 to both ARM64 cgo build checks. The older review artifact above still rejects that build. The [hosted build](https://github.com/sclsj/restic/actions/runs/53092228438) first built the ordinary CLI, then instrumented a separate pinned control and a diagnostic tool. The [core and mutation suite](https://github.com/sclsj/restic/actions/runs/53091954233) and [guarded comparison tests](https://github.com/sclsj/restic/actions/runs/53091954199) passed. None of those hosted runners ran Monterey.

On ARM64 12.6.7 the clean research CLI created two real Data snapshots with its usual Time Machine invocation, using a private synthetic subtree under the `/private` firmlink, a same-volume cache outside the subtree, the real FSEvents volume UUID and separate processes. The fixture used [mutation-fuzz-9127](https://github.com/sclsj/restic/blob/7c7a0a6adc796738d3608e971a39f3c2ff2c8358/packaging/macos/profiles/mutations.py) with a private working directory check and no process-wide open-descriptor sampling. It applied 722 of 723 cases, with name exchange unsupported. The second snapshot was captured with writers open. The indexed backup selected the incremental mode without fallback. The pinned controls changed only the existing snapshot selection for this comparison. The guarded walk, guarded native, full snapshot comparison, indexed backup and forced reread published identical root trees and summary totals at each endpoint. All ten independent restores passed the comparison described above under umask 077. All five repositories passed full pack verification.

Among 555 same-path regular files with changed bytes, 26 retained their inode, size, mtime and ctime. These comprised 24 mapped-file cases, one additional mapping written after the usual sampling point and the SQLite shared-memory file. Raw native IDs missed all 26. Replication IDs, the generation veto and the exact snapshot comparison each covered all 26. The two independent guarded backup methods also restored the correct bytes. Raw ID membership is a diagnostic, never a complete alias or stream-owner resolution rule.

The first retrospective event window included creation flags for every silent path and for a quiet control. In a separate live repeat, drain setup events and use ordered sentinels before and after the changes. Reject any run with loss flags. An initial overloaded consumer signaled dropped events. Servicing the run loop between small batches yielded no drop flags and the quiet control stayed quiet. During the held-writer phase, 504 of 555 changed paths had a direct event, including one of 26 silent changes. After closure 550 had events. All five successful hole punches still lacked events. This repeat used live synthetic file comparisons, not an additional snapshot pair.

### Interpretation

A small stream on a large Data volume can still incur minutes of APFS work. The number of bytes returned by the producer is a poor proxy for device reads. Measure whole-process I/O and separate snapshot acquisition, stream creation and archiving. A small selected subtree on a busy volume can favor the ordinary guarded walk by a large margin. Keep the existing default. The pilot does not qualify an unrestricted Data-root selection, live cloud-provider behavior, all interruption paths on Monterey or other Monterey builds. A snapshot with no corresponding saved event boundary cannot be certified by converting its timestamp to an event ID.
