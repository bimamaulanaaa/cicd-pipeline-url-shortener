#!/usr/bin/env bash
# coverage-gate.sh — fail the build if total coverage falls below the threshold.
#
# Usage: coverage-gate.sh <coverage.out> <min-percent>
#   $1  Path to the Go coverage profile produced by `go test -coverprofile=...`
#   $2  Minimum acceptable total coverage in percent (integer or decimal).

set -euo pipefail

PROFILE="${1:-reports/coverage.out}"
THRESHOLD="${2:-70}"

if [[ ! -f "$PROFILE" ]]; then
  echo "ERROR: coverage profile not found at $PROFILE" >&2
  exit 2
fi

# Extract the "total:" line and pull out the percentage.
TOTAL="$(go tool cover -func="$PROFILE" | awk '/^total:/ {gsub("%","",$3); print $3}')"

if [[ -z "$TOTAL" ]]; then
  echo "ERROR: could not parse total coverage from $PROFILE" >&2
  exit 2
fi

echo "Total coverage: ${TOTAL}%  (minimum required: ${THRESHOLD}%)"

# Use awk for float-safe comparison.
if awk -v t="$TOTAL" -v m="$THRESHOLD" 'BEGIN {exit !(t+0 < m+0)}'; then
  echo "❌ Coverage gate failed: ${TOTAL}% < ${THRESHOLD}%"
  exit 1
fi

echo "✅ Coverage gate passed."
