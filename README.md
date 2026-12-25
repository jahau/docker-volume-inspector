# docker-volume-inspector

[![CI](https://github.com/jahau/docker-volume-inspector/actions/workflows/ci.yml/badge.svg)](https://github.com/jahau/docker-volume-inspector/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/jahau/docker-volume-inspector)](https://github.com/jahau/docker-volume-inspector/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

See which containers use each Docker volume, which volumes nothing references, and how big
they are, without changing anything. The tool only reads from the Docker API. It never
deletes or modifies Docker objects, never starts helper containers and never reads volume
contents.

```text
docker-volume-inspector --sizes
```

![Terminal report](docs/screenshots/terminal.png)

## What it guarantees

- **Read-only by construction.** Every Docker request goes through a narrow interface with five
  read methods. A request allowlist (`GET /_ping`, `/version`, `/volumes`, `/containers/json`,
  `/system/df?type=volume`) is checked before anything is sent, so a mutating call cannot leave
  the process even if a bug tried one. Tests call `VolumeRemove`, `VolumePrune`,
  `ContainerCreate`, `ExecCreate` and others on the real client and check that none reaches the
  daemon. See [SECURITY.md](SECURITY.md).
- **No "safe to delete".** Volumes are classified by what references them. Even an unreferenced
  volume comes with the checks a human still has to make: backups, Compose projects, use outside
  Docker.
- **Unknown stays unknown.** A size the daemon cannot measure is `unavailable` with a reason,
  never 0. Unsupported or unknown volume drivers are reported as such.
- **Accurate references.** Stopped containers count (Docker refuses to remove their volumes). Bind
  mounts of a volume's directory, which Docker does *not* count, are detected. The result is
  cross-checked with the daemon's own `dangling` filter, and disagreements are reported instead of
  guessed.
- **Private by default.** Host paths (mount points, bind sources, Compose working directories)
  and driver option values are redacted unless you pass `--show-host-paths`. Credentials in mount
  options stay masked even then.
- **Deterministic.** Same daemon state and timestamp, byte-identical JSON and terminal output.

## How it compares

| Tool | What it gives you | Difference |
| --- | --- | --- |
| `docker system df -v` | Size and number of links per volume | No container names, no stopped/bind distinction, no JSON snapshots or diffs. docker-volume-inspector `--sizes` uses the same daemon endpoint, so sizes match. |
| `docker volume ls -f dangling=true` | Volumes no container references | Doesn't explain *who* references the others, treats a volume used only by a stopped container like one used by a running one, and misses bind mounts of volume directories. |
| dockreap | Removes anonymous volumes | A cleanup tool: it deletes. This tool never does. |
| Docker Desktop "Disk usage" extension | GUI view of space and cleanup actions | Docker Desktop only, not scriptable, no snapshot comparison. |

If you only need sizes, `docker system df -v` is enough. Use this tool when you want a read-only
dependency map with machine-readable snapshots you can compare over time, for example before
and after a cleanup or a Compose migration.

## Install

Prebuilt binaries are on the [releases page](https://github.com/jahau/docker-volume-inspector/releases).
Each release has one archive per platform and a `SHA256SUMS` file. For v0.2.0:

| Platform | Archive |
| --- | --- |
| Linux x86-64 | `docker-volume-inspector_0.2.0_linux_amd64.tar.gz` |
| Linux ARM64 | `docker-volume-inspector_0.2.0_linux_arm64.tar.gz` |
| macOS Intel | `docker-volume-inspector_0.2.0_darwin_amd64.tar.gz` |
| macOS Apple silicon | `docker-volume-inspector_0.2.0_darwin_arm64.tar.gz` |
| Windows x86-64 | `docker-volume-inspector_0.2.0_windows_amd64.zip` |
| Windows ARM64 | `docker-volume-inspector_0.2.0_windows_arm64.zip` |

Download the archive for your platform and `SHA256SUMS`, check the checksum, unpack, and put
the binary on your `PATH`. For example, on Linux x86-64:

```sh
v=0.2.0
base=https://github.com/jahau/docker-volume-inspector/releases/download/v$v
curl -fsSLO "$base/docker-volume-inspector_${v}_linux_amd64.tar.gz"
curl -fsSLO "$base/SHA256SUMS"
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf "docker-volume-inspector_${v}_linux_amd64.tar.gz"
./docker-volume-inspector_${v}_linux_amd64/docker-volume-inspector version
```

On macOS check with
`grep docker-volume-inspector_0.2.0_darwin_arm64.tar.gz SHA256SUMS | shasum -a 256 --check`
(or `_darwin_amd64`); on Windows compare the output
of `Get-FileHash docker-volume-inspector_0.2.0_windows_amd64.zip` (PowerShell) with the line in
`SHA256SUMS`. Each archive holds one directory, named like the archive, with the binary
(`docker-volume-inspector`, or `docker-volume-inspector.exe` on Windows), `LICENSE`, `README.md`,
`CHANGELOG.md`, `SECURITY.md`, the Go licence (`LICENSE-Go`) and the licence and NOTICE files of
every third-party module compiled in (`third_party/`). The binaries are not code-signed; macOS
may block a binary downloaded with a browser until you remove the quarantine attribute
(`xattr -d com.apple.quarantine docker-volume-inspector`).

With Go 1.26 or newer:

```sh
go install github.com/jahau/docker-volume-inspector/cmd/docker-volume-inspector@latest
docker-volume-inspector version
```

Or build from a checkout:

```sh
go build -trimpath ./cmd/docker-volume-inspector
```

Release archives are reproducible: building a commit with `scripts/build-release.sh <version>`
and the toolchain pinned in `go.mod` (go1.27.5) gives byte-identical archives, which CI checks.
You can rebuild a release from its tag and compare the result with the published `SHA256SUMS`.

## Usage

```text
docker-volume-inspector [scan] [flags]                inspect the daemon (default command)
docker-volume-inspector show [flags] <snapshot.json>  print a saved JSON report
docker-volume-inspector compare [flags] <old.json> <new.json>
docker-volume-inspector serve [flags]                 local read-only web dashboard
docker-volume-inspector version
```

| Flag | Meaning |
| --- | --- |
| `--host HOST` | Docker host. Default: `DOCKER_HOST` (with `DOCKER_TLS_VERIFY`/`DOCKER_CERT_PATH`), then the current docker context, then the platform default socket or pipe. |
| `--json FILE` | Also write the JSON report (`-` writes it to stdout instead of the terminal report). Files are created with mode 0600. |
| `--sizes` | Ask the daemon for volume sizes (`GET /system/df?type=volume`). Off by default: the daemon walks every local volume directory, which can take a while on large volumes. |
| `--size-timeout DUR` | Limit for the size query (default `10m`). If it expires, sizes are reported as unavailable and the rest of the report is still produced. |
| `--timeout DUR` | Limit for all other requests together (default `60s`). |
| `--show-host-paths` | Do not redact host paths and driver option values. Review the output before sharing it. |
| `--timestamp TIME` | Report time (RFC 3339). Default: `SOURCE_DATE_EPOCH`, else now. |
| `--category CAT` | List only one category in the terminal report. |
| `--verbose` | Show the reason for each category and the checks to make before removing a volume. |
| `--no-color` / `--color` | Disable / force ANSI colors. `NO_COLOR` is honoured. |
| `--quiet` | No terminal report (with `--json FILE`). |
| `--backup-manifest FILE` | Compare the volumes with a backup manifest; see [Backup coverage](#backup-coverage). Also for `show` and `serve`. |
| `--backup-max-age AGE` | Declared backups older than this are `stale` (default `48h`; a Go duration such as `36h`, or days such as `7d`). |

Exit status: `0` success, `1` file or snapshot error, `2` usage error, `3` Docker unreachable,
permission denied or unsupported API version. Unused volumes, snapshot differences and backup
coverage do not change the exit status. An unreadable or invalid backup manifest is a file error
(`1`) and is reported before Docker is contacted.

### Categories

| Category | Meaning |
| --- | --- |
| `in-use` | Mounted by a running, paused or restarting container. |
| `stopped-only` | Mounted only by stopped (created, exited, dead) containers. Docker still considers it in use. |
| `unreferenced` | No container on this daemon references this named volume. |
| `anonymous-unreferenced` | The same, for an anonymous volume. |
| `unknown` | References can't be determined reliably (cluster volumes, or the daemon disagrees). |

"Unreferenced" is not "safe to delete". The JSON report and `--verbose` list, per volume, what
Docker can't tell you: whether a Compose project will reuse it, whether something outside
Docker uses it, and whether the data is backed up.

### Snapshots and comparison

```sh
docker-volume-inspector --sizes --json before.json --quiet
# ... time passes, or you clean up ...
docker-volume-inspector --sizes --json after.json --quiet
docker-volume-inspector compare before.json after.json
```

`compare` lists added and removed volumes, category changes, references added, removed or
changed (a Compose container recreated under the same name shows as a new container ID, not as
a removal plus an addition), and size changes where both sizes are known.
[docs/json-format.md](docs/json-format.md) describes both JSON documents.

### Backup coverage

Docker does not know whether a volume is backed up. If your backup job (or you) can write down
which volumes it backs up and when, the tool compares that list with the volumes it finds:

```sh
docker-volume-inspector --backup-manifest backups.json --backup-max-age 36h
docker-volume-inspector show --backup-manifest backups.json before.json   # an older snapshot
docker-volume-inspector serve --backup-manifest backups.json             # dashboard column
```

The manifest is a small, versioned JSON file
([example](examples/backup-manifest.json)):

```json
{
  "schema": "docker-volume-inspector/backup-manifest",
  "schemaVersion": 1,
  "entries": [
    { "volume": "shop_db", "lastBackupAt": "2026-12-01T02:00:00Z", "status": "ok" },
    { "volume": "shop_uploads", "lastBackupAt": "2026-12-01T02:05:00Z" }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `volume` | Volume name, matched exactly (case-sensitive) against the daemon's volume names. Required. |
| `lastBackupAt` | When the last backup finished, RFC 3339 (any offset; reported in UTC). Optional. |
| `status` | `ok` (the default when absent), `partial` or `failed`. Optional. |

Unknown fields, a wrong `schema`, an unsupported `schemaVersion`, invalid times or statuses, empty
or over-long volume names, more than 100,000 entries or a file over 16 MiB are rejected with the
entry number and field.

Every volume gets one coverage class:

| Coverage | When |
| --- | --- |
| `declared` | Exactly one entry, status `ok` or absent, and `lastBackupAt` no older than `--backup-max-age`. |
| `stale` | Exactly one entry, status `ok` or absent, and `lastBackupAt` older than `--backup-max-age`. |
| `missing` | No entry names the volume. |
| `unknown` | The manifest gives no clear answer: several entries for the same volume, no `lastBackupAt`, a status of `partial` or `failed`, or a `lastBackupAt` later than the report time. The reason says which. |

Ages are measured from the report's `generatedAt` (`--timestamp`, `SOURCE_DATE_EPOCH` or now), so
results are reproducible and `show` judges an old snapshot by its own time. Entries for volumes
that are not in the report are listed separately; they may belong to another daemon or a volume
that was removed. The terminal report adds a `BACKUP` column and a "Backup coverage" section that
lists every volume that is not `declared` (`--verbose` lists all); the dashboard adds a column and
a summary; the JSON report adds a `backupCoverage` object
([docs/json-format.md](docs/json-format.md#backup-coverage)). Without `--backup-manifest` every
report is exactly as before.

`declared` means only that the manifest says a backup was made. **It does not show that the
backup exists, is complete, is readable or can be restored**: only a restore test shows that. The
tool reads nothing but the manifest file: it never starts backup jobs, mounts volumes, reads
volume contents or inspects backups. The manifest path is not recorded in the report.

### Dashboard (optional)

```sh
docker-volume-inspector serve                    # live view on http://127.0.0.1:7391/
docker-volume-inspector serve --sizes            # include sizes (each page load runs the size query)
docker-volume-inspector serve --input after.json # browse a saved snapshot, no Docker access
```

![Dashboard](docs/screenshots/dashboard.png)

The dashboard listens only on a loopback address (`127.0.0.1`, `::1` or `localhost`) and refuses
anything else. It accepts only `GET`/`HEAD` requests whose `Host` header names that loopback
address and port (protection against DNS rebinding), runs no scripts, loads nothing from other
sites (all assets are embedded) and has no buttons that change anything. `/report.json` serves the
same JSON as `--json`.

## Try it

**Without Docker**, on the bundled fixture snapshot:

```sh
git clone https://github.com/jahau/docker-volume-inspector
cd docker-volume-inspector
go run ./cmd/docker-volume-inspector show testdata/golden/demo.json --verbose
go run ./cmd/docker-volume-inspector compare testdata/golden/demo.json testdata/golden/demo-later.json
go run ./cmd/docker-volume-inspector serve --input testdata/golden/demo.json
go run ./cmd/docker-volume-inspector show testdata/golden/demo.json --backup-manifest examples/backup-manifest.json
```

The fixture covers every category, an NFS-backed `local` volume, a plugin driver, a size the
daemon could not compute, and a container that bind-mounts a volume directory.

**With a disposable Docker daemon** (a VM, a CI runner, a fresh Docker Desktop):

```sh
bash scripts/demo-env.sh up      # creates a few containers and volumes labelled io.github.jahau.dvi.demo=1
go run ./cmd/docker-volume-inspector --sizes --verbose
go run ./cmd/docker-volume-inspector serve --sizes
bash scripts/demo-env.sh down    # removes only objects with that label
```

The screenshots in this README come from exactly this demo environment on a GitHub Actions
runner (the `integration` job in `.github/workflows/ci.yml`, Docker Engine 29.4.2). The terminal
screenshot is the tool's real ANSI output from that run, rendered as HTML and captured with
headless Chrome. The dashboard screenshots are headless-Chrome captures of `serve --input` on the
snapshot from the same run, in light mode and in dark mode with the `in-use` filter
([dark screenshot](docs/screenshots/dashboard-dark.png)). The run's outputs are committed:
[examples/demo-snapshot.json](examples/demo-snapshot.json),
[examples/demo-terminal-verbose.txt](examples/demo-terminal-verbose.txt) (with `--verbose`) and
[examples/demo-permission-denied.txt](examples/demo-permission-denied.txt) (the same binary run
as a user without access to the Docker socket). The version string in them is the Go
pseudo-version of the CI build.

## Permissions and limitations

- Access to the Docker socket is root-equivalent, and the tool needs the same access as the
  `docker` CLI. On "permission denied" it explains the options and exits with status 3; it never
  escalates. [SECURITY.md](SECURITY.md) covers using a filtering API proxy instead.
- Sizes come only from the daemon (`/system/df`), which measures `local` volumes. Plugin drivers,
  and `local` volumes backed by NFS/CIFS/device mount options, are reported as unavailable with
  the reason. The tool does not start a helper container to measure them.
- References are what this daemon knows. Swarm services on other nodes, other daemons sharing
  the same storage, host processes, cron jobs and backup tools that read volume directories are
  invisible to Docker and therefore to this tool.
- Anonymous volumes are recognized by Docker's `com.docker.volume.anonymous` label (Docker 23+)
  or, for older volumes, by their 64-hex-digit generated name; the report says which.
- Bind-mount detection compares the paths the daemon reports, as strings (case-insensitively for
  Windows paths). Symlinks or other paths that lead to the same directory are not resolved,
  because the tool never touches the host file system.
- Supported Engine API versions: 1.40 (Docker 19.03) to 1.57, negotiated automatically. On
  daemons older than API 1.42 the size query is not limited to volumes and is slower.
- `ssh://` Docker hosts and TLS-protected docker contexts are not supported; use `DOCKER_HOST`
  with `DOCKER_TLS_VERIFY`/`DOCKER_CERT_PATH`, or forward the socket.

## Development

```sh
go test ./...                                                    # unit, mocked-API, fixture and golden tests
go test ./cmd/... -run 'TestGolden|TestCompareGolden' -update    # refresh golden files after an intended change
DVI_INTEGRATION=1 go test -count=1 ./internal/integration/       # ONLY against a disposable daemon
```

CI (`.github/workflows/ci.yml`) runs formatting, vet, a tidy/verify check, a licence-coverage
check for every linked module, tests on Linux, macOS and Windows, the race detector,
integration tests and the demo environment against a disposable Docker daemon on Ubuntu,
`govulncheck`, and a double build that proves release archives are reproducible. See
[CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT. See [LICENSE](LICENSE). The Docker client (`github.com/moby/moby/client`) and its
dependencies are Apache-2.0, MIT or BSD-3-Clause; see
[docs/license-review.md](docs/license-review.md).
