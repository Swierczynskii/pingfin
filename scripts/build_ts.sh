#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
out_dir="${1:-$root/internal/web/static/js}"

mkdir -p "$out_dir"
out_dir="$(cd "$out_dir" && pwd)"

entrypoints=(
  bond-detail
  bonds-overview
  charts
  crud
  dashboard-allocation
  dashboard
  investments-chart
  investments-groups
  position-chart
  table-tools
)

cd "$root"
rm -f "$out_dir"/*.js

for name in "${entrypoints[@]}"; do
  bun build "internal/web/frontend/$name.ts" \
    --target=browser \
    --format=iife \
    --outfile="$out_dir/$name.js" >/dev/null
done
