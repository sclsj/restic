#!/usr/bin/env bash
# Disposable GitHub runner. A fresh process per mode isolates peak RSS.
set -euo pipefail
[[ "${GITHUB_ACTIONS:-}" == true && "$(uname -s)" == Darwin ]]
df -h "$RUNNER_TEMP"
out="$RUNNER_TEMP/workload"
mkdir -p "$out"
go test -c -o "$RUNNER_TEMP/workload.test" ./internal/archiver
failed=0
run() {
  local mode=$1 round=$2
  export RESTIC_TEST_APFS_WORKLOAD="$mode"
  /usr/bin/time -l "$RUNNER_TEMP/workload.test" -test.run '^TestAPFS(MixedWorkload|TwoTiB)$' \
    -test.timeout 8m -test.v 2>&1 | tee "$out/$mode-$round.log" || failed=1
}
run large 1
# Rotate ordering to reduce page-cache and runner drift bias.
for mode in read stat sparse clone events ordinary metadata cached; do run "$mode" 1; done
[[ $failed == 0 ]] || exit 1
for mode in cached metadata ordinary events clone sparse stat read; do run "$mode" 2; done
for mode in sparse clone read cached stat events ordinary metadata; do run "$mode" 3; done
[[ $failed == 0 ]] || exit 1
python3 packaging/macos/report-workload.py "$out"

for round in 1 2 3; do
  RESTIC_TEST_APFS_WORKLOAD=locality RESTIC_LOCALITY_ROUND="$round" \
    /usr/bin/time -l "$RUNNER_TEMP/workload.test" -test.run '^TestAPFSLocality$' \
    -test.timeout 8m -test.v 2>&1 | tee "$out/locality-$round.log"
done
python3 packaging/macos/report-locality.py "$out"
