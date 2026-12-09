# Contributing

Thanks for helping make Docker volumes less mysterious.

## Setup

You need Go 1.26 or newer. `go.mod` pins the toolchain to go1.27.4, so with the default
`GOTOOLCHAIN=auto` the go command fetches that version if yours is older.

```sh
git clone https://github.com/jahau/docker-volume-inspector
cd docker-volume-inspector
go build ./cmd/docker-volume-inspector
```

No Go installed? Any `golang:1.27.4` container works:

```sh
docker run --rm -v "$PWD:/src" -w /src golang:1.27.4 go test ./...
```

Do not mount the Docker socket into that container. The normal tests never talk to a real daemon.

## Checks to run before opening a pull request

```sh
gofmt -l .                                   # must print nothing
go vet ./...
go test ./...                                # unit, mocked-API, fixture and golden tests
go test ./cmd/... -run 'TestGolden|TestCompareGolden' -update   # after an intended output change; review the diff
```

CI runs the tests on Linux, macOS and Windows, plus the race detector, `govulncheck`, a
reproducible-build check and the integration tests.

### Integration tests

`internal/integration` creates containers and volumes on a real daemon and removes them again.
Everything it creates is named `dvi-it-<random>-...` and labelled
`io.github.jahau.dvi.test=<random>`; cleanup removes only those objects. Run them only against a
**disposable** daemon (CI runner, VM, throwaway Docker-in-Docker):

```sh
DVI_INTEGRATION=1 go test -count=1 -v ./internal/integration/
```

## Project layout

| Package | Responsibility |
| --- | --- |
| `internal/dockerapi` | The only code that talks to Docker: read-only `Reader` interface, request allowlist (`Guard`), host/context resolution, error explanations |
| `internal/inspect` | `Collect` (API calls) and `Build` (pure function: mapping, classification, sizes, redaction) |
| `internal/model` | Versioned JSON documents (report/snapshot, comparison) |
| `internal/compare` | Snapshot comparison |
| `internal/render` | Terminal output |
| `internal/dashboard` | Loopback-only, script-free HTML dashboard with embedded assets |
| `internal/fixture` | Test support: fixture-backed `Reader` and mock Engine API server |
| `cmd/docker-volume-inspector` | Command-line interface |

Fixtures in `testdata/api/` are recorded-style Engine API responses written for this project.
`testdata/golden/` holds the expected reports.

## Ground rules for changes

1. **Read-only, always.** A new Docker request needs a read-only endpoint, an entry in the
   allowlist in `internal/dockerapi/reader.go`, a method on `Reader`, updated tests and an update
   to `SECURITY.md`. Never add container creation, exec, archive reads or anything that changes
   daemon state.
2. **Never call a volume safe to delete.** Categories describe references; anything a human has to
   verify goes into `humanReview`.
3. **Unknown is not zero.** A size or state the daemon did not report is `unavailable` with a
   reason, never `0`.
4. **Deterministic output.** Sort everything; no map iteration order, wall-clock time (other than
   `generatedAt`) or host-specific data in reports.
5. **Schema changes.** Adding an optional field is fine. Renaming or removing a field or an enum
   value needs a new `schemaVersion`, and `compare` must still reject mismatched versions clearly.
6. **Dependencies.** Every module compiled into the binary must be listed with its licence in
   `docs/license-review.md`; CI checks this.
