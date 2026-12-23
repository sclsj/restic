# Final macOS validation checklist

This procedure is for the final validation handoff, not a request to run it now.
Use an isolated checkout of the exact candidate commit and disposable test
repositories. Do not use an existing production repository, home directory,
or live backup as a test fixture.

## Automated gates

- Full Go suite and critical-package race tests.
- Real FSEvents disk replay, daemon restart, and actual CLI restore comparison.
- Legacy sparse layout, clone byte verification, journal process death and
  commit-boundary lost-acknowledgement tests.
- Benchmark report and universal binary build; record actual runner OS.
- Privileged APFS test: actual new UUID, read-only mount, immutable contents
  after live change, reject wrong UUID, remount exact UUID. A failure is a
  release blocker for APFS, even when other gates pass.

## Final target-machine gates (deferred)

On the target Mac, record `sw_vers`, `uname -m`, `go version` and
`rclone version`. Run the following only after a candidate has been selected:

1. Build the candidate with `bash packaging/macos/build-macos12.sh`.
2. Run the isolated nonprivileged CLI test:
   `bash packaging/macos/test-local-cli.sh ./dist-macos12/restic-macos`.
3. Compile the privileged APFS test to a private temporary directory and run it
   with explicit root approval and Full Disk Access:
   `go test -c -o "$PRIVATE_TEST_DIR/apfs-test" ./internal/apfs`, then
   `sudo env RESTIC_TEST_PRIVILEGED_APFS=1 "$PRIVATE_TEST_DIR/apfs-test" -test.v -test.run '^TestPrivilegedSnapshotMountAndResume$' -test.timeout 5m`.
   Set PRIVATE_TEST_DIR using mktemp -d first. This creates a real local
   snapshot and does not delete any Time Machine snapshots.
4. Run the live-cloud suite only against explicitly selected, disposable
   remote test folders. The script requires explicit Box/OneDrive remote names.
   Run without APFS first, then with APFS after the privileged test passes.
   Use --keep-remote to retain evidence when desired. Failed repositories are
   retained. Never supply existing repository paths; no production repository
   should be used or modified.
5. Confirm full restored file inventory and logical hashes, sparse size,
   hardlinks, xattrs, exclusions, repository check --read-data and failure
   handling. Record which optimized modes actually ran rather than treating
   a fallback as evidence that the optimization worked.
6. Report test failures and logs without passwords, access tokens, rclone
   configuration contents or private filenames. Keep the old binary and
   independent backups until the candidate has been validated.

This is a verification checklist, not a proof of all OS/cloud behaviors.
Provider-level multipart upload continuation is not implemented.

## Hosted cloud-harness rehearsal

The workflow exercises both configured storage profiles through real rclone
subprocesses backed by disposable local directories. It requires no provider
credentials and must never be described as a live Box or OneDrive test. The
interruption case checks that a backup has actually entered archiving, requires
a cancellation exit, modifies the live source, and compares the restored retry
with the appropriate source version. With APFS enabled, the real-machine test
also requires evidence of pinned-source resume and a subsequent fresh snapshot.

For the experimental local snapshot comparison, see [APFS snapshot diff](apfs-snapshot-diff.md). The privileged probe now also creates a second immutable source and verifies the local comparison. Test the opt-in CLI path against a disposable local repository before using it with a cloud repository.

For the new experimental flag, the final privileged local CLI gate is `sudo bash packaging/macos/test-apfs-diff-cli.sh ./dist-macos12/restic-macos`. It requires actual local snapshot comparison (FSEvents disabled), cache hits and successful restore. Run only on an authorized target Mac once the new candidate passes ordinary hosted CI.

Once the updated local APFS CLI test passes, use the dedicated real cloud comparison workload described in [APFS snapshot diff](apfs-snapshot-diff.md), in addition to the existing full cloud regression suite. Preserve the MEASUREMENT lines and generation case diagnostics. Never interpret the hosted rehearsal as actual cloud or APFS evidence.

Privileged cloud tests run rclone as the invoking non-root sudo user, with that user's home and any explicit RCLONE_CONFIG path. The test launcher uses a temporary root-private PATH wrapper, removed on exit, for restic's transport and rclone cleanup. No config is copied or chowned. The explicit RESTIC_CACHE_DIR also governs APFS and FSEvents baseline state. Do not run concurrent rclone processes against the same Box OAuth credentials during validation: dropping privileges preserves config ownership but does not guarantee coordination of rotating refresh tokens. Stop any existing mount using that account before a live test, then restart it afterward. The hosted launcher regression uses a fake config and simulated atomic rewrite, never real credentials.

## Native comparison

On a disposable supported Mac run the [native comparison](native-apfs-diff.md) twice against an isolated local repository, with an unchanged control and a modified file. Require a full first read and explicit native ID and page counts on the second run. Confirm that an unflushed writable mapping and its hard-link aliases restore correctly. Test a corrupt baseline, an unavailable comparison snapshot and loss of the active source separately. Verify forced rereads, publication and resume independently. Do not infer snapshot retention from the presence of an open mount descriptor.
