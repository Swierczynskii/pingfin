#!/usr/bin/env bash
# Go-only environment check: required toolchains must match the pins in
# mise.toml. No Python/uv/sqlite3 CLI is required to develop PingFin.
set -euo pipefail

failures=0
warnings=0
root="$(cd "$(dirname "$0")/.." && pwd)"

ok() { printf '[OK]   %s\n' "$1"; }
warn() { printf '[WARN] %s\n' "$1"; warnings=$((warnings + 1)); }
fail() { printf '[FAIL] %s\n' "$1"; failures=$((failures + 1)); }

pin_for() {
  # pin_for go -> value of `go = "..."` under [tools] in mise.toml
  sed -n "s/^$1 = \"\([^\"]*\)\".*/\1/p" "$root/mise.toml" | head -n 1
}

check_pinned() {
  local name="$1" version_cmd="$2" strip_prefix="${3:-}"
  local pin actual
  pin="$(pin_for "$name")"
  if ! command -v "$name" >/dev/null 2>&1; then
    fail "$name: not found (pinned $pin in mise.toml; run 'mise install')"
    return
  fi
  actual="$(eval "$version_cmd" 2>&1 | head -n 1 || true)"
  # Reduce tool output to a bare version, e.g.:
  #   go version go1.27.4 linux/amd64 -> 1.27.4
  #   golangci-lint has version 2.16.0 built with ... -> 2.16.0
  #   sqlc v1.31.1 -> 1.31.1
  actual="$(printf '%s' "$actual" | grep -Eo '[0-9]+\.[0-9]+\.[0-9]+' | head -n 1 || true)"
  actual="${actual#"$strip_prefix"}"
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
