#!/usr/bin/env bash
# Usage: tests/smoke.sh CADDY_BINARY
set -euo pipefail

CADDY=$(realpath "${1:?usage: tests/smoke.sh CADDY_BINARY}")
WORKDIR=$(mktemp -d)
trap 'rm -rf "$WORKDIR"' EXIT

pass() { echo "   ok    $*"; }
fail() { echo "   FAIL  $*" >&2; exit 1; }

caddyfile() {
  cat > "$WORKDIR/Caddyfile" <<EOF
{
	admin off
	servers {
		trusted_proxies $(printf '%b' "$1")
		client_ip_headers CF-Connecting-IP
	}
}
http://127.0.0.1:8080 {
	respond {client_ip}
}
EOF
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

adapted() {
  caddyfile "$1"
  "$CADDY" adapt --adapter caddyfile --config "$WORKDIR/Caddyfile" 2>/dev/null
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

grep -qF '"trusted_proxies":{"interval":43200000000000,"source":"cloudflare","timeout":15000000000}' \
  <<< "$(adapted 'cloudflare {\ninterval 12h\ntimeout 15s\n}')" || fail "adapted JSON"
grep -qF '"trusted_proxies":{"ranges":["192.168.0.0/16","172.16.0.0/12","10.0.0.0/8","127.0.0.1/8","fd00::/8","::1"],"source":"cloudflare"}' \
  <<< "$(adapted 'cloudflare private_ranges')" || fail "adapted JSON with private_ranges"
pass "adapts to JSON"

expect_valid   "defaults"             'cloudflare'
expect_valid   "interval and timeout" 'cloudflare {\ninterval 12h\ntimeout 15s\n}'
expect_valid   "private ranges"       'cloudflare private_ranges 198.51.100.7'
expect_invalid "interval too short"   'cloudflare {\ninterval 10s\n}'               'below the minimum'
expect_invalid "timeout too long"     'cloudflare {\ntimeout 10m\n}'                'exceeds the maximum'
expect_invalid "timeout > interval"   'cloudflare {\ninterval 1m\ntimeout 2m\n}'    'exceeds interval'
expect_invalid "unknown option"       'cloudflare {\nurl https://example.com\n}'    'unrecognized'
expect_invalid "invalid range"        'cloudflare 10.0.0.0/33'                      'invalid range'

expect_client_ip "loopback not trusted by default"    'cloudflare'                '127.0.0.1'
expect_client_ip "loopback trusted via private_ranges" 'cloudflare private_ranges' '203.0.113.7'

printf '\nAll smoke tests passed for %s.\n' "$CADDY"
