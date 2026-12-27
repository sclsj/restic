#!/bin/bash
# Executed as the unprivileged runner account by the existing snapshot suite.
set -euo pipefail
set -x
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$GITHUB_REF" = refs/heads/test/apfs-replication-coverage-20261227
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$GITHUB_EVENT_NAME" = workflow_dispatch
test "$RUNNER_OS" = macOS
test "$RUNNER_ARCH" = ARM64
test -n "$RUNNER_TEMP"
export FIXTURES=7c7a0a6adc796738d3608e971a39f3c2ff2c8358 CANDIDATE="$GITHUB_SHA" SCENARIO=chain LAB_CHAIN_STEPS=24
work=$(mktemp -d "$RUNNER_TEMP/apfs-cases.XXXXXXXX")
cd "$work"
git clone --quiet --no-hardlinks --no-checkout "$GITHUB_WORKSPACE" candidate
git -C candidate checkout --quiet --detach "$CANDIDATE"
git init --quiet fixtures
git -C fixtures fetch --quiet --depth=1 https://github.com/sclsj/restic.git "$FIXTURES"
git -C fixtures checkout --quiet --detach "$FIXTURES"
for bindir in "$RUNNER_TOOL_CACHE"/Python/3.1{3,4}*/{arm64,x64}/bin /opt/homebrew/opt/python@3.1{3,4}/libexec/bin; do
  if test -x "$bindir/python3"; then export PATH="$bindir:$PATH"; break; fi
done
python3 -c 'import sys;print("HARNESS_PYTHON",sys.version);assert sys.version_info>=(3,13)'
cp candidate/packaging/macos/replication/rolling.py candidate/packaging/macos/replication/chain.py
bash candidate/packaging/macos/replication/shadow.sh
test "$(grep -c '^ADVANCED ' "$RUNNER_TEMP/native-results/result.log")" -eq 25
