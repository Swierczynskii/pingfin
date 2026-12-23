#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: $0 [--dry-run] (patch|minor|major|release) [--pre alpha|beta|rc] [--dry-run]" >&2
  echo "       $0 [--dry-run] --pre alpha|beta|rc [--dry-run]" >&2
}

part=""
pre_channel=""
dry_run=false
while [[ $# -gt 0 ]]; do
  case "$1" in
    patch|minor|major|release)
      if [[ -n "$part" ]]; then
        echo "error: multiple bump parts given: $part and $1" >&2
        exit 2
      fi
      part="$1"
      shift
      ;;
    --pre)
      if [[ $# -lt 2 ]]; then
        echo "error: --pre requires alpha, beta, or rc" >&2
        exit 2
      fi
      if [[ -n "$pre_channel" ]]; then
        echo "error: multiple --pre flags given: $pre_channel and $2" >&2
        exit 2
      fi
      pre_channel="$2"
      shift 2
      ;;
    --pre=*)
      if [[ -n "$pre_channel" ]]; then
        echo "error: multiple --pre flags given" >&2
        exit 2
      fi
      pre_channel="${1#--pre=}"
      shift
      ;;
    --dry-run)
      dry_run=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      usage
      exit 2
      ;;
  esac
done

case "$pre_channel" in
  ""|alpha|beta|rc) ;;
  *)
    echo "error: unsupported prerelease channel '$pre_channel' (expected alpha, beta, or rc)" >&2
    exit 2
    ;;
esac
if [[ "$part" == "release" && -n "$pre_channel" ]]; then
  echo "error: release cannot be combined with --pre" >&2
  exit 2
fi

root="$(cd "$(dirname "$0")/.." && pwd)"
main_go="$root/cmd/pingfin/main.go"

current="$(sed -n 's/^var version = "\([^"]*\)".*/\1/p' "$main_go" | head -n 1)"
if [[ -z "$current" ]]; then
  echo "error: could not find 'var version' in $main_go" >&2
  exit 1
fi
if ! [[ "$current" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)(-([a-z]+)\.([0-9]+))?$ ]]; then
  echo "error: version '$current' is not MAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH-CHANNEL.N" >&2
  exit 1
fi

major="${BASH_REMATCH[1]}"
minor="${BASH_REMATCH[2]}"
patch="${BASH_REMATCH[3]}"
current_channel="${BASH_REMATCH[5]:-}"
current_pre="${BASH_REMATCH[6]:-0}"

if [[ -n "$current_channel" ]]; then
  case "$current_channel" in
    alpha|beta|rc) ;;
    *)
      echo "error: unsupported current prerelease channel '$current_channel'" >&2
      exit 1
      ;;
  esac
fi

case "$part" in
  patch)
    patch=$((patch + 1))
    current_channel=""
    current_pre=0
    ;;
  minor)
    minor=$((minor + 1))
    patch=0
    current_channel=""
    current_pre=0
    ;;
  major)
    major=$((major + 1))
    minor=0
    patch=0
    current_channel=""
    current_pre=0
    ;;
  release)
    if [[ -z "$current_channel" ]]; then
      echo "error: version '$current' is already stable" >&2
      exit 1
    fi
    current_channel=""
    current_pre=0
    ;;
  "")
    if [[ -z "$pre_channel" ]]; then
      usage
      exit 2
    fi
    if [[ -z "$current_channel" ]]; then
      echo "error: specify patch, minor, or major when starting a prerelease from stable version '$current'" >&2
      exit 1
    fi
    ;;
esac

if [[ -n "$pre_channel" ]]; then
  if [[ "$pre_channel" == "$current_channel" ]]; then
    pre_number=$((current_pre + 1))
  else
    pre_number=1
  fi
  next="$major.$minor.$patch-$pre_channel.$pre_number"
else
  next="$major.$minor.$patch"
fi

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
