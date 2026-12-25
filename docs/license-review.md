# License review

Reviewed: 2026-12-09, for the initial implementation. Updated 2026-12-25 for `moby/moby/client` v0.6.4
and `moby/moby/api` v1.57.1: same licence text as before, no `NOTICE` file.

## Project license

MIT (see `LICENSE`), matching the other repositories under the same owner. All dependencies
below use licences that are compatible with distributing an MIT-licensed binary that links them
(Apache-2.0, MIT, BSD-3-Clause), provided their licence texts are shipped with the binary.

## Docker client choice

Since Docker Engine v29 the Go client is published as the `github.com/moby/moby/client` and
`github.com/moby/moby/api` modules (first release v0.1.0 on 2025-11-10). The legacy
`github.com/docker/docker` module stopped at v28.5.2+incompatible (2025-11-05). This project uses `github.com/moby/moby/client` v0.6.4 (latest on 2026-12-25) with automatic API
version negotiation (Engine API 1.40 to 1.57).

## Modules compiled into the binary

From `GOOS=<os> go list -deps ./cmd/docker-volume-inspector` for linux, darwin and windows.
CI fails if a linked module is missing from this table (`lint` job).

| Module | Version | License | Notes |
| --- | --- | --- | --- |
| Go standard library | go1.27.5 | BSD-3-Clause | |
| `github.com/moby/moby/client@v0.6.4` | v0.6.4 | Apache-2.0 | Docker Engine API client |
| `github.com/moby/moby/api@v1.57.1` | v1.57.1 | Apache-2.0 | API types |
| `github.com/containerd/errdefs@v1.0.0` | v1.0.0 | Apache-2.0 | error classes (also used directly) |
| `github.com/containerd/errdefs/pkg@v0.3.0` | v0.3.0 | Apache-2.0 | |
| `github.com/distribution/reference@v0.6.0` | v0.6.0 | Apache-2.0 | |
| `github.com/docker/go-connections@v0.8.2` | v0.8.2 | Apache-2.0 | socket / named-pipe transport |
| `github.com/docker/go-units@v0.5.0` | v0.5.0 | Apache-2.0 | |
| `github.com/moby/docker-image-spec@v1.3.1` | v1.3.1 | Apache-2.0 | |
| `github.com/opencontainers/go-digest@v1.0.0` | v1.0.0 | Apache-2.0 (code); CC-BY-SA-4.0 (docs, not compiled) | |
| `github.com/opencontainers/image-spec@v1.1.1` | v1.1.1 | Apache-2.0 | |
| `github.com/felixge/httpsnoop@v1.1.0` | v1.1.0 | MIT | via otelhttp |
| `github.com/go-logr/logr@v1.4.4` | v1.4.4 | Apache-2.0 | via OpenTelemetry |
| `github.com/go-logr/stdr@v1.2.2` | v1.2.2 | Apache-2.0 | via OpenTelemetry |
| `github.com/cespare/xxhash/v2@v2.3.0` | v2.3.0 | MIT | via OpenTelemetry |
| `go.opentelemetry.io/otel@v1.48.0` | v1.48.0 | Apache-2.0, plus BSD-3-Clause for code derived from Go (both in its LICENSE file) | linked by the client; no exporter is configured (no-op) |
| `go.opentelemetry.io/otel/metric@v1.48.0` | v1.48.0 | Apache-2.0 + BSD-3-Clause (as above) | |
| `go.opentelemetry.io/otel/trace@v1.48.0` | v1.48.0 | Apache-2.0 + BSD-3-Clause (as above) | |
| `go.opentelemetry.io/otel/log@v1.48.0` | v1.48.0 | Apache-2.0 + BSD-3-Clause (as above) | |
| `go.opentelemetry.io/auto/sdk@v1.2.2` | v1.2.2 | Apache-2.0 | |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp@v0.73.0` | v0.73.0 | Apache-2.0 + BSD-3-Clause (as above) | |
| `github.com/Microsoft/go-winio@v0.6.2` | v0.6.2 | MIT | Windows builds only (named pipes) |
| `golang.org/x/sys@v0.50.0` | v0.50.0 | BSD-3-Clause | Windows builds only |

The OpenTelemetry modules are upgraded beyond what `moby/moby/client` v0.6.4 requires (otel
v1.35.0, otelhttp v0.60.0) because `govulncheck` reports GO-2026-6974 as reachable in
`go.opentelemetry.io/otel/trace` v1.35.0 (fixed in v1.47.0). The tests and `govulncheck` pass with
the versions above.

None of these modules ships a `NOTICE` file at the versions above (checked in the module cache),
so Apache-2.0 section 4(d) adds no attribution beyond the licence text.

`go.sum` lists further modules (testify, gotest.tools, grpc, protobuf and others). They are test
or tooling dependencies of the modules above and are not compiled into the binary.

## Distribution

`scripts/build-release.sh` puts this project's `LICENSE`, the Go toolchain's licence as
`LICENSE-Go`, and the `LICENSE*`/`NOTICE*` files of every module linked into that platform's
binary under `third_party/<module path>/` in each archive. The script fails if a linked module has
no licence file. This satisfies the redistribution conditions of Apache-2.0, MIT and BSD-3-Clause.

The GitHub release archives (from v0.1.0 on) are built with this script.

## CI-only tools (not distributed)

| Tool | License | Use |
| --- | --- | --- |
| `actions/checkout`, `actions/setup-go`, `actions/upload-artifact` (pinned by commit SHA) | MIT | GitHub Actions steps |
| `golang.org/x/vuln/cmd/govulncheck` v1.9.0 | BSD-3-Clause | Vulnerability scan; fetched at run time |
| `busybox:1.37` image | GPL-2.0 | Used only by integration tests and the demo script on CI; not distributed |
| GNU tar, gzip, zip (runner) | GPL / zip license | Package archives; not included in them |

## Repository content

- Source code, fixtures and documentation: original work under MIT.
- Fixtures (`testdata/api/**`): synthetic Engine API responses written for this project. Names,
  IDs, addresses and the password in `nfs_media` are made up (the password exists to test
  redaction).
- Screenshots (`docs/screenshots/*.png`): rendered from this tool's own output on the disposable
  demo environment created by `scripts/demo-env.sh` in CI. No third-party artwork.
- "Docker" is a trademark of Docker, Inc. It is used only to describe what the tool works with;
  no logos are included.
