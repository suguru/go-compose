# Repository Guidelines

## Project Purpose

`go-compose` aims to run services defined in Docker Compose files locally
without requiring a Docker daemon. It uses [go-linux](https://github.com/goccy/go-linux)
to run Linux workloads from OCI images inside a Go process.

## Project Structure & Module Organization

This checkout has no Go module or source files yet. Use the following layout
as a starting point.

- `cmd/go-compose/` handles CLI arguments, output, and exit codes.
- `internal/compose/` parses Compose YAML and validates service definitions.
  Report unsupported options with the service name and field path.
- `internal/runner/` manages startup order, cancellation, and shutdown.
  Keep calls to `go-linux` separate from Compose parsing so tests can exercise
  configuration handling without starting Linux.
- Place tests beside the code they exercise. Store small Compose fixtures in
  each package’s `testdata/` directory.

## Build, Test, and Development Commands

Once the module contains Go code, run these commands from the root.

- `go build ./...` compiles all packages to check for build errors.
- `go test ./...` runs the full test suite.
- `go vet ./...` checks for common programming mistakes.
- `go run ./cmd/go-compose` runs the CLI if that entry point exists.

## Coding Style & Naming Conventions

Run `go fmt ./...` before submitting changes. Use tabs for indentation as
formatted by `gofmt`. Choose short, lowercase package names without underscores.
Use mixed capitals for multiword identifiers, such as `loadProject`. Capitalize
the first letter only when exporting an identifier.

## Testing Guidelines

Use Go’s standard `testing` package. Pair files such as `compose.go` and
`compose_test.go`. Name tests after the behavior they verify, for example
`TestLoadProjectRejectsDependencyCycle`. Use table-driven tests for YAML
validation. For lifecycle changes, verify that a failed startup or cancellation
stops already-started services and releases any published ports.
Inspect coverage with `go test -cover ./...`. No minimum is configured.

## Commits & Pull Requests

No Git history or pull request template is available here. As a starting point,
use short, imperative commit subjects such as `Detect cycles in service dependencies`.
Describe the change and its motivation, link related issues, and list the
checks you ran. For changes to Compose support, include a minimal
`compose.yaml` and describe the expected service behavior.
