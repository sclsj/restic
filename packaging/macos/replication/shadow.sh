#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$RUNNER_OS" = macOS
test "$RUNNER_ARCH" = ARM64
out="$RUNNER_TEMP/native-results"
mkdir -p "$out"
test "$(git -C candidate rev-parse HEAD)" = "$CANDIDATE"
test "$(git -C fixtures rev-parse HEAD)" = "$FIXTURES"
printf '%s\n' "$CANDIDATE" "$FIXTURES" "$SCENARIO" >"$out/revisions.txt"
sw_vers | tee -a "$out/revisions.txt"
(
  cd candidate
  go build -o "$RUNNER_TEMP/matrix-cli" ./cmd/restic
  # Only test files enter the package. Build the production CLI first.
  cp ../fixtures/internal/archiver/{apfs_workload,matrix_selection,native_matrix_fixtures,strategy_matrix}_darwin_test.go internal/archiver/
  cp packaging/macos/replication/strategy.go.txt internal/archiver/strategy_matrix_darwin_test.go
  cp packaging/macos/replication/workload.go.txt internal/archiver/apfs_workload_darwin_test.go
  cp packaging/macos/replication/measure.go.txt internal/archiver/rep_meter_darwin.go
  python3 packaging/macos/replication/shadow.py
  gofmt -w internal/archiver/shadow_lab_darwin.go
  go test -c -o "$RUNNER_TEMP/native.test" ./internal/archiver
  "$RUNNER_TEMP/native.test" -test.run '^TestVolumeParts$' -test.v | tee "$out/partition.log"
  grep -q '^--- PASS: TestVolumeParts' "$out/partition.log"
)
clang -O2 -dynamiclib -framework CoreServices -framework CoreFoundation fixtures/packaging/macos/mapping-probe.c -o "$RUNNER_TEMP/mapping.dylib"
sudo -n launchctl enable system/com.apple.backupd
if ! sudo -n launchctl print system/com.apple.backupd >/dev/null; then
  sudo -n launchctl bootstrap system /System/Library/LaunchDaemons/com.apple.backupd.plist
fi
sudo -n launchctl kickstart system/com.apple.backupd
profiles="$PWD/fixtures/packaging/macos/profiles"
if [[ "$SCENARIO" = challenge || "$SCENARIO" = unexclude || "$SCENARIO" = forkgap || "$SCENARIO" = forkids || "$SCENARIO" = chain ]]; then
  python3 - "$profiles/native_matrix.py" <<'PY'
import sys
from pathlib import Path
p=Path(sys.argv[1])
anchor='    elif name=="smoke":'
assert p.read_text().count(anchor)==1
p.write_text(p.read_text().replace(anchor,'    elif name in ("challenge","unexclude","forkgap","forkids","chain"):exec(Path(os.environ["CHAIN" if name=="chain" else "CHALLENGE" if name=="challenge" else "EDGES"]).read_text())\n'+anchor))
PY
fi
if [[ "$SCENARIO" = split ]]; then
  sed -i '' '/^    elif name=="locality":/i\
    elif name=="split":exec(Path(os.environ["SPLIT_SCRIPT"]).read_text())
' "$profiles/native_matrix.py"
fi
profile="$SCENARIO"
scale=control
driver=native_matrix.py
case "$profile" in
  short|short-single|long) driver=run.py ;;
  volume-*) driver=run.py; scale=volume; profile=${profile#volume-}; profile=${profile%-warm} ;;
  writers-series) driver=writer_series.py ;;
  parallel-*) driver=multi_writer.py; profile=${profile#parallel-} ;;
esac
# The old short/long driver also ran a pre-fix build under the bare case names.
# A distinct control label runs only this candidate. Volume names select warm vs first.
label="$SCENARIO"
if [[ "$scale" == control && "$driver" == run.py ]]; then label="control-$SCENARIO"; fi
py="$(command -v python3)"
# Only the new synthetic source is eligible for removal of a volume exclusion.
if sudo -n tmutil isexcluded /Volumes/DeltaLabSource | grep -Fq '[Excluded]'; then
  sudo -n tmutil removeexclusion -v /Volumes/DeltaLabSource
fi
sudo -n env ROLLING_UUID="$ROLLING_UUID" CHAIN="$PWD/candidate/packaging/macos/replication/chain.py" EDGES="$PWD/candidate/packaging/macos/replication/edges.py" CHALLENGE="$PWD/candidate/packaging/macos/replication/challenge.py" SPLIT_SCRIPT="$PWD/candidate/packaging/macos/replication/split.py" RESTIC_EPHEMERAL_MAC=1 GITHUB_ACTIONS=true RUNNER_TEMP="$RUNNER_TEMP" \
  STRATEGIES=walk+indexed+neighborhood GOMEMLIMIT=3GiB SCENARIO="$label" MEASURED_SCALE="$scale" \
  NATIVE_RUN=1 MEASURED_MINUTES=360 MATRIX_PYTHON="$py" \
  MATRIX_VERIFY="$PWD/candidate/packaging/macos/check-darwin-metadata.py" \
  MUTATION_VERIFIER="$PWD/candidate/packaging/macos/replication/verify.py" SPARSE_VERIFY="$PWD/candidate/packaging/macos/replication/sparse.py" \
  /usr/bin/time -l "$py" -u "$profiles/$driver" "$profile" 2>&1 | tee "$out/result.log"
if [[ "$SCENARIO" = chain ]]; then
  expected="${LAB_CHAIN_STEPS:-3}"
  if [[ "$expected" = 24 ]]; then
    test "$(grep -c '^ROLLBACK_OK ' "$out/result.log")" -eq 24
    test "$(grep -c '^GENERATION ' "$out/result.log")" -eq 24
  fi
  grep -q '^CHAIN_OK' "$out/result.log"
  test "$(grep -c '^CHAIN phase=' "$out/result.log")" -eq "$expected"
  test "$(grep -c '^DARWIN_METADATA_OK ' "$out/result.log")" -eq "$((expected * 2))"
  test "$(grep -c '^RESTORE .*byte_or_link_diff 0 metadata_or_other_diff 0 versus_forced 0 ' "$out/result.log")" -eq "$((expected * 2))"
  exit 0
fi
"$py" candidate/packaging/macos/replication/matrix.py "$SCENARIO" "$out/result.log"
