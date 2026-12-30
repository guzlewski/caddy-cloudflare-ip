# Instructions for agents

caddy-cloudflare-ip decides who may tell Caddy a visitor's IP address. A mistake can let anyone choose theirs, and get
past rules that go by it. When a list is in doubt, the last good one must stay.

## Before you change code

Read [ARCHITECTURE.md](ARCHITECTURE.md), above all these sections:

- [What must always hold](ARCHITECTURE.md#what-must-always-hold): each item has a test. Keep it that way.
- [Deliberate trade-offs](ARCHITECTURE.md#deliberate-trade-offs): these are decisions, not bugs to fix.
- [What the code relies on](ARCHITECTURE.md#what-the-code-relies-on): how Caddy behaves. Check a new assumption in its
  source, for the version named there, and add it.
- [Conventions](ARCHITECTURE.md#conventions): follow them.

## Never

- Push to `master`, unless you were asked to release. A push can release a new version, and Go's module proxy keeps it
  forever. Work on a branch.
- Try out broken code in the repository. Use a copy outside it.
- Edit the snapshot in `internal/ranges/data` by hand. Run `go run ./cmd/update-ranges`.
- Raise a version in `go.mod` without a need for it. It's a minimum for everyone who builds the module.

## Before you finish

- Run the commands in the README's [Development](README.md#development) section, `go mod tidy -diff`, and `govulncheck`
  as in `ci.yml`. If a tool is missing, [Testing, build, and release](ARCHITECTURE.md#testing-build-and-release)
  names the images to use instead. Say which commands you couldn't run.
- Update the docs in the same change. The [README](README.md) owns what operators see: setup, configuration, and logs.
  ARCHITECTURE.md owns the reasons. Don't repeat one in the other.
- If you change a log message or its keys, update the README and `tests/smoke.sh`, which quote them.
- If you add a feature or a breaking change, follow
  [Testing, build, and release](ARCHITECTURE.md#testing-build-and-release).
