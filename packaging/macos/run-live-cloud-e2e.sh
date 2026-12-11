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
    --keep-remote) EXTRA_FLAGS+=("-keep-remote"); shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

# When invoked via `sudo ./packaging/macos/run-live-cloud-e2e.sh --with-apfs-snapshot`,
# preserve the invoking user's rclone.conf and append fallback Homebrew/Go paths without
# shadowing a newer Go toolchain already in PATH.
export PATH="${PATH}:/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin"
if [[ -z "${RCLONE_CONFIG:-}" && -n "${SUDO_USER:-}" ]]; then
  USER_RCLONE_CONF="/Users/${SUDO_USER}/.config/rclone/rclone.conf"
  if [[ -f "${USER_RCLONE_CONF}" ]]; then
    export RCLONE_CONFIG="${USER_RCLONE_CONF}"
    echo "==> Using SUDO_USER rclone config: ${RCLONE_CONFIG}"
  fi
fi

if ! command -v rclone >/dev/null 2>&1; then
  echo "Error: rclone is not installed or not in PATH." >&2
  exit 1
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
exec go test "${ARGS[@]}"
