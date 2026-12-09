# JSON format

`scan --json FILE` writes a report. The same document is the snapshot that `show`, `compare`
and `serve --input` read. `compare --json FILE` writes a comparison. Both are versioned:

```json
{ "schema": "docker-volume-inspector/report", "schemaVersion": 1, ... }
{ "schema": "docker-volume-inspector/comparison", "schemaVersion": 1, ... }
```

Readers reject other schemas and versions. Optional fields may be added within a version;
renaming or removing a field or enum value requires a new version.

A complete example generated from the bundled fixtures is
[testdata/golden/demo.json](../testdata/golden/demo.json); a comparison is
[testdata/golden/compare.json](../testdata/golden/compare.json).

## Determinism

- Volumes are sorted by name; references by container name, container ID, destination and kind;
  containers by name and ID; mounts by destination; warnings alphabetically. Map keys (labels,
  options, counts) are sorted by the JSON encoder.
- The only time in a report is `generatedAt`: `--timestamp`, else `SOURCE_DATE_EPOCH`, else the
  current time (UTC, whole seconds). Two scans of an unchanged daemon with the same timestamp
  are byte-identical.
- Container IDs are shortened to 12 characters. The Docker host address is reduced to its scheme
  (`daemon.endpoint`).

## Report fields

| Field | Meaning |
| --- | --- |
| `generatedAt` | Report time, RFC 3339 UTC. |
| `tool` | `name` and `version` of the program that wrote the report. |
| `daemon` | `serverVersion`, negotiated `apiVersion`, `os`, `arch`, `endpoint` (`unix`, `npipe`, `tcp`, ...). |
| `options` | `sizesRequested` (`--sizes`), `hostPathsRedacted` (false with `--show-host-paths`). |
| `summary` | Volume and container counts, `byCategory`, `byDriverSupport`, `sizesAvailable`, `sizesUnavailable`, `knownSizeBytes` (sum of available sizes only). |
| `volumes[]` | One entry per volume, see below. |
| `containers[]` | Containers that mount at least one volume or bind-mount a volume directory, with their `mounts` (`type`, `volume`, `source` (redacted for binds by default), `destination`, `readWrite`). |
| `warnings[]` | Things the reader should know, e.g. a container that bind-mounts a directory containing many volume directories, a failed size query, or a disagreement with the daemon's dangling filter. |
| `notice` | Fixed text: the report never marks a volume as safe to delete. |

### Volume

| Field | Meaning |
| --- | --- |
| `name`, `driver`, `scope`, `createdAt` | As reported by the daemon. |
| `driverSupport` | `supported` (`local`), `unsupported` (any other driver: sizes and data location unknown), `unknown` (no driver reported). |
| `mountpoint` | Host path of the volume, or `<redacted>`. |
| `labels`, `options` | Labels (host-path values redacted) and driver options (values other than `type` redacted; credentials inside `o` always masked). |
| `anonymous`, `anonymousEvidence` | Anonymous volume, by the `com.docker.volume.anonymous` label or by a 64-hex-digit generated name (heuristic; the evidence says which). |
| `composeProject` | `com.docker.compose.project` label. |
| `category`, `categoryReason` | See below. |
| `references[]` | `containerId`, `containerName`, `state`, `running`, `kind` (`volume-mount` or `bind-into-volume-dir`), `destination`, `readWrite`, Compose project/service. |
| `size` | `status` `available` (with `bytes`), `unavailable` (with `reason`) or `not-requested`. Unavailable is never reported as 0. |
| `humanReview[]` | What a human has to check before removing the volume. |

### Categories

| Category | Meaning |
| --- | --- |
| `in-use` | Mounted by at least one running, paused or restarting container (including bind mounts of the volume directory). |
| `stopped-only` | Mounted only by containers that are created, exited, dead or being removed. Docker still treats the volume as in use and refuses to remove it. |
| `unreferenced` | A named volume that no container on this daemon references, confirmed by the daemon's `dangling=true` filter when that query succeeds. |
| `anonymous-unreferenced` | The same, for anonymous volumes. |
| `unknown` | References cannot be determined reliably: a cluster-scoped volume, or the daemon does not consider the volume dangling although no container mounts it. |

### Size reasons

| Reason | When |
| --- | --- |
| `sizes were not requested` | `--sizes` not given (status `not-requested`). |
| `driver "X" is not supported` / `unknown volume driver` | The daemon measures only `local` volumes. |
| `local volume with mount options (type=...)` | NFS, CIFS, bind-device and similar `local` volumes: the daemon measures the local mount point, not the backing storage. |
| `the daemon did not compute a size (reported -1)` | `UsageData.Size` was -1. |
| `the daemon returned no usage data` | `UsageData` missing. |
| `not included in the daemon's disk-usage response` | Volume created or removed between the two queries. |
| `disk-usage query failed / timed out / was refused` | The `/system/df` request failed; all local sizes are unavailable and a warning is added. |

## Comparison fields

`old`/`new` describe the two snapshots. `added` and `removed` list volumes by name. `changed`
lists volumes present in both with differences in `fields` (category, driver, driverSupport,
scope, createdAt, anonymous, composeProject, mountpoint, label/option values, size), references
added or removed, and `referencesChanged` (same container name, destination and kind, but a new
state, container ID or access mode, as happens when Compose recreates a container).
`sizeDeltaBytes` is set only when both sizes are available. `categoryCounts` compares the number
of volumes per category. Host-path fields are not compared when only one snapshot is redacted.
