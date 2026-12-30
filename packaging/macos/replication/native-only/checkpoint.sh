#!/bin/bash
set -euo pipefail
test "$GITHUB_REF" = refs/heads/test/native-index-only-20261229
test "$RUNNER_ENVIRONMENT" = github-hosted
cd "$RUNNER_TEMP/native-results"
# Progress is written immediately. Each completed checkpoint is retrievable
# independently with the official Actions step-log endpoint.
n=$(cat sent 2>/dev/null || echo 0)
while true; do
    end=$(wc -l <driver.txt)
    if ((end>n)); then
        sed -n "$((n+1)),${end}p" driver.txt
        n=$end
        echo "$n" >sent
    fi
    if [[ "$1" != final ]] && head -n "$n" driver.txt | grep -Fx "BARRIER $1 checked" >/dev/null; then exit 0; fi
    if test -f rc; then
        test "$(cat rc)" -eq 0
        if [[ "$1" != final ]]; then grep -Fx "BARRIER $1 checked" driver.txt; fi
        if [[ "$ISOLATE" == early ]]; then
        grep -q '^ROLLING_VERIFIED steps=2 restores=8 ' driver.txt
    else
        grep -q '^ROLLING_VERIFIED steps=6 restores=24 ' driver.txt
    fi
        exit 0
    fi
    kill -0 "$(cat pid)"
    echo "ALIVE target=$1 elapsed=$SECONDS free_kib=$(df -k "$RUNNER_TEMP" | awk 'END {print $4}')"
    sleep 5
done
