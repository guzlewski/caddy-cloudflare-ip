# caddy-cloudflare-ip

caddy-cloudflare-ip is a Caddy module for servers behind Cloudflare. It supplies
[Cloudflare's IP ranges](https://www.cloudflare.com/ips/) to
[`trusted_proxies`](https://caddyserver.com/docs/caddyfile/options#trusted-proxies), so Caddy logs and matches the
real client IP instead of Cloudflare's. It treats the downloaded lists as untrusted, and it can trust your own
ranges alongside Cloudflare's.

It's a drop-in replacement for [WeidiDeng/caddy-cloudflare-ip](https://github.com/WeidiDeng/caddy-cloudflare-ip),
with the same Caddyfile syntax and JSON fields. Both register the module ID `http.ip_sources.cloudflare`, so build
Caddy with only one of them.

## Install

1. Build Caddy with the module:

   ```sh
   xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip
   ```

2. Confirm that the build includes the module:

   ```sh
   ./caddy list-modules | grep cloudflare
   ```

   The output is `http.ip_sources.cloudflare`.

Versions up to `v0.1.2` are imported as `github.com/guzlewski/caddy-cloudflare-ip/src`.

## Configure

Add the source to the global options of your Caddyfile:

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

Keep `client_ip_headers CF-Connecting-IP`. Without it, Caddy reads `X-Forwarded-For`, which Cloudflare appends
to, so its first entry is whatever the client sent.

The source has the following options:

| Option | Description | Default | Allowed values |
|---|---|---|---|
| `interval` | Time between downloads of the lists. | `1h` | At least `1m`. |
| `timeout` | Time limit for downloading both lists. | `30s` | More than `0`, at most `5m`, and at most `interval`. |

### Trust other proxies too

To trust other proxies as well, list them after `cloudflare`, as with Caddy's `static` source:

```caddyfile
trusted_proxies cloudflare private_ranges 198.51.100.7 {
	interval 12h
}
```

- `private_ranges` adds Caddy's private ranges: `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`,
  `127.0.0.0/8`, `fd00::/8`, and `::1`.
- A CIDR or an IP address adds itself.

These ranges come from your configuration, so the module trusts them as written and validates only the downloaded
lists.

### Use JSON

In a JSON configuration, set the source in `trusted_proxies` of a server in `apps.http.servers`:

```json
"trusted_proxies": {
	"source": "cloudflare",
	"interval": "12h",
	"timeout": "15s",
	"ranges": ["10.0.0.0/8", "198.51.100.7"]
}
```

`private_ranges` works only in a Caddyfile. In JSON, list the ranges in `ranges`.

## Hardening

`trusted_proxies` decides who may set the client IP, so the module treats the downloaded lists as untrusted:

- It accepts a list only if every entry is a canonical CIDR of the right family and public unicast, doesn't
  overlap any special-purpose range (for example private, loopback, CGNAT, link-local, multicast, or
  documentation ranges), and is no broader than IPv4 `/10` or IPv6 `/24`.
- It requires a `200` response with `text/plain`, at most 64 KiB, and at most 256 entries. It doesn't follow
  redirects.
- It replaces the lists only when both pass. Otherwise, it keeps the last good lists and retries after 30 seconds,
  doubling the delay each time up to `interval`.
- It uses an embedded snapshot until the first download succeeds, so Caddy never runs with an empty list.

## Updates

Every change to the module's code that's merged to `master` is released as the next patch version. Every week, a
workflow opens a pull request when Cloudflare's lists change, and that pull request is never merged automatically.

If you build Caddy with xcaddy in a Dockerfile, Renovate can update the module for you through
[`customManagers:dockerfileVersions`](https://docs.renovatebot.com/presets-customManagers/#custommanagersdockerfileversions):

```dockerfile
# renovate: datasource=go depName=github.com/guzlewski/caddy-cloudflare-ip
ARG CLOUDFLARE_IP_VERSION=v0.1.3
RUN xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip@${CLOUDFLARE_IP_VERSION}
```

## Development

The repository has the following layout:

```text
*.go                  the Caddy module and the refresher that downloads the lists
internal/ranges       downloads and validates the lists, and embeds the snapshot
cmd/update-ranges     refreshes the embedded snapshot
tests/smoke.sh        end-to-end checks against a Caddy build
```

To test your changes, you need Go, [xcaddy](https://github.com/caddyserver/xcaddy),
[golangci-lint](https://golangci-lint.run), and curl. Run the following commands:

```sh
go test -race ./...
golangci-lint run
xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip=.
tests/smoke.sh ./caddy
```

To refresh the embedded snapshot, run `go run ./cmd/update-ranges`.

Renovate keeps the dependencies up to date. After CI passes, it merges updates other than major ones
automatically, 3 days after their release, and security fixes without waiting. For a minor or major release, run the CI workflow manually and choose the part of
the version to increase.

## License

caddy-cloudflare-ip is licensed under the [MIT License](LICENSE).
