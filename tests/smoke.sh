#!/usr/bin/env bash
# Usage: tests/smoke.sh CADDY_BINARY
# Needs curl 8.2 or later, openssl, and Python 3, but no network. Takes over 30 seconds, until the module retries a download.
set -euo pipefail

CADDY=$(realpath "${1:?usage: tests/smoke.sh CADDY_BINARY}")
HERE=$(dirname "$(realpath "$0")")
WORKDIR=$(mktemp -d)
CADDY_PID=
FAKE_PID=
cleanup() {
  for pid in $CADDY_PID $FAKE_PID; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  rm -rf "$WORKDIR"
}
trap cleanup EXIT

section() { printf '\n== %s\n' "$*"; }
pass()    { echo "   ok    $*"; }
fail() {
  echo "   FAIL  $*" >&2
  if [ -s "$WORKDIR/log" ]; then cat "$WORKDIR/log" >&2; fi
  exit 1
}

# poll SECONDS COMMAND...: retries the command until it succeeds
poll() {
  local end=$((SECONDS + $1)); shift
  while [ "$SECONDS" -lt "$end" ]; do
    "$@" && return
    sleep 0.2
  done
  return 1
}

# caddyfile SOURCE: \n and \t in SOURCE are a line break and a tab
caddyfile() {
  cat > "$WORKDIR/Caddyfile" <<EOF
{
	admin 127.0.0.1:$ADMIN_PORT
	servers {
		listener_wrappers {
			proxy_protocol {
				allow 127.0.0.1/32
			}
		}
		trusted_proxies $(printf '%b' "$1")
		client_ip_headers CF-Connecting-IP
	}
}
http://127.0.0.1:$PORT {
	respond {client_ip}
}
EOF
}

# caddy COMMAND SOURCE
caddy() {
  caddyfile "$2"
  "$CADDY" "$1" --adapter caddyfile --config "$WORKDIR/Caddyfile" 2> "$WORKDIR/err"
}

expect_valid() {
  caddy validate "$2" > /dev/null || fail "$1: $(cat "$WORKDIR/err")"
  pass "valid    $1"
}

# has_error TEXT: Caddy logs errors as JSON, which escapes their quotes
has_error() { sed 's/\\//g' "$WORKDIR/err" | grep -F "$1" > /dev/null; }

expect_invalid() {
  if caddy validate "$2" > /dev/null; then fail "$1: accepted"; fi
  has_error "$3" || fail "$1: expected \"$3\" in: $(cat "$WORKDIR/err")"
  pass "invalid  $1"
}

adapted_ranges() {
  caddy adapt "$1" | python3 -c 'import json, sys; print(*json.load(sys.stdin)["apps"]["http"]["servers"]["srv0"]["trusted_proxies"]["ranges"])'
}

# client_ip ADDRESS: what Caddy takes for the client's IP if ADDRESS connects and names 203.0.113.7 as the client.
# The PROXY protocol gives the connection that address.
client_ip() {
  curl -fsS --noproxy '*' --max-time 5 --haproxy-clientip "$1" -H 'CF-Connecting-IP: 203.0.113.7' "http://127.0.0.1:$PORT" 2> "$WORKDIR/err"
}
trusts() { [ "$(client_ip "$1")" = 203.0.113.7 ]; }

expect_trusted() {
  trusts "$2" || fail "$1: $2 isn't trusted: \"$(client_ip "$2")\" $(cat "$WORKDIR/err")"
  pass "trusted  $1"
}

expect_untrusted() {
  local got
  got=$(client_ip "$2") || true
  [ "$got" = "$2" ] || fail "$1: client IP \"$got\", want $2 $(cat "$WORKDIR/err")"
  pass "ignored  $1"
}

expect_log() {
  poll 5 grep -qF "$1" "$WORKDIR/log" || fail "the log lacks: $1"
  pass "log      $1"
}

requests() { wc -l < "$WORKDIR/requests"; }

read -r PORT ADMIN_PORT < <(python3 -c '
import socket
sockets = [socket.create_server(("127.0.0.1", 0)) for _ in range(2)]
print(*[s.getsockname()[1] for s in sockets])')

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 -subj /CN=smoke \
  -addext subjectAltName=DNS:www.cloudflare.com -keyout "$WORKDIR/key.pem" -out "$WORKDIR/cert.pem" 2> /dev/null
printf '8.8.8.0/24\n0.0.0.0/0\n' > "$WORKDIR/ips-v4"
echo 2606:4700::/32 > "$WORKDIR/ips-v6"
python3 "$HERE/fake_cloudflare.py" "$WORKDIR" & FAKE_PID=$!
poll 10 test -s "$WORKDIR/port" || fail "the fake Cloudflare did not start"
HTTPS_PROXY="http://127.0.0.1:$(cat "$WORKDIR/port")"
export HTTPS_PROXY SSL_CERT_FILE="$WORKDIR/cert.pem"
export XDG_CONFIG_HOME="$WORKDIR" XDG_DATA_HOME="$WORKDIR"

section "Configuration"

grep -qFx http.ip_sources.cloudflare <<< "$("$CADDY" list-modules)" || fail "module not registered"
pass "module registered"

ours=$(adapted_ranges 'cloudflare private_ranges') || fail "can't read the module's private_ranges: $(cat "$WORKDIR/err")"
caddys=$(adapted_ranges 'static private_ranges') || fail "can't read Caddy's private_ranges: $(cat "$WORKDIR/err")"
[ -n "$caddys" ] && [ "$ours" = "$caddys" ] || fail "private_ranges is \"$ours\", but in Caddy \"$caddys\""
pass "private_ranges is the same as in Caddy"

expect_valid   "defaults"                   'cloudflare'
expect_valid   "own ranges"                 'cloudflare private_ranges 198.51.100.7 2001:db8::/32'
expect_invalid "invalid range"              'cloudflare 10.0.0.0/33'          'invalid range "10.0.0.0/33"'
expect_invalid "unknown option"             'cloudflare {\n\tinterval 12h\n}' 'unrecognized option "interval"'

caddy adapt cloudflare | sed 's/"source":"cloudflare"/"interval":"12h",&/' > "$WORKDIR/unknown.json"
if "$CADDY" validate --config "$WORKDIR/unknown.json" > /dev/null 2> "$WORKDIR/err"; then fail "unknown JSON option: accepted"; fi
has_error 'unknown field "interval"' || fail "unknown JSON option: $(cat "$WORKDIR/err")"
pass "invalid  unknown JSON option"

section "A list that isn't valid"

caddyfile cloudflare
"$CADDY" run --adapter caddyfile --config "$WORKDIR/Caddyfile" > "$WORKDIR/log" 2>&1 & CADDY_PID=$!
poll 10 client_ip 127.0.0.1 > /dev/null || fail "Caddy did not start"
expect_log '"msg":"keeping the last good Cloudflare IP ranges","error":"fetching the IPv4 list: entry 2: 0.0.0.0/0 is broader than /10","retry_in":30'
expect_trusted   "Cloudflare, from the snapshot"         104.16.0.1
expect_untrusted "a range from the invalid list"         8.8.8.1
expect_untrusted "loopback"                              127.0.0.1

section "A failed reload, then a valid list"

if caddy reload 'cloudflare 10.0.0.0/33' > /dev/null; then fail "reloaded an invalid range"; fi
has_error 'invalid range "10.0.0.0/33"' || fail "reload: $(cat "$WORKDIR/err")"
pass "refuses to load an invalid range"
echo 8.8.8.0/24 > "$WORKDIR/ips-v4"
poll 45 trusts 8.8.8.1 || fail "no retry after a failed reload"
expect_trusted   "a new range, after the retry"          8.8.8.1
expect_untrusted "a range that is no longer in the list" 104.16.0.1
expect_log '"msg":"Cloudflare IP ranges updated","ranges":["8.8.8.0/24","2606:4700::/32"]'

section "A reload"

before=$(requests)
caddy reload 'cloudflare private_ranges' > /dev/null || fail "reload: $(cat "$WORKDIR/err")"
expect_trusted   "loopback, from private_ranges"         127.0.0.1
expect_trusted   "the downloaded range"                  8.8.8.1
expect_untrusted "a range only in the snapshot"          104.16.0.1
[ "$(requests)" = "$before" ] || fail "downloaded the lists again"
pass "keeps the downloaded ranges without a new download"

printf '\nAll smoke tests passed for %s.\n' "$CADDY"
