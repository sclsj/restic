#!/bin/bash
set -euo pipefail
test "$RUNNER_ENVIRONMENT" = github-hosted
test "$GITHUB_REPOSITORY" = sclsj/restic
test "$GITHUB_REF" = refs/heads/test/apfs-replication-coverage-20261227
lab=packaging/macos/replication/recovery
mkdir internal/indexseal
for name in seal seal_test; do cp "$lab/$name.go.txt" "internal/indexseal/$name.go"; done
gofmt -w internal/indexseal
go test -timeout 6h -race -v -count=1 ./internal/indexseal
INDEX_COST=yes go test -timeout 6h -v -run '^TestCopyCosts$' -count=1 ./internal/indexseal
