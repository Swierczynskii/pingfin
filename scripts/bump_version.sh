#!/usr/bin/env bash
# Bump PingFin's SemVer in its single source of truth:
# `var version` in cmd/pingfin/main.go (pin-7tux; deployment versioning
# is revisited by pin-delz).
#
# Usage: bump_version.sh [--dry-run] patch|minor|major
# The part and --dry-run may appear in any order, e.g. all of:
#   mise run bump -- patch
#   mise run bump -- --dry-run patch
#   mise run bump -- patch --dry-run
set -euo pipefail

part=""
dry_run=false
for arg in "$@"; do
  case "$arg" in
    patch|minor|major)
      if [[ -n "$part" ]]; then
        echo "error: multiple bump parts given: $part and $arg" >&2
        exit 2
      fi
      part="$arg"
      ;;
    --dry-run) dry_run=true ;;
    *)
      echo "usage: $0 [--dry-run] patch|minor|major" >&2
      exit 2
      ;;
  esac
done
if [[ -z "$part" ]]; then
  echo "usage: $0 [--dry-run] patch|minor|major" >&2
  exit 2
fi

root="$(cd "$(dirname "$0")/.." && pwd)"
main_go="$root/cmd/pingfin/main.go"

current="$(sed -n 's/^var version = "\([^"]*\)".*/\1/p' "$main_go" | head -n 1)"
if [[ -z "$current" ]]; then
  echo "error: could not find 'var version' in $main_go" >&2
  exit 1
fi
if ! [[ "$current" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "error: version '$current' is not MAJOR.MINOR.PATCH" >&2
  exit 1
fi

IFS='.' read -r major minor patch <<<"$current"
case "$part" in
  patch) patch=$((patch + 1)) ;;
  minor) minor=$((minor + 1)); patch=0 ;;
  major) major=$((major + 1)); minor=0; patch=0 ;;
esac
next="$major.$minor.$patch"

if [[ "$dry_run" == true ]]; then
  echo "Dry run: $current -> $next"
  exit 0
fi

sed -i "s/^var version = \".*\"/var version = \"$next\"/" "$main_go"
echo "Bumped version: $current -> $next"
echo "Next release steps:"
echo "  mise run check"
echo "  git add cmd/pingfin/main.go"
echo "  git commit -m \"chore(release): v$next\""
echo "  git tag -a v$next -m \"Release v$next\""
