# Experimental Darwin metadata preservation

The cgo Darwin build stores the extended ACL text, BSD flag word and creation timestamp in the existing optional generic attribute map. A missing attribute in an older snapshot is not treated as a zero value. Symlink timestamps are restored without following the link. The ACL and flags are applied after ordinary owner, permissions and timestamps.

The branch is experimental. Non-cgo Darwin builds do not write the new attribute. Older restic versions do not restore it. Reconstructing ctime is not supported; the existing --with-atime controls access-time capture, and reads during verification can themselves alter atime.

The current implementation refuses restrictive flags on multiply linked files rather than freezing an inode before alias creation. Restoring onto existing immutable files or directories may require separate explicitly authorized preparation; no flags are cleared in advance. ACL and birth-time errors are not converted to success. ACL text uses Darwin's platform format; cross-host identity/UUID handling and inherited ACL behavior need dedicated tests. Snapshot restore, clone paths, missing permissions and non-APFS volumes require subsequent validation. The initial CLI CI intentionally tests a small local source with a second metadata-only backup and restoration.
