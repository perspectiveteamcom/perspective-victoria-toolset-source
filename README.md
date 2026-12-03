# Perspective Victoria toolset source

This repository owns the observability setup wizard, project agent binaries, and their release builds. The central server configuration and operator installation instructions live in [Perspective Victoria setup](https://github.com/perspectiveteamcom/perspective-victoria-setup#readme).

## Releases

A version tag such as `v0.1.0` triggers the release workflow. It runs the Go tests, builds the two Linux runtime archives, verifies their checksums, and attaches these assets to the [GitHub release](https://github.com/perspectiveteamcom/perspective-victoria-toolset-source/releases).

| Asset | Purpose |
| --- | --- |
| `observability-runtime-linux-amd64.tar.gz` | Runtime for an x86-64 central server |
| `observability-runtime-linux-arm64.tar.gz` | Runtime for an ARM64 central server |
| `SHA256SUMS` | Checksums for both runtime archives |

## Develop and test

Use the Go version declared in [go.mod](go.mod). Run the tests from the source checkout.

```sh
go test ./...
(cd project/agent/host && go test ./...)
(cd project/agent/profile-gateway && go test ./...)
```

To test release packaging locally, run `go run ./cmd/package-release --runtime-only --output dist-runtime`.

| Path | Contents |
| --- | --- |
| `cmd/observability`, `internal/` | Central CLI, setup wizard, and project bundle generator |
| `project/agent/` | Shop-side wizard, launcher, and telemetry gateways |
| `central/services/` | Central alert receiver source |
| `cmd/package-release/` | Runtime archive builder |
| `config/`, `examples/` | Defaults for development and standalone archives |
| `docs/` | Architecture, implementation notes, and detailed operator reference |

See the [architecture](/docs/confluence/common/architecture.md), [wizard reference](/docs/confluence/devops/central-instance/shell-manager.md), and [shop installation reference](/docs/confluence/devops/project-installation/project-installation.md).
