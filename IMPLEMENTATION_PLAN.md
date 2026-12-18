# go-compose implementation plan

## First release

Run a small, trusted development stack with one command, one local Go
process, and no Docker daemon. Each service runs in its own
[go-linux](https://github.com/goccy/go-linux) machine inside that process.
The first milestone for users is a host-accessible HTTP service that another
service can reach by name. Ctrl-C tears down the whole stack.

The initial CLI implements a subset of this plan. See [README.md](README.md)
for current usage. Prioritize disposable services with prebuilt images.
The current runtime requires **linux/arm64 images even on amd64 hosts** and
emulates the CPU. Check image availability and startup time before promising
support for specific workloads.

## Docker Compose feature matrix

**MVP** is required for the first release. **Later** is a candidate driven by
real projects. **Out** has no planned implementation. Reject unsupported
options before pulling images or starting services. Never silently drop a
setting that changes behavior.

| Feature | Target | Scope or reason |
| --- | --- | --- |
| File selection | MVP | Use `-f PATH` or search for `compose.yaml`, `compose.yml`, `docker-compose.yaml`, then `docker-compose.yml`. |
| `config` | MVP | Validate locally and print a deterministic service plan without environment values. No registry access. |
| `up` | MVP | All services, foreground only, one instance each, live service-prefixed stdout and stderr. |
| `services.*.image` | MVP | Public OCI images by tag or digest. Use the upstream cache. Report missing arm64 variants by service. |
| `command`, `entrypoint`, `user` | Implemented | String and list commands, empty overrides, guest user and group by name or ID. |
| `environment`, `working_dir` | MVP | String maps or lists with explicit pass-through, and absolute guest paths. |
| `depends_on` | MVP | Short lists or condition mappings. Start dependencies first and stop them last. Started does not imply ready. |
| `container_name` | Implemented | Guest hostname and private network name. Keep the service name as an alias. |
| Default network | MVP | One private network per invocation. Resolve peers by service name. No external guest egress. |
| `ports` | MVP | Quoted `"8080:80"` or `"127.0.0.1:8080:80"`, fixed TCP ports only. Always bind loopback. |
| `version`, `x-*` | MVP | Warn on obsolete top-level version. Treat extensions as metadata only. |
| `healthcheck`, long `depends_on` | Implemented | Explicit checks, healthy and completed dependency conditions. |
| Interpolation, `.env`, `env_file` | Implemented | Shell and project variables, ordered files, explicit service overrides. |
| `include` | Implemented | Nested local files, override lists, project directories and environment defaults. Reject cycles and conflicting resources. |
| Project files | Implemented | Repeatable `-f`, per-file YAML anchors and merge keys, service field `!reset` and `!override`, top-level `name`. |
| `pull_policy` | Implemented | `missing`, `if_not_present`, `always`, `never`, and `build` for local builds. |
| Long-form `env_file` | Implemented | Path, optional files and raw values. |
| `volumes` | MVP | Read-only and writable file and directory binds, local named volumes and anonymous volumes, short and long syntax. |
| Custom networks, aliases, UDP, outbound access | Later | Require explicit routing and access rules. |
| Profiles | Implemented | Repeatable `--profile` or `COMPOSE_PROFILES`. |
| Selected services, `run` | Later | Select a subset of the stack or run a one-off command. |
| `restart` | Implemented | Foreground retries with capped backoff. |
| Stop overrides, resource limits | Later | Require enforceable runtime behavior and failure tests. |
| `up -d`, `down`, `ps`, `exec`, historical logs | Out | Cross-command control would require a surviving process and state discovery. |
| `build` | Implemented | Local Dockerfile contexts, targets, explicit arguments and public build networking via go-linux-buildkit. |
| Private registry login | Out | Use public images or scratch. |
| `deploy`, scaling, privileged mode, devices, host networking, secrets, configs | Out | Outside the local disposable-stack scope. |

See the [Compose service reference](https://docs.docker.com/reference/compose-file/services/)
and [startup order semantics](https://docs.docker.com/compose/how-tos/startup-order/).
Two deliberate differences are loopback-only publishing and stopping the
stack on an unhandled service exit. Print both policies in the startup summary.

## Implementation sequence

### 1. Prove the runtime path

Initialize the Go module and pin a tested go-linux release. Use its Go API
directly. Pull BusyBox once with `oci.Pull`, create two machines with
`linux.New`, and join them to one `linux.Network`. Start a server with
`vm.Entrypoint`, forward TCP with `vm.Publish`, and probe from both the
host and the second guest. Verify cache reuse, cancellation, and port release.
Record the tested host, Go version, image digest, and cold and warm timings.
Resolve any runtime gaps before building the CLI.

### 2. Compile a Compose file into a plan

In `internal/compose`, inspect YAML keys and value shapes before normalization.
Use [compose-go](https://github.com/compose-spec/compose-go) for schema
validation where practical. Use Compose helpers for dotenv loading and interpolation. Reject duplicate keys, unsupported fields, services missing both image and build,
unknown dependencies, cycles, and duplicate host ports. Return actionable
errors such as `services.web.build.secrets: unsupported`.

Implement `config` in `cmd/go-compose`. Share its validated plan with `up`.
Use a stable topological sort with alphabetical tie-breaking. Table-test
accepted and rejected fixtures without a network or guest runtime.

### 3. Own the foreground lifecycle

In `internal/runner`, resolve all images before starting workloads. Track each
machine and listener as soon as it is acquired. Stream output immediately.
On startup failure, service exit, SIGINT, or SIGTERM, stop scheduling work.
Call `Cmd.Stop` in reverse dependency order with a fresh, bounded shutdown
context, then close all resources, including partially initialized machines.

Return 0 for a clean first exit, propagate a failing service's exit code,
use 1 for runtime failures, 2 for invalid input, and 130 for Ctrl-C.
Test with a fake runtime that fails at each acquisition step. Verify cleanup
runs exactly once and preserves the original error.

### 4. Verify the first release

Use the fixture in `testdata/smoke/compose.yaml`.

```yaml
services:
  web:
    image: busybox:1.37
    command: ["sh", "-c", "echo ready > /tmp/index.html && exec httpd -f -p 80 -h /tmp"]
    ports: ["8080:80"]
  client:
    image: busybox:1.37
    depends_on: [web]
    command: ["sh", "-c", "until wget -qO- http://web/; do sleep 1; done; exec sleep 3600"]
```

Run `go test ./...`, `go vet ./...`, and `go build ./...` offline after
dependencies are cached. Keep real-image tests opt-in.

- Run `go-compose -f testdata/smoke/compose.yaml up` with Docker stopped.
  Within a bounded test timeout, expect `ready` in the client's logs and
  from `curl -fsS http://127.0.0.1:8080/`.
- Interrupt the CLI and immediately repeat the run. Verify port 8080 is reusable.
- Occupy port 8080 and verify startup fails without disturbing its owner.
- Add an unsupported field and verify both commands fail before any pull.
  Test an unavailable image separately to confirm no service starts.
