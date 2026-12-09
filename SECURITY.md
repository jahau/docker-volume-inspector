# Security

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[private vulnerability reporting](https://github.com/jahau/docker-volume-inspector/security/advisories/new)
rather than in a public issue. Include the version (`docker-volume-inspector version`), the
command you ran, and the Docker Engine version. Remove volume and container names you consider
private.

Particularly relevant: anything that makes the tool send a request other than the read-only
ones listed below, start a container, read volume contents, put a credential or an unredacted
host path into a default report, or expose the dashboard beyond the local machine.

## Docker socket privileges

**Read access to the Docker API is root-equivalent.** Anyone who can open
`/var/run/docker.sock` (or the `//./pipe/docker_engine` named pipe, or a TCP endpoint without
TLS client authentication) can start a privileged container and take over the host. The API
has no read-only permission level: the same socket that answers `GET /volumes` also accepts
`POST /containers/create`.

What this means for you:

- docker-volume-inspector needs the same access as the `docker` CLI. It does not ask for
  more, and it does not try to work around a "permission denied" error (no `sudo`, no group
  changes, no helper containers). It exits with status 3 and explains the options.
- The tool limits *itself* to read-only requests (see below), but that is a property of this
  program, not of the socket. Run binaries you trust, built from source or verified against
  `SHA256SUMS`.
- To give the tool less than full Docker access, put a filtering API proxy in front of the
  daemon that allows only `GET`/`HEAD` on `/_ping`, `/version`, `/volumes`,
  `/containers/json` and (for `--sizes`) `/system/df`, and point `--host` at it. A refused
  request is reported clearly; a refused size query only marks sizes as unavailable.
- With rootless Docker, the socket belongs to your user and grants control of that user's
  containers only.

## What the tool guarantees

| Property | How it is enforced |
| --- | --- |
| Only read-only API requests | All Docker access goes through `internal/dockerapi`. Its `Reader` interface has five methods, each mapped to one `GET` endpoint (plus `HEAD /_ping`). The official client is held in an unexported field, so no other package can reach `VolumeRemove`, `ContainerCreate` and the like. A test (`TestReaderInterfaceIsReadOnly`) pins the interface, another (`TestOnlyReadMethodsOfDockerClientAreCalled`) parses the package and checks every client method it calls, and `TestReadOnlyArchitecture` fails if any other package imports the Docker client. |
| Mutating requests cannot leave the process | Independently of the above, every HTTP request passes through `dockerapi.Guard` before it is sent. It allows only `HEAD/GET /_ping`, `GET /version`, `GET /volumes`, `GET /containers/json?all=1` and `GET /system/df?type=volume`, rejects request bodies and unknown query parameters, and returns an error otherwise. `TestMutatingCallsAreBlockedBeforeSending` calls `VolumeRemove`, `VolumePrune`, `VolumeCreate`, `ContainerCreate`, `ContainerStart`, `ContainerRemove`, `ContainerKill` and `ExecCreate` on the real client against a mock daemon and checks that none of them reaches it. |
| No helper containers, no exec | Sizes come only from the daemon's own `/system/df` endpoint, and only with `--sizes`. The tool never creates or starts containers or exec sessions. No package imports `os/exec`, `syscall` or `unsafe` (checked by `TestReadOnlyArchitecture`). |
| Volume contents are never read | No endpoint that returns file contents (`/containers/{id}/archive`, exec, export) is on the allowlist. `--sizes` asks the daemon to measure local volume directories, which reads file-system metadata (sizes), not file contents. |
| Host paths are redacted by default | Volume mount points, bind-mount sources, host-path label values (including Compose `working_dir` and `config_files`) and all driver option values except `type` are replaced with `<redacted>`. `--show-host-paths` turns this off. Credentials inside mount options (`password=`, `username=`, `credentials=`, ...) stay masked even then. Container commands, environment and labels other than the Compose project and service are never collected. |
| The dashboard stays local | `serve` refuses any listen address that is not a loopback IP (or `localhost`, bound as `127.0.0.1` without a DNS lookup). It answers only requests whose `Host` header is the exact loopback address and port it listens on (DNS-rebinding protection), accepts only `GET`/`HEAD`, sends a `Content-Security-Policy` of `default-src 'none'; style-src 'self'`, runs no scripts and loads nothing from other origins. Templates escape every value. |
| Terminal output is inert | Control characters, bidirectional overrides and invalid UTF-8 in names from the daemon or a snapshot file are printed as `\xNN`/`\uNNNN`. |
| Reports are private by default | JSON reports are written with mode `0600`. |

## Threat model and limits

- **The daemon is trusted.** The tool reports what the Docker daemon says. A compromised daemon
  can lie about volumes and containers.
- **Snapshot files are untrusted input.** `show`, `compare` and `serve --input` validate the
  schema and version, cap the file size at 256 MiB, and escape all values on output.
- **Redaction is best effort.** Labels are redacted when their value looks like an absolute host
  path. A secret stored in a label in another form, or in a volume or container *name*, is shown.
  Review a report before you share it.
- **No telemetry.** The Docker client links OpenTelemetry instrumentation, but this program
  configures no exporter, so spans go to the global no-op provider. The tool opens no network
  connections other than to the Docker host you select and, for `serve`, its own loopback
  listener.
- **Docker contexts.** Without `--host` or `DOCKER_HOST`, the tool reads `currentContext` from the
  Docker CLI's `config.json` (no other field is decoded, so stored credentials are not used) and
  the context's `meta.json`. TLS-protected contexts are refused; use `DOCKER_HOST`,
  `DOCKER_TLS_VERIFY` and `DOCKER_CERT_PATH` for those.
- **`ssh://` hosts are not supported**, because they need the docker CLI's SSH helper process.
