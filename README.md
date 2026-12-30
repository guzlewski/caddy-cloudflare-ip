# caddy-cloudflare-ip

caddy-cloudflare-ip is a [Caddy](https://caddyserver.com) module for servers behind Cloudflare. It tells Caddy which
connections come from [Cloudflare's IP ranges](https://www.cloudflare.com/ips/), so that Caddy logs and matches your
visitors' IP addresses instead of Cloudflare's.

It downloads the ranges every hour, checks them before it trusts them, and has a built-in copy for when Cloudflare
can't be reached.

## Install

Build Caddy v2.11.9 or later with the module, using [xcaddy](https://github.com/caddyserver/xcaddy):

```sh
xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip
```

To confirm that it's included, run `./caddy list-modules | grep cloudflare`. The output is
`http.ip_sources.cloudflare`. [WeidiDeng/caddy-cloudflare-ip](https://github.com/WeidiDeng/caddy-cloudflare-ip) uses
the same name, so build Caddy with only one of the two.

## Configure

Add this to the global options of your Caddyfile:

```caddyfile
{
	servers {
		trusted_proxies cloudflare
		client_ip_headers CF-Connecting-IP
	}
}
```

Don't leave out `client_ip_headers CF-Connecting-IP`. Without it, Caddy takes the first address in `X-Forwarded-For`,
and visitors can put any address there.

### Trust other proxies too

List them after `cloudflare`:

```caddyfile
trusted_proxies cloudflare private_ranges 198.51.100.7 2001:db8::/32
```

`private_ranges` stands for the same private ranges as in Caddy's own `static` source. Your ranges are trusted as you
write them. Only the downloaded ones are checked.

Caddy then also believes the `CF-Connecting-IP` header from these addresses. So your other proxies must remove it from
requests that don't come from Cloudflare. Otherwise, their visitors can choose their own IP address.

### Use JSON

Add both settings to your server in `apps.http.servers`:

```json
"trusted_proxies": {
	"source": "cloudflare",
	"ranges": ["10.0.0.0/8", "198.51.100.7"]
},
"client_ip_headers": ["CF-Connecting-IP"]
```

`ranges` is optional, and trusts other proxies too. `private_ranges` works only in a Caddyfile, so list the ranges
themselves. As in a Caddyfile, don't leave out `client_ip_headers`.

## Logs

The messages come from the logger `http.ip_sources.cloudflare`:

| Level | Message | Meaning |
| --- | --- | --- |
| `info` | `Cloudflare IP ranges are up to date` | The first download after a start or a failure worked, and changed nothing. |
| `info` | `Cloudflare IP ranges updated` | The ranges changed. `ranges` has all of Cloudflare's ranges that are trusted now. |
| `warn` | `keeping the last good Cloudflare IP ranges` | A download failed, or a list wasn't valid. `error` says why, and `retry_in` is the number of seconds until the next try. |

A warning now and then is harmless. If they don't stop, check that Caddy can reach `https://www.cloudflare.com`. If it
needs a proxy for that, set `HTTPS_PROXY` in its environment.

## Security

Whoever is in the trusted ranges can tell Caddy any client IP. That's why the module rejects a downloaded list if any
range in it is:

- not valid, or not public, such as a private or reserved one
- broader than `/10` for IPv4 or `/24` for IPv6

These checks can't tell whether a public range really belongs to Cloudflare. For that, the module relies on Cloudflare's
website and its certificate.

If one range fails, or either list can't be downloaded, both lists stay as they were. The next try is after 30 seconds,
then after twice as long each time, up to an hour.

The module doesn't block anyone. If visitors can reach your server without going through Cloudflare, Caddy still
serves them, under their own IP address.

Report vulnerabilities as described in the [security policy](SECURITY.md).

## Update

Every change to the module is released as a new version, also when Cloudflare's ranges change, to update the built-in
copy. You don't need that release to get the new ranges, because Caddy downloads them.

If you build Caddy in a Dockerfile, [Renovate](https://docs.renovatebot.com) can update the version with its preset
[`customManagers:dockerfileVersions`](https://docs.renovatebot.com/presets-customManagers/#custommanagersdockerfileversions):

```dockerfile
# renovate: datasource=go depName=github.com/guzlewski/caddy-cloudflare-ip
ARG CLOUDFLARE_IP_VERSION=v1.0.0
RUN xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip@${CLOUDFLARE_IP_VERSION}
```

## Development

[ARCHITECTURE.md](ARCHITECTURE.md) explains why the code is built this way, what it relies on in Caddy, and which
trade-offs are deliberate.

To test your changes, run the following commands. The smoke test needs curl 8.2 or later, OpenSSL, and Python 3.

```sh
go test -race ./...
golangci-lint run
xcaddy build --with github.com/guzlewski/caddy-cloudflare-ip=.
tests/smoke.sh ./caddy
```

## License

caddy-cloudflare-ip is licensed under the [MIT License](LICENSE).
