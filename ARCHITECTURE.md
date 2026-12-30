# caddy-cloudflare-ip: architecture

For anyone who changes or reviews the code. The [README](README.md) describes what the module does, with its
configuration and logs. This file holds only what neither the README nor the code says: why it works this way, what it
relies on, what must always hold, and which trade-offs are deliberate.

## Scope and load

- It only supplies ranges. Caddy decides what to do with them.
- Caddy asks for the ranges for every request, so that path takes no lock, and allocates only after the ranges changed.
- Cloudflare's lists have about 20 ranges, and rarely change.
- The lists are treated as hostile, because a bad one would let others choose their client IP. The operator's own ranges
  aren't.

## Map

```text
cloudflareip.go      the Caddy module: configuration, and Cloudflare's ranges combined with the operator's own
feed.go              the loop that keeps Cloudflare's ranges up to date, shared by all configs
internal/ranges      downloads and checks the lists, and embeds the snapshot
cmd/update-ranges    refreshes the snapshot
tests/smoke.sh       tests a Caddy binary with the module against tests/fake_cloudflare.py
```

## One feed for the whole process

Caddy creates a new module instance for each server and at every config reload, and provisions the new config before it
cleans up the old one. So the instances (`Source`) share one `feed`:

- The first source starts the feed, and the last one stops it. In between, a reload neither downloads the lists again nor
  goes back to the snapshot.
- The feed keeps its ranges when it stops, so a later config doesn't start from the snapshot either.
- It logs through the newest source, so that the messages follow a reload to the new config's logs. `caddy.Log()` doesn't
  work here: Caddy also replaces that logger for a config that then fails to load, and doesn't switch back.

`refresh` stores a new pointer only if the ranges changed. A source combines them with its own ranges once per pointer.

## What the code relies on

This was checked in the source of Caddy v2.11.9 and Go 1.27.5. Check it again before you raise the versions in `go.mod`.

- `net/http` goes on connecting after a request's context has ended, so that another request could use the connection. So
  each connection has its own deadline, which also covers the setup through a proxy and the TLS handshake. Setting it
  takes a custom `DialContext`, which turns HTTP/2 off. That doesn't matter for two small files.
- Caddy calls `Cleanup` even if `Provision` failed. A source that never used the feed must not release it, because the
  running config still needs it.
- `trusted_proxies` takes any module in `http.ip_sources` and asserts that it's a `caddyhttp.IPRangeSource`. The compiler
  doesn't check this here, because the code doesn't import `caddyhttp`. The smoke test does.
- Caddy only reads the slice from `GetIPRanges`. Its capacity is clipped anyway, so that an `append` copies it.
- Module JSON is decoded strictly, so an unknown option fails to load instead of being ignored.
- With a trusted proxy, Caddy takes the first valid address in the headers of `client_ip_headers`, which is
  `X-Forwarded-For` by default. Cloudflare appends to that header, but sets `CF-Connecting-IP` itself.
- The `go` directive and the Caddy version in `go.mod` are minimums for everyone who builds the module. xcaddy refuses to
  build an older Caddy with it, and Caddy's builder images set `GOTOOLCHAIN=local`, so they can't download a newer Go.

## What must always hold

Each of these has a test.

1. Besides the operator's own ranges, only the snapshot and lists that passed every check are trusted.
2. Both lists are replaced together, or neither is. The files of the snapshot are written only once both lists are
   downloaded and valid.
3. A failed download changes nothing, and there are always ranges: the snapshot is valid, and an empty list is not.
4. The lists come only over HTTPS, from a server with a valid certificate, and without following redirects.
5. A reload doesn't restart the feed, and neither a config that fails to load nor its cleanup stops it.
6. Once the last config that uses the module is gone, the loop stops, and a connection that's still open ends within 30
   seconds. A download that finishes later doesn't replace newer ranges.
7. A download takes 30 seconds at most, and the next one starts at most an hour later.
8. A server can't fill the log or the memory: the response, its headers, and the length of an error are limited.
9. Every failure, every change, and the first success after a start or a failure are logged. Other successes aren't.
10. `private_ranges` is the same as in Caddy.
11. An unknown option fails to load, instead of being ignored.

## Deliberate trade-offs

These are decisions. Reopen one only if a new fact breaks its premise.

- **A wrong list is trusted if it's well formed.** Nothing tells a mistake at Cloudflare from a real change. A limit on
  how much may change would one day block a real one, and visitors would then get Cloudflare's addresses. The limits of
  `/10` and `/24` leave room for growth, and only rule out the worst.
- **Caddy starts with the snapshot instead of failing,** although Caddy's documentation says that a source should fail if it
  can't get its ranges. An outage at Cloudflare must not keep Caddy from starting. Until the first download, the module may
  miss new ranges, or trust some that Cloudflare gave up since the release.
- **Downloaded lists aren't stored on disk.** After a restart, the snapshot is used until the first download. A file would
  be one more input to check and protect.
- **There are no options for the interval and the time limit.** Lists that rarely change don't need other values, and with
  one set of values, one feed is enough.
- **`private_ranges` is a copy.** Importing `caddyhttp` for it would raise the indirect dependencies from 28 to 141. The
  smoke test fails if Caddy changes its ranges.
- **Renovate updates `go.mod` only for security fixes,** because its versions are minimums. CI also tests with the newest
  Go and the newest Caddy.
- **Security fixes are released without approval.** Once CI passes, Renovate merges them at once, and other updates
  except major ones 3 days after their release. Only the ones in `go.mod` cause a release, but the others include the
  GitHub Actions of the release job, which can write to the repository. The owner chose this on 2026-12-30.
- **A new snapshot always needs approval,** because it changes who is trusted in every build. A weekly workflow only opens
  the pull request, and closes it if Cloudflare takes the change back.

## Testing, build, and release

- Unit tests use no framework. The ones for the feed run on a fake clock, with `testing/synctest`.
- The smoke test takes over 30 seconds, because it waits for the first retry. It uses the PROXY protocol to connect from
  any address, and `HTTPS_PROXY` and `SSL_CERT_FILE` to put a fake Cloudflare in the place of the real one. So the module
  needs no settings that exist only for tests.
- CI runs the commands in the README's [Development](README.md#development) section, and also `go mod tidy -diff` and
  `govulncheck`. It tests with the Go version in `go.mod` and the newest one, and with the Caddy version in `go.mod` and
  the newest one. The run's summary shows the coverage. It's only for information: no minimum is enforced.
- Without these tools, use the images `golang:<version from go.mod>` and
  `golangci/golangci-lint:<version from ci.yml>-alpine`.
- To refresh the snapshot by hand, run `go run ./cmd/update-ranges`.
- A push to `master` releases if the code, the snapshot, or a dependency changed since the last tag, or if there's no tag
  yet. To release anyway, run the CI workflow by hand on `master`. Only the newest commit is released, so a rerun of an
  older run can't bring back code that was reverted.
- `SERIES` in `ci.yml` is the lowest major and minor version of the next release. Raise its minor version in a pull request
  with a new feature. Otherwise the change is released as a patch. Raising it alone releases nothing.
- A change is breaking if operators must change their configuration. Needing a newer Caddy or Go isn't. A breaking change
  needs v2, and from then on, Go needs the major version in the module's path, which also changes everyone's build command.
  So the release job refuses such a `SERIES` until the path and that check are changed too.
- Go's module proxy keeps every version forever, even if its tag is deleted, so a version is never used again. If the proxy
  doesn't answer, the job fails and releases nothing.

## Conventions

- Priorities, in this order: correct, safe, tested, fast, lean.
- Short, idiomatic Go. Defaults and the standard library come before custom code.
- Comments only for a *why* that isn't obvious, such as a security reason or surprising behavior in Caddy. A clearer name
  beats a comment.
- Errors get context where the callee doesn't already give it.
- Tests: arrange, act, assert. Each covers one behavior and is named after it. A test for a rejection also checks the
  reason, because another check could reject the same input first.
- Each `//nolint` names the rule and the reason.
- A reported problem needs a concrete failing case.
