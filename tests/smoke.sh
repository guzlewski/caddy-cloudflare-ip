#!/usr/bin/env bash
# Usage: tests/smoke.sh CADDY_BINARY
set -euo pipefail

CADDY=$(realpath "${1:?usage: tests/smoke.sh CADDY_BINARY}")
WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT

pass() { echo "   ok    $*"; }
fail() { echo "   FAIL  $*" >&2; exit 1; }

caddyfile() {
  printf '{\n\tservers {\n\t\ttrusted_proxies cloudflare {\n%b\t\t}\n\t}\n}\n:8080\n' "$1" > "$WORKDIR/Caddyfile"
}

expect_valid() {
  caddyfile "$2"
  "$CADDY" validate --adapter caddyfile --config "$WORKDIR/Caddyfile" >/dev/null 2>&1 || fail "$1"
  pass "valid    $1"
}

expect_invalid() {
  caddyfile "$2"
  if "$CADDY" validate --adapter caddyfile --config "$WORKDIR/Caddyfile" >/dev/null 2>"$WORKDIR/err"; then
    fail "$1: accepted"
  fi
  grep -qF "$3" "$WORKDIR/err" || fail "$1: expected \"$3\" in: $(cat "$WORKDIR/err")"
  pass "invalid  $1"
}

grep -qFx http.ip_sources.cloudflare <<< "$("$CADDY" list-modules)" || fail "module not registered"
pass "module registered"

caddyfile '\t\t\tinterval 12h\n\t\t\ttimeout 15s\n'
grep -qF '"trusted_proxies":{"interval":43200000000000,"source":"cloudflare","timeout":15000000000}' \
  <<< "$("$CADDY" adapt --adapter caddyfile --config "$WORKDIR/Caddyfile" 2>/dev/null)" || fail "adapted JSON"
pass "adapts to JSON"

expect_valid   "defaults"             ''
expect_valid   "interval and timeout" '\t\t\tinterval 12h\n\t\t\ttimeout 15s\n'
expect_invalid "interval too short"   '\t\t\tinterval 10s\n'                   'below the minimum'
expect_invalid "timeout too long"     '\t\t\ttimeout 10m\n'                    'exceeds the maximum'
expect_invalid "timeout > interval"   '\t\t\tinterval 1m\n\t\t\ttimeout 2m\n' 'exceeds interval'
expect_invalid "unknown option"       '\t\t\turl https://example.com\n'        'unrecognized'
