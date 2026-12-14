# caddy-cloudflare-ip

A security-hardened Caddy module that supplies [Cloudflare's IP ranges](https://www.cloudflare.com/ips/) to
[`trusted_proxies`](https://caddyserver.com/docs/caddyfile/options#trusted-proxies). Drop-in replacement for
[WeidiDeng/caddy-cloudflare-ip](https://github.com/WeidiDeng/caddy-cloudflare-ip): same module ID, Caddyfile syntax and
JSON fields, so don't build both into one Caddy. It can also trust your own ranges alongside Cloudflare's.

## Usage

```sh
xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip/src
```

```caddyfile
{
	servers {
		trusted_proxies cloudflare {
			interval 12h
			timeout 15s
		}
		client_ip_headers CF-Connecting-IP
	}
}
```

Keep `client_ip_headers CF-Connecting-IP`: without it Caddy reads `X-Forwarded-For`, which Cloudflare appends to, so
its first entry is whatever the client sent.

| Option     | Default | Bounds                    |
|------------|---------|---------------------------|
| `interval` | `1h`    | ≥ `1m`                    |
| `timeout`  | `30s`   | > 0, ≤ `5m`, ≤ `interval` |

To also trust other proxies, list them after `cloudflare`, as with Caddy's `static` source: `private_ranges` adds
Caddy's private ranges (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `127.0.0.0/8`, `fd00::/8`, `::1`), and any
CIDR or IP adds itself.

```caddyfile
trusted_proxies cloudflare private_ranges 198.51.100.7 {
	interval 12h
}
```

These come from your config, so they are trusted as written; only the downloaded lists are validated.

## Hardening

`trusted_proxies` decides who may set the client IP, so the downloaded lists are treated as untrusted:

- A list is accepted only if every entry is a canonical CIDR of the right family, public unicast, not overlapping any
  special-purpose range (private, loopback, CGNAT, link-local, multicast, documentation, …) and no broader than IPv4 /10
  or IPv6 /24.
- The response must be `200 text/plain`, at most 64 KiB and 256 entries; redirects are not followed.
- Both lists must pass, otherwise the last good list is kept and the refresh is retried with backoff.
- An embedded snapshot is served until the first download succeeds, so Caddy never runs with an empty list.

## Updates

- Renovate updates dependencies and automerges non-major updates once CI passes.
- Every change to `go.mod`, `go.sum` or `src/` (except tests and `src/cmd`) merged to `master` is released as the
  next patch version. Run the CI workflow manually for a minor or major release.
- Weekly, a workflow opens a pull request when Cloudflare's lists change. It is never merged automatically.

Consumers building with xcaddy get updates from Renovate through
[`customManagers:dockerfileVersions`](https://docs.renovatebot.com/presets-customManagers/#custommanagersdockerfileversions):

```dockerfile
# renovate: datasource=go depName=github.com/guzlewski/caddy-cloudflare-ip
ARG CLOUDFLARE_IP_VERSION=v0.1.0
RUN xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip/src@${CLOUDFLARE_IP_VERSION}
```

## Development

```sh
go test -race ./...
go run ./src/cmd/update-ranges   # refresh the embedded snapshot
tests/smoke.sh path/to/caddy      # end-to-end checks against a Caddy build
```

## License

MIT
