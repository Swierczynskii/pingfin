#!/usr/bin/env bash
set -euo pipefail

max_loc=500
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"

failures=0
checked=0

while IFS= read -r -d '' file; do
  checked=$((checked + 1))
  lines="$(wc -l < "$file" | tr -d ' ')"
  if [ "$lines" -gt "$max_loc" ]; then
    printf 'LOC limit exceeded (%d > %d): %s\n' "$lines" "$max_loc" "${file#./}" >&2
    failures=$((failures + 1))
  fi
done < <(
  find . \
    -type d \( -name .git -o -name .worktrees -o -name dist \) -prune \
    -o -type f -name '*.go' ! -path './internal/db/sqlcdb/*' ! -name '*_test.go' -print0
)

if [ "$failures" -gt 0 ]; then
  printf 'Go production LOC check failed: %d file(s) exceed %d lines.\n' "$failures" "$max_loc" >&2
  exit 1
fi

printf 'Go production LOC check passed (%d files <= %d lines).\n' "$checked" "$max_loc"
