#!/usr/bin/env bash
# Copyright Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Prints the GitHub Actions matrix of end-to-end jobs as JSON: one entry per
# suite, target and architecture. The targets come from the suites' own
# matrices, which harness.Run lists when E2E_LIST is set, so adding a base
# image to a suite needs no workflow edit.
#
# Fails when a suite lists no target, since its tests would then never run.

set -euo pipefail

cd "$(dirname "$0")/../.."

pairs=$(E2E_LIST=1 go test -tags e2e ./tests/e2e/... -count=1 -json |
  jq -r 'select(.Action == "output" and (.Output | startswith("e2e-target ")))
    | "\(.Package | split("/") | last) \(.Output | split(" ")[1] | rtrimstr("\n"))"' |
  sort -u)

for dir in tests/e2e/*/; do
  suite=$(basename "$dir")
  [ "$suite" = harness ] && continue
  compgen -G "$dir*_test.go" > /dev/null || continue
  if ! grep -q "^$suite " <<< "$pairs"; then
    echo "tests/e2e/$suite lists no target, so its tests would never run" >&2
    exit 1
  fi
done

jq -R -s -c '
  [split("\n")[] | select(length > 0) | split(" ") as [$suite, $target]
    | {arch: "amd64", runner: "ubuntu-24.04"}, {arch: "arm64", runner: "ubuntu-24.04-arm"}
    | . + {suite: $suite, target: $target}]
  | {include: .}' <<< "$pairs"
