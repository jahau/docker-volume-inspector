# Changelog

All notable changes are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/). The JSON documents have their own schema version; see
[docs/json-format.md](docs/json-format.md).

## [Unreleased]

## [0.2.0] - 2026-12-25

### Added

- Backup coverage reporting (`--backup-manifest FILE` for `scan`, `show` and `serve`): compares
  the discovered volumes with a user-supplied, versioned JSON manifest
  (`docker-volume-inspector/backup-manifest`, schema version 1) and classifies each volume as
  `declared`, `stale` (older than `--backup-max-age`, default `48h`), `missing` or `unknown`
  (duplicate entries, no backup time, `partial`/`failed` status, or a time after the report).
  Manifest entries for volumes not in the report are listed separately.
- Terminal report: a `BACKUP` column and a "Backup coverage" section; dashboard: a column and a
  summary; JSON report: an optional `backupCoverage` object. All of them state that coverage is
  declared by the manifest and does not prove that a backup exists or can be restored.
- Example manifest `examples/backup-manifest.json`.

### Unchanged

- Without `--backup-manifest`, every report format is byte-identical to before. The tool still
  only reads: the manifest file is read, nothing else about backups is touched.

### Security

- Release binaries are built with Go 1.27.5 instead of 1.27.4. It fixes four vulnerabilities in the
  Go standard library (in `encoding/json` and others) that `govulncheck` reported.

## [0.1.0] - 2026-12-10

First release.

### Added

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

[Unreleased]: https://github.com/jahau/docker-volume-inspector/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/jahau/docker-volume-inspector/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/jahau/docker-volume-inspector/releases/tag/v0.1.0
