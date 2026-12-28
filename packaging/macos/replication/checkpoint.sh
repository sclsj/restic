#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$GITHUB_REF" = refs/heads/test/apfs-replication-coverage-20261227
log="$RUNNER_TEMP/evidence/rolling.log"
pid=$(cat "$RUNNER_TEMP/rolling.pid")
trap 'tail -50 "$log"' EXIT
while :; do
  if [[ "$1" != final ]] && grep -Fxq "ADVANCED $1" "$log"; then
    # Retain just the complete prefix through this acknowledgement.
    sed "/^ADVANCED $1$/q" "$log" > "$RUNNER_TEMP/through-$1.log"
    exit 0
  fi
  if test -f "$RUNNER_TEMP/rolling.rc"; then
    test "$1" = final
    test "$(cat "$RUNNER_TEMP/rolling.rc")" = 0
    grep -q '^ROLLING_VERIFIED steps=24 restores=48 ' "$log"
    exit 0
  fi
  kill -0 "$pid"
  sleep 3
done
