# Backup safety contract

## Scope and non-goals

This document specifies the safety conditions for the fork's FSEvents and APFS
optimizations. Ordinary restic repository encryption, hashing and the backend's
successful-save semantics are trusted. An in-memory test backend cannot establish
the real cloud provider's durability, and the macOS event stream is not a formal
proof of filesystem state. Live sources are not atomic snapshots. No optimization
may treat a timestamp, a missing record or an error as positive evidence.

For the APFS resume files and recovery procedure, see [Directory checkpoints](directory-checkpoints.md).

For device history, exclusions and fallback behavior, see [Data volume incrementals](data-volume-incrementals.md).

## Abstract state

A source has identity V (volume), S (persistent immutable snapshot UUID, if
applicable), and a conservative event boundary B. A published repository
snapshot has identity P. A selection fingerprint Q includes effective ordered
filters, target mappings, and relevant options. A baseline certificate is
C = (version, P, Q, V, cursor). The daemon watch epoch has a durable starting
boundary A, an in-memory retained floor L, a delivered query watermark H, and
a validity latch. A resume journal has one exclusive owner and one immutable
source identity.

## Transitions

| Operation | Preconditions | Effect |
| --- | --- | --- |
| Start fresh watch epoch | durable anchor recorded for the watched source | A = L; wait for complete historical delivery |
| Deliver query | valid epoch, completed history, source and watch coverage, cursor >= L | return conservative invalidations and advance H |
| Authorize incremental reuse | exact current-version C for selected P, Q and V; complete event window; cursor <= B for immutable source | allow only paths outside dirty invalidations, subject to file/tree safety checks |
| Group paths at a memory limit | every merged path is covered by a recursive scan of a common directory | widen the required traversal or reject the plan |
| Refresh unchanged Data parent | successful complete scan, verified source, identical root, skip-if-unchanged enabled | update the existing parent boundary and count the accelerated run |
| Reject event authorization | required evidence missing | full traversal and full content reads by default |
| Explicit parent bootstrap | missing local baseline, verified fresh Data source, matching parent host and path, strict file metadata and valid content references | walk all paths, reuse matching single-link file content only |
| Publish repository snapshot | successful pack/index flush and snapshot save | new P visible |
| Certify P | real published P; all source reads and workers succeeded; source coverage and boundary verified | persist new C atomically |
| Prune daemon history | C persisted; valid epoch; A <= L <= cursor <= H | advance L, retaining events at and after cursor |
| Invalidate epoch | dropped, wrapped or unknown events, journal failures, identity changes | reject reuse; cursor commits cannot repair epoch |
| Resume file | exclusive WAL ownership; verified source UUID/device/path; matching file identity; referenced blobs present | reuse checkpoint; otherwise reread |
| Resume directory | verified snapshot, selection, mount, path and inode, authenticated summary, all descendant IDs and sizes in persisted indexes | credit the subtree or traverse it again |
| Incomplete backup | source, worker or publication error | no positive certificate; retain recoverable state |

## Safety invariants

1. **Exact parent:** no FSEvents skip without a certificate for the selected
   parent, effective selection and volume.
2. **Conservative boundary:** a certificate for an immutable source cannot
   advance beyond its pre-creation event boundary.
3. **Complete publication:** no positive certificate for a dry run, missing
   snapshot, failed source read, failed worker, or unverified coverage.
4. **Persistence before pruning:** a failed certificate write cannot authorize
   pruning, and pruning cannot exceed either the persisted boundary or the
   daemon's delivered query watermark.
5. **Monotone floor:** a delayed callback cannot lower the retained floor.
6. **Failure latching:** a cursor commit cannot repair a lost-history epoch.
7. **Source isolation:** a resume checkpoint is usable only with the verified
   immutable source and its logical file identity. Concurrent journal writers
   are not allowed.
8. **Repository visibility:** failure before successful pack/index persistence
   must not publish a snapshot. A lost snapshot-save acknowledgement may leave
   a complete snapshot visible, but it is not certified by that failed run.

## Executable evidence

- `TestResolverAuthorizationModel`: 2^15 combinations of parent, source,
  identity and event-window evidence, invoking the production resolver.
- `TestPublicationExhaustiveSafety`: 2^12 combinations of publication evidence,
  persistence outcomes and pruning bounds, invoking the production publication
  function.
- `TestDaemonPruningAuthorization`: monotonic pruning authorization and
  failed-epoch latching.
- `TestRepositoryCommitBoundaryFailures`: failures before and after persistence
  of packs, indexes and snapshots, reopening the repository after each failure.
- `TestCertifiedIncrementalDifferentialSequence`: compare optimized output
  against a full-read oracle over deterministic filesystem mutations.
- `TestResumeJournalAfterProcessKill`: real child process termination and
  recovery of durable checkpoints around a torn record.

These checks are bounded and test the implemented rules. They are not a
Lean proof, a proof of APFS semantics, or proof that the backend honors its
contract. Real privileged APFS tests, real-provider failure tests and the
final Monterey validation remain necessary. In particular, filesystem changes
between observations and hardware/OS bugs are outside the finite model.


## APFS physical extent and remote transport limits

A physical mapping is only a cache hint. Clone-cache hits must verify the
SHA-256 digest of the actual logical bytes before returning previously
recorded chunk IDs. Extent maps must partition the complete logical file;
transformed files (compressed or dataless) use the normal logical reader.
The cache can reduce repeated chunking but cannot promise avoided disk reads.
Old baseline and resume schemas are invalidated when this contract changes.

The rclone backend uses the REST protocol over a subprocess's standard
streams. The resume journal contains upload-session record types, but they
are not connected to the rclone upload implementation. Consequently, a
restarted backup can reuse already indexed content from a validated source
checkpoint, not continue an interrupted Box/OneDrive multipart session from
its last uploaded byte. Do not advertise provider-level session resume.

`TestRcloneChildInterruptedUpload` forcibly terminates a real rclone process
during a REST upload against a disposable local directory. It verifies prior
objects, requires the interrupted operation to report failure, reopens the
backend, and verifies the retried content. It exercises process and transport
failure, but not the actual Box or Microsoft Graph service.

## Hosted verification and release gate

The privileged integration probe must execute actual snapshot creation, mount,
read-after-live-mutation, unmount, wrong-UUID rejection, and correct-UUID resume.
A failed probe is not equivalent to a pass. Hosted macOS 26.x runners are not
Monterey 12.x; root privileges alone do not guarantee Time Machine eligibility
or Full Disk Access. The production create command uses the documented
`tmutil localsnapshot` verb (no mount-point argument) and separately verifies
that a new snapshot UUID appeared on the requested source volume. It can create
snapshots on other Time Machine source volumes too; the program never deletes
those snapshots. A failed create or identity check returns an error, not a live
filesystem fallback.

The disposable nonprivileged CLI integration (`packaging/macos/test-local-cli.sh`)
checks actual daemon events, offline edits, exclusion changes, restores and
hardlinks. The benchmark compares filesystem operation counts as well as time;
identical tree IDs are not required when synthetic ancestors change metadata.

Do not designate a build production-ready merely because unit tests pass. The
release candidate must pass the full ordinary and race suites, the real CLI
integration, and content comparisons. Privileged APFS and real cloud tests
must be reported separately with the actual OS and provider. A hosted failure
before snapshot creation leaves that feature unverified, not waived.

A real rclone process kill on hosted CI left a zero-length object at the intended pack name. Remote writes are not guaranteed atomic. Failed pack writes must never be indexed; partial unindexed objects can remain as orphans. The transport test now retries the exact object and verifies all bytes and the earlier committed object, without assuming absence after failure. The repository fault-injection test additionally persists a truncated pack before returning an upload error, then verifies no incomplete snapshot was published and recovery succeeds. No automatic deletion of potentially shared remote objects is introduced.

Hosted workflow #50 exposed a cancellation ordering race in the archiver: a failed tree worker closed its result channel before errgroup cancellation was observed, causing a misleading "no result" error. Tree worker failures and canceled file/tree submissions now explicitly send their error into the buffered future before closing it. A closed empty future is still an error, never success. Tests consume the future using a non-cancelled parent context to demonstrate that the failure is carried by the channel, independently of cancellation timing. This does not relax the repository publication boundary.
