#!/usr/bin/env bash
set -euo pipefail

# Back-to-back live cloud integration test runner for macOS 12+ using your local rclone.conf.
# Tests Box and/or OneDriveB remotes end-to-end: init -> backup (APFS sparse, CoW clones,
# TM exclusions, Unicode, xattrs) -> check --read-data -> incremental FSEvents (disk replay +
# live daemon) -> interrupt/resume WAL -> restore --verify -> APFS sparse-hole verification ->
# Reed-Solomon parity bit-rot repair -> automatic remote cleanup.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

BOX_REMOTE="${RESTIC_E2E_BOX_REMOTE:-}"
ONEDRIVE_REMOTE="${RESTIC_E2E_ONEDRIVE_REMOTE:-}"
RESTIC_BIN="${REPO_ROOT}/dist-macos12/restic-macos"
EXTRA_FLAGS=()
TEST_NAME=TestLiveCloudBackToBack

usage() {
  cat <<EOF
Usage: $(basename "$0") [options]

Options:
  --box <remote>            rclone Box remote name (e.g. Box: or box:)
  --onedrive <remote>       rclone OneDriveB remote name (e.g. OneDriveB: or onedriveb:)
  --bin <path>              path to restic-macos binary (default: ./dist-macos12/restic-macos)
  --with-apfs-snapshot      also enable --use-fs-snapshot (requires sudo / Full Disk Access)
  --snapshot-diff-benchmark run dedicated five-backup comparison benchmark (requires --with-apfs-snapshot)
  --pack-parity-test        test encrypted pack corruption and read recovery (no sudo required)
  --keep-remote             keep temporary cloud test folders after completion
  -h, --help                show this help

Specify the intended test remote explicitly (or set RESTIC_E2E_BOX_REMOTE /
RESTIC_E2E_ONEDRIVE_REMOTE). No production remote is selected automatically.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --box) BOX_REMOTE="$2"; shift 2 ;;
    --onedrive) ONEDRIVE_REMOTE="$2"; shift 2 ;;
    --bin) RESTIC_BIN="$2"; shift 2 ;;
    --with-apfs-snapshot) EXTRA_FLAGS+=("-with-apfs-snapshot"); shift ;;
    --snapshot-diff-benchmark) TEST_NAME=TestLiveCloudSnapshotDiff; shift ;;
    --pack-parity-test) TEST_NAME=TestLiveCloudPackParity; shift ;;
    --keep-remote) EXTRA_FLAGS+=("-keep-remote"); shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

# Keep the APFS test privileged, but never let root rclone rewrite the
# invoking user's OAuth config. All rclone calls (including cleanup) use PATH.
export PATH="${PATH}:/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin"
REAL_RCLONE="$(command -v rclone)" || { echo "Error: rclone not found" >&2; exit 1; }
if [[ "$(id -u)" == 0 ]]; then
  if [[ -z "${SUDO_USER:-}" || "$(id -u "$SUDO_USER")" == 0 ]]; then
    echo "Run privileged cloud tests via sudo from a non-root user." >&2; exit 1
  fi
  # Explicit config paths must remain valid even when rclone changes cwd.
  if [[ -n "${RCLONE_CONFIG:-}" && "$RCLONE_CONFIG" != /* ]]; then
    export RCLONE_CONFIG="$PWD/$RCLONE_CONFIG"
  fi
  WRAPPER_DIR="$(mktemp -d /private/tmp/restic-rclone-wrapper-XXXXXX)"
  trap 'rm -rf -- "$WRAPPER_DIR"' EXIT
  export E2E_RCLONE_REAL="$REAL_RCLONE" E2E_RCLONE_USER="$SUDO_USER"
  cat > "$WRAPPER_DIR/rclone" <<'WRAPPER'
#!/bin/bash
set -euo pipefail
# The test cwd can be root-private. Remote specs and the config are absolute
# or named remotes; never require the unprivileged process to traverse it.
cd /
if [[ -n "${RCLONE_CONFIG:-}" ]]; then
  exec /usr/bin/sudo -n -H -u "$E2E_RCLONE_USER" -- /usr/bin/env "RCLONE_CONFIG=$RCLONE_CONFIG" "$E2E_RCLONE_REAL" "$@"
fi
exec /usr/bin/sudo -n -H -u "$E2E_RCLONE_USER" -- "$E2E_RCLONE_REAL" "$@"
WRAPPER
  chmod 700 "$WRAPPER_DIR/rclone"
  export PATH="$WRAPPER_DIR:$PATH"
  echo "==> Running rclone as $SUDO_USER (APFS test remains privileged)"
fi

if [[ -z "${BOX_REMOTE}" && -z "${ONEDRIVE_REMOTE}" ]]; then
  echo "Error: No Box or OneDrive remote found in \`rclone listremotes\`." >&2
  echo "Pass them explicitly: $0 --box YourBoxRemote: --onedrive YourOneDriveRemote:" >&2
  exit 1
fi

if [[ ! -x "${RESTIC_BIN}" ]]; then
  echo "Error: restic-macos binary not found or not executable at ${RESTIC_BIN}" >&2
  echo "Build it first with ./packaging/macos/build-macos12.sh or pass --bin /path/to/restic-macos" >&2
  exit 1
fi

if [[ "$TEST_NAME" == TestLiveCloudPackParity && " ${EXTRA_FLAGS[*]} " == *" -with-apfs-snapshot "* ]]; then
  echo "Parity corruption test does not use APFS snapshots; omit --with-apfs-snapshot." >&2; exit 1
fi
if [[ "$TEST_NAME" == TestLiveCloudSnapshotDiff ]]; then
  if [[ "$(id -u)" != 0 || " ${EXTRA_FLAGS[*]} " != *" -with-apfs-snapshot "* ]]; then
    echo "Snapshot-diff benchmark requires sudo and --with-apfs-snapshot." >&2; exit 1
  fi
fi

echo "==> Running live cloud test: $TEST_NAME"
echo "    Binary:          ${RESTIC_BIN}"
echo "    Box remote:      ${BOX_REMOTE:-<skipped>}"
echo "    OneDrive remote: ${ONEDRIVE_REMOTE:-<skipped>}"

ARGS=(
  -v
  -count=1
  -tags=livecloud
  -timeout=30m
  ./tests
  -run "^${TEST_NAME}$"
  "-restic-bin=${RESTIC_BIN}"
)
[[ -n "${BOX_REMOTE}" ]] && ARGS+=("-box-remote=${BOX_REMOTE}")
[[ -n "${ONEDRIVE_REMOTE}" ]] && ARGS+=("-onedrive-remote=${ONEDRIVE_REMOTE}")
if [[ ${#EXTRA_FLAGS[@]} -gt 0 ]]; then
  ARGS+=("${EXTRA_FLAGS[@]}")
fi

cd "${REPO_ROOT}"
go test "${ARGS[@]}"
