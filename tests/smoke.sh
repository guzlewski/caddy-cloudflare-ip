#!/usr/bin/env bash
# Usage: tests/smoke.sh CADDY_BINARY
set -euo pipefail

CADDY=$(realpath "${1:?usage: tests/smoke.sh CADDY_BINARY}")
WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT

pass() { echo "   ok    $*"; }
fail() { echo "   FAIL  $*" >&2; exit 1; }

caddyfile() {
  printf '{\n\tadmin off\n\tservers {\n\t\ttrusted_proxies %b\n\t\tclient_ip_headers CF-Connecting-IP\n\t}\n}\nhttp://127.0.0.1:8080 {\n\trespond {client_ip}\n}\n' \
    "$1" > "$WORKDIR/Caddyfile"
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

expect_client_ip() {
  caddyfile "$2"
  "$CADDY" run --adapter caddyfile --config "$WORKDIR/Caddyfile" >"$WORKDIR/log" 2>&1 &
  local pid=$! got
  got=$(curl -fsS --retry 20 --retry-connrefused --retry-delay 1 -H 'CF-Connecting-IP: 203.0.113.7' http://127.0.0.1:8080 2>"$WORKDIR/err") || true
  kill "$pid" 2>/dev/null || true
  wait "$pid" || true
  [ "$got" = "$3" ] || fail "$1: client IP \"$got\", expected \"$3\"; $(cat "$WORKDIR/err" "$WORKDIR/log")"
  pass "client   $1"
}

grep -qFx http.ip_sources.cloudflare <<< "$("$CADDY" list-modules)" || fail "module not registered"
pass "module registered"

adapted() {
  caddyfile "$1"
  "$CADDY" adapt --adapter caddyfile --config "$WORKDIR/Caddyfile" 2>/dev/null
}
grep -qF '"trusted_proxies":{"interval":43200000000000,"source":"cloudflare","timeout":15000000000}' \
  <<< "$(adapted 'cloudflare {\n\t\t\tinterval 12h\n\t\t\ttimeout 15s\n\t\t}')" || fail "adapted JSON"
grep -qF '"trusted_proxies":{"ranges":["192.168.0.0/16","172.16.0.0/12","10.0.0.0/8","127.0.0.1/8","fd00::/8","::1"],"source":"cloudflare"}' \
  <<< "$(adapted 'cloudflare private_ranges')" || fail "adapted JSON with private_ranges"
pass "adapts to JSON"

expect_valid   "defaults"             'cloudflare'
expect_valid   "interval and timeout" 'cloudflare {\n\t\t\tinterval 12h\n\t\t\ttimeout 15s\n\t\t}'
expect_valid   "private ranges"       'cloudflare private_ranges 198.51.100.7'
expect_invalid "interval too short"   'cloudflare {\n\t\t\tinterval 10s\n\t\t}'                   'below the minimum'
expect_invalid "timeout too long"     'cloudflare {\n\t\t\ttimeout 10m\n\t\t}'                    'exceeds the maximum'
expect_invalid "timeout > interval"   'cloudflare {\n\t\t\tinterval 1m\n\t\t\ttimeout 2m\n\t\t}' 'exceeds interval'
expect_invalid "unknown option"       'cloudflare {\n\t\t\turl https://example.com\n\t\t}'        'unrecognized'
expect_invalid "invalid range"        'cloudflare 10.0.0.0/33'                                    'invalid range'

expect_client_ip "loopback not trusted by default"    'cloudflare'                '127.0.0.1'
expect_client_ip "loopback trusted via private_ranges" 'cloudflare private_ranges' '203.0.113.7'
