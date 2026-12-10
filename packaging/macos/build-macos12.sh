#!/usr/bin/env bash
set -euo pipefail

# Build restic-macos for macOS 12 Monterey (arm64 + x86_64 universal binary)
# Requires: Xcode Command Line Tools + Go 1.26+ on macOS 12+

export MACOSX_DEPLOYMENT_TARGET="12.0"
export CGO_ENABLED=1

REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT_DIR="${REPO_ROOT}/dist-macos12"
mkdir -p "${OUT_DIR}"

echo "==> Building restic-macos (arm64) for macOS ${MACOSX_DEPLOYMENT_TARGET}..."
GOARCH=arm64 GOOS=darwin go build \
  -trimpath \
  -ldflags "-s -w" \
  -o "${OUT_DIR}/restic-macos-arm64" \
  "${REPO_ROOT}/cmd/restic"

echo "==> Building restic-macos (amd64) for macOS ${MACOSX_DEPLOYMENT_TARGET}..."
GOARCH=amd64 GOOS=darwin go build \
  -trimpath \
  -ldflags "-s -w" \
  -o "${OUT_DIR}/restic-macos-amd64" \
  "${REPO_ROOT}/cmd/restic"

echo "==> Creating universal binary via lipo..."
lipo -create -output "${OUT_DIR}/restic-macos" \
  "${OUT_DIR}/restic-macos-arm64" \
  "${OUT_DIR}/restic-macos-amd64"

echo "==> Ad-hoc signing binary for stable macOS 12 TCC Full Disk Access grant..."
codesign --force --sign - --identifier "org.restic.macos12" "${OUT_DIR}/restic-macos"

echo ""
echo "Built: ${OUT_DIR}/restic-macos"
echo "Install:"
echo "  sudo install -m 0755 ${OUT_DIR}/restic-macos /usr/local/bin/restic-macos"
echo "  sudo cp ${REPO_ROOT}/packaging/macos/com.restic.fseventsd.plist /Library/LaunchDaemons/"
echo "  sudo launchctl bootstrap system /Library/LaunchDaemons/com.restic.fseventsd.plist"
echo ""
echo "IMPORTANT: Grant Full Disk Access to /usr/local/bin/restic-macos in:"
echo "  System Preferences -> Security & Privacy -> Privacy -> Full Disk Access"
