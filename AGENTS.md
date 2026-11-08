# AGENTS.md

Guidance for coding agents working in this repository. These instructions apply to the entire repository unless a more specific `AGENTS.md` overrides them.

## Project overview

`sni-router` is a Go TCP router that forwards connections without terminating TLS. It inspects the TLS ClientHello for SNI, selects a backend from YAML routes, optionally adds a PROXY protocol v2 header, and proxies bytes in both directions. It also supports non-TLS routes, multiple listeners, configuration reloads, graceful shutdown, Prometheus metrics, and a Grafana dashboard.

## Repository layout

- `cmd/`: process startup, environment settings, logging, signals, and lifecycle wiring.
- `internal/config/`: YAML parsing, validation, listener normalization, and route inheritance.
- `internal/routing/`: route preparation and matching, including default and non-TLS routes.
- `internal/sni/`: TLS ClientHello parsing and SNI validation.
- `internal/server/`: listeners, connection handling, stream copying, PROXY headers, reloads, limits, and shutdown.
- `internal/monitoring/`: Prometheus metrics and the metrics HTTP endpoint.
- `grafana/`: dashboard definitions for the exported metrics.
- `Dockerfile` and `.github/workflows/`: container build, test, and release automation.

Keep responsibilities within these packages and follow nearby naming and structural conventions.

## Development conventions

- Use the Go version declared in `go.mod` and the existing module dependencies. Do not add a dependency when the standard library or an existing dependency is sufficient.
- Format changed Go files with `gofmt`. Keep changes focused and avoid unrelated cleanup.
- Prefer small, clear functions and standard Go error handling. Add comments only for non-obvious behavior or constraints.
- Add or update tests alongside behavior changes, following the style of tests in the same package.
- Update `README.md` for user-visible configuration, operational, or behavioral changes. Update the Grafana dashboard when relevant metrics change.
- Do not commit generated binaries, coverage files, logs, or local configuration.

## Behavioral considerations

- Preserve configuration and environment-variable compatibility unless a breaking change is intentional and documented. Keep YAML validation strict so misspelled fields are not ignored.
- Preserve route ordering and precedence. Exact, regular-expression, reverse, default, and non-TLS matching need regression coverage when changed.
- SNI parsing operates on untrusted network input. Test malformed, truncated, oversized, and boundary-case input, and avoid consuming bytes that must be forwarded to the backend.
- Listener management and connection forwarding are concurrent. Guard shared state, avoid lock-ordering deadlocks and goroutine leaks, and run race-enabled tests for concurrency changes.
- Reloads should not replace a working configuration with an invalid one. Account for existing listeners and established connections as well as newly accepted traffic.
- Shutdown and stream-copy changes must handle both directions, partial reads and writes, connection closure, and half-closes where supported.
- Keep platform-specific socket behavior isolated behind the existing platform files and abstractions. Check that changes still compile on supported platforms.
- Preserve metric names, labels, and lifecycle semantics unless intentionally changing observability. Avoid unbounded labels such as arbitrary client-supplied SNI values.
- PROXY protocol changes must preserve the original client and destination information expected by downstream servers.

## Verification

Run the relevant focused tests while working, then verify the full repository before finishing:

```bash
gofmt -w <changed-go-files>
go vet ./...
go test -race -count=1 ./...
```

For networking changes, exercise the affected path end to end where practical, including configuration reload or shutdown when relevant. Do not declare work complete while relevant tests are failing or required behavior remains unverified; clearly report any checks that could not be run.
