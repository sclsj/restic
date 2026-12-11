# Experimental repository pack parity

Status: development only. The stable branch is unchanged.

## Decision

Store a separate encrypted/authenticated parity object in `fec/<original-pack-sha256>`. Do not append to, insert into, or interleave with ordinary restic packs. The ordinary pack hash, encrypted trailer, range offsets, index and format version stay unchanged. The separate namespace is not part of ordinary pack discovery. It is intended to work with stock restic readers, but stock maintenance does not manage or generate parity. Compatibility needs integration testing. The supported transports initially are local and rclone (Box/OneDrive); other backends fail closed when opted in.

Fixed 10 data + 2 parity shards (roughly 20% extra raw storage, plus a small binary header and 32-byte authentication envelope). The sidecar contains the original ciphertext pack ID, original length, per-shard SHA-256 and parity. It is encrypted/authenticated with the repository key, bound to repository identity and exact pack identity. The expected pack hash comes from the index, not the sidecar. The pack parser must still verify blob authentication and plaintext hash.

## Publication

Finalize original encrypted pack -> hash -> save original pack -> generate and save sidecar -> verify uploaded sidecar length and SHA-256 by readback -> store pack in index -> snapshot publication through the existing archiver. Failed sidecar upload or readback mismatch prevents publishing this pack in the index. The sidecar is read back with a bounded reader and compared to the exact ciphertext digest before indexing. This detects same-length corruption and adds approximately 20% of new pack bytes as download traffic. It does not guarantee that the provider will retain the verified object indefinitely. Interrupted operations may leave orphan packs/sidecars. Never delete automatically in this iteration. Existing packs are not retroactively protected. Deduplication can reuse unprotected old packs. A sidecar for a completely missing pack cannot restore it: two parity shards cannot reconstruct ten missing data shards.

## Reads

`--pack-parity` is explicit and experimental; it enables protection of new packs and fallback recovery of failed indexed blob reads. Ordinary healthy reads do not access parity. Streaming restore already falls back to LoadBlob on failed range reads or failed blob authentication. Reconstruction is read-only: never replace a remote object during restore. The entire reconstructed pack must match its trusted SHA-256 identity. Raw check/repair paths still report corruption and are not yet FEC-integrated. No parity inventory/GC, backfill, coverage reporting, cross-pack redundancy, or remote repair yet. For a heavily corrupted pack, repeated blob recovery may reread it; a bounded recovery cache is a later optimization. Memory allocations are bounded per pack and encoding/reconstruction serialized per repository; 256 MiB hard pack ceiling for this experimental mode.

## Verification still required

The initial hosted suite passed. The transport harness now tests new disposable repositories through actual rclone object operations, with two-shard corruption, truncation, unrecoverable three-shard damage, tampered sidecars, read-only recovery, and final raw integrity check. Run hosted rehearsal first, then actual providers. Never corrupt production objects. Test exact restore and unrecoverable failures, stock compatibility, prune/repack lifecycle and sidecar inventory before production recommendation.

## Transport validation

```sh
bash packaging/macos/run-live-cloud-e2e.sh --pack-parity-test --box Box: --onedrive OneDriveB: --keep-remote
```

No sudo or APFS snapshots are required. Stop other processes sharing the same rotating OAuth credentials during testing. The harness uses unique newly initialized repository paths; it never selects an existing repository to corrupt. A successful restore with FEC must leave the damaged cloud object unchanged; a raw check must report it. After negative cases, original ciphertext and parity bytes are restored by the test and a raw check must pass. Hosted tests use disposable local rclone backends, not live providers. Existing repositories still need a separate verified backfill and lifecycle management command; do not mistake this fresh-repository transport test for coverage of an existing repository.

## Coverage audit and backfill

Run `restic -r REPO repo-parity audit` (nonzero exit if indexed pack coverage is incomplete), then `restic -r REPO repo-parity backfill` to create missing sidecars for existing indexed packs. Both take the exclusive repository lock and disable cache. Audit authenticates sidecars and compares original size to listed pack length, but does not hash every data pack; run `check --read-data` separately. Backfill reads each missing pack and requires its complete ciphertext SHA-256 to match the index ID before generating and verifying parity. It never replaces invalid sidecars, never changes existing pack bytes or index/snapshot files, and reports unindexed packs and orphan sidecars without deleting them. Backfill is intentionally resumable and idempotent; failure may leave a partial sidecar which must be investigated rather than overwritten. Do not use stock prune or prune without --pack-parity if you require continuous coverage; automatic cleanup and persistent coverage policy remain unimplemented. No automatic orphan deletion is authorized by this command.
