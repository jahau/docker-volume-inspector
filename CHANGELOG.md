# Changelog

## Unreleased

First implementation, under review.

- Read-only volume inspection through the official Docker Go client
  (`github.com/moby/moby/client`, API version negotiation 1.40–1.57). All requests pass a
  `GET`-only allowlist before they are sent; mutating client methods are unreachable.
- Container-to-volume mapping for running and stopped containers, including bind mounts of a
  volume's directory, which Docker itself does not count. Cross-checked against the daemon's
  `dangling` filter.
- Categories: `in-use`, `stopped-only`, `unreferenced`, `anonymous-unreferenced`, `unknown`.
  No volume is ever called safe to delete; each comes with the checks a human must make.
- Optional sizes (`--sizes`) from the daemon's `/system/df`, with explicit `unavailable` reasons
  for plugin drivers, mount-option-backed `local` volumes, `-1` sizes and failed queries.
- Terminal report, versioned JSON report/snapshot (`--json`), `show` and `compare` commands.
  Output is deterministic; the timestamp is controllable (`--timestamp`, `SOURCE_DATE_EPOCH`).
- Host paths, driver option values and path-like labels are redacted by default
  (`--show-host-paths` to opt out); mount credentials are always masked.
- Optional dashboard (`serve`): loopback only, Host-header check, `GET` only, no scripts,
  embedded assets.
- Clear errors and exit status 3 for permission denied, unreachable daemon, refused requests and
  unsupported API versions. Docker contexts are resolved like the docker CLI (non-TLS).
- Mocked Engine API tests, fixture and golden report tests, integration tests against a disposable
  daemon in CI, reproducible release archives with third-party licences.
