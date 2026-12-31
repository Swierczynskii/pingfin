#!/usr/bin/env bash
set -euo pipefail

failures=0
warnings=0
root="$(cd "$(dirname "$0")/.." && pwd)"

ok() { printf '[OK]   %s\n' "$1"; }
warn() { printf '[WARN] %s\n' "$1"; warnings=$((warnings + 1)); }
fail() { printf '[FAIL] %s\n' "$1"; failures=$((failures + 1)); }

pin_for() {
  local key="$1"
  sed -n "s/^\"\\{0,1\\}$key\"\\{0,1\\} = \"\([^\"]*\)\".*/\1/p" "$root/mise.toml" | head -n 1
}

check_pinned() {
  local name="$1" version_cmd="$2" pin_key="${3:-$1}"
  local pin actual
  pin="$(pin_for "$pin_key")"
  if ! command -v "$name" >/dev/null 2>&1; then
    fail "$name: not found (pinned $pin in mise.toml; run 'mise install')"
    return
  fi
  actual="$(eval "$version_cmd" 2>&1 | head -n 1 || true)"
  actual="$(printf '%s' "$actual" | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
  if [[ -z "$pin" ]]; then
    warn "$name: no pin found in mise.toml; found version ${actual:-unknown}"
  elif [[ "$actual" == "$pin" ]]; then
    ok "$name: $actual (matches mise.toml pin, $(command -v "$name"))"
  else
    fail "$name: version ${actual:-unknown} != mise.toml pin $pin (run 'mise install')"
  fi
}

check_optional() {
  local name="$1" version_cmd="${2:-}"
  if command -v "$name" >/dev/null 2>&1; then
    local ver=""
    [[ -n "$version_cmd" ]] && ver="$(eval "$version_cmd" 2>&1 | head -n 1 || true)"
    ok "$name: ${ver:-$(command -v "$name")}"
  else
    warn "$name: not found (optional)"
  fi
}

echo "== Toolchains (versions must match mise.toml pins) =="
check_pinned go "go version"
check_pinned sqlc "sqlc version"
check_pinned golangci-lint "golangci-lint --version"
check_pinned bun "bun --version"
check_pinned tsc "bun --bun \"\$(mise which tsc)\" --version" "npm:typescript"
check_pinned ruff "ruff --version"
check_pinned uv "uv --version"
check_pinned sqlfluff "sqlfluff --version" "pipx:sqlfluff"

echo ""
echo "== Workflow / system tools =="
check_optional tk ""
check_optional watchexec "watchexec --version"
check_optional shellcheck "shellcheck --version"
check_optional sqlite3 "sqlite3 --version"
check_optional caddy "caddy version"

echo ""
if [[ "$failures" -gt 0 ]]; then
  printf 'Doctor finished with %d failure(s) and %d warning(s).\n' "$failures" "$warnings"
  exit 1
fi
printf 'Doctor passed (%d warning(s)).\n' "$warnings"
