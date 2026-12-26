# Darwin metadata preservation

The macOS cgo build records extended ACLs, BSD flags and creation time in the optional `darwin.file_metadata` attribute. It restores symlink timestamps without following the link and applies final attributes after ownership, permissions and ordinary timestamps. Only the selected tree gets this attribute. Directories added above an absolute target to preserve the path keep the earlier metadata behavior. This prevents the restore from copying protected flags or ACLs from system directories such as `/var` onto those containers.

## Upgrading from Stable 1

Old backups remain readable. An absent Darwin attribute leaves these properties unspecified. A new backup is required to capture the current values. An older client can restore file contents from a new backup but cannot restore the new attribute.

The first fresh APFS backup with a matching Stable 1 FSEvents certificate (version 5) visits every directory to capture metadata, including quiet subtrees. With complete event coverage and strict identity checks, restic can reuse individually verified content references. Events can veto that reuse. Missing or inconsistent evidence retains the existing fallback behavior. Stable 1 used the system cursor location when only `RESTIC_CACHE_DIR` was supplied, so custom cache users may get a full reread. A successful backup with verified coverage saves a version 6 certificate. Native and bytewise APFS diff reject older baselines. Neither an old certificate nor a resumed source can certify newly captured metadata by itself.

## Restore limits

Restic cannot reconstruct ctime. The `--with-atime` flag controls access-time capture, and verification may change access times. A non-root restore can tolerate an ownership failure and still report errors applying ACLs or creation times. The Darwin build without cgo cannot capture these attributes and reports an error if asked to restore them.

Restic refuses restrictive flags on multiply linked files to avoid making an inode immutable before all aliases exist. It does not clear existing immutable flags or fabricate storage and security state such as compression, dataless status or system restrictions. A mismatch on a selected item is reported as an error. Cross-host identity resolution, inherited ACLs and non-APFS targets need additional validation.
