# Experimental repository pack parity

Status: development only. The stable branch is unchanged.

## Decision

Store a separate encrypted/authenticated parity object in `fec/<original-pack-sha256>`. Do not append to, insert into, or interleave with ordinary restic packs. The ordinary pack hash, encrypted trailer, range offsets, index and format version stay unchanged. The separate namespace is not part of ordinary pack discovery. It is intended to work with stock restic readers, but stock maintenance does not manage or generate parity. Compatibility needs integration testing. The supported transports initially are local and rclone (Box/OneDrive); other backends fail closed when opted in.

Fixed 10 data + 2 parity shards (roughly 20% extra raw storage, plus a small binary header and 32-byte authentication envelope). The sidecar contains the original ciphertext pack ID, original length, per-shard SHA-256 and parity. It is encrypted/authenticated with the repository key, bound to repository identity and exact pack identity. The expected pack hash comes from the index, not the sidecar. The pack parser must still verify blob authentication and plaintext hash.

## Publication

Finalize original encrypted pack -> hash -> save original pack -> generate and save sidecar -> verify acknowledged sidecar size -> store pack in index -> snapshot publication through the existing archiver. Failed sidecar upload or size mismatch prevents publishing this pack in the index. The backend Save contract is the durability assumption; size checking is not a full read-back integrity test. Interrupted operations may leave orphan packs/sidecars. Never delete automatically in this iteration. Existing packs are not retroactively protected. Deduplication can reuse unprotected old packs. A sidecar for a completely missing pack cannot restore it: two parity shards cannot reconstruct ten missing data shards.

## Reads

`--pack-parity` is explicit and experimental; it enables protection of new packs and fallback recovery of failed indexed blob reads. Ordinary healthy reads do not access parity. Streaming restore already falls back to LoadBlob on failed range reads or failed blob authentication. Reconstruction is read-only: never replace a remote object during restore. The entire reconstructed pack must match its trusted SHA-256 identity. Raw check/repair paths still report corruption and are not yet FEC-integrated. No parity inventory/GC, backfill, coverage reporting, cross-pack redundancy, or remote repair yet. For a heavily corrupted pack, repeated blob recovery may reread it; a bounded recovery cache is a later optimization. Memory allocations are bounded per pack and encoding/reconstruction serialized per repository; 256 MiB hard pack ceiling for this experimental mode.

## Verification still required

Run full hosted suite, fault injection before/after parity save, real rclone local rehearsal with FEC, then actual disposable Box and OneDrive corruption/recovery. Never corrupt production objects. Test exact restore and unrecoverable failures, stock compatibility, prune/repack lifecycle and sidecar inventory before production recommendation.
