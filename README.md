# go-compose

Run a small Compose stack in one foreground Go process using
[go-linux](https://github.com/goccy/go-linux). Each service runs in its own
Linux guest. Docker is not required. See the [Compose support matrix](#compose-support-matrix).

## Install

Download the archive for your host from [GitHub Releases](https://github.com/suguru/go-compose/releases).
Choose `darwin` for macOS or `linux` for Linux, and `arm64` for Apple Silicon
or ARM64, or `amd64` for x86-64. Compare the archive’s SHA-256 digest with
`checksums.txt`, then extract `go-compose` into a directory on your `PATH`.

Alternatively, with Go 1.27.4 or newer, run

```sh
go install github.com/suguru/go-compose@latest
go-compose --help
```

To install from a local checkout, run `go install .` at the repository root.
Ensure `go env GOBIN` points to a directory on your `PATH`. If it is empty,
Go installs the binary in `$(go env GOPATH)/bin` by default.

## Quick start

To try the bundled example from a checkout, run

```sh
go build -o go-compose .
./go-compose -f testdata/smoke/compose.yaml config
./go-compose -f testdata/smoke/compose.yaml up
```

The sample pulls BusyBox and starts a web server and a client. Look for
`ready` under the `client` row, then run `curl -fsS http://127.0.0.1:8080/`
in another terminal. Press **q** to stop the stack.

Run `./go-compose` for help. Use `./go-compose up` to open the dashboard
or `./go-compose up --no-tui` for prefixed console logs in scripts and CI.

Without `-f`, all modes
look for `compose.yaml` in the current directory, then `compose.yml`, `docker-compose.yaml`,
then `docker-compose.yml`. The first match wins.
`config` validates the supported syntax offline and prints startup order,
images, dependencies, ports, and mounts.

## Compose support matrix

Run `go-compose -f compose.yaml config` to check your file offline. It validates
the active services and prints their startup order without building images
or starting guests. Each service needs `image` or `build`.

| Feature | Support | Behavior and limits |
| --- | --- | --- |
| `config`, `build`, `up` | Partial | All enabled services, one instance each. `up` runs in the foreground with a [dashboard](#dashboard) or `--no-tui`. |
| [Project files](#combine-compose-files) | Supported | Repeatable `-f`, top-level `name`, file-local YAML anchors and merge keys, and service field `!reset` and `!override`. |
| [`include`](#include-local-compose-projects) | Partial | Local files, nested includes, override lists, `project_directory` and `env_file`. Remote sources are unsupported. |
| [Profiles and interpolation](#profiles-and-environment-files) | Supported | `profiles`, `--profile`, `COMPOSE_PROFILES`, shell variables, `.env` and repeatable `--env-file`. |
| `image` | Partial | Public Linux ARM64 images by tag or digest. Guest CPU execution is emulated on all hosts. |
| [`build`](#build-a-local-service) | Partial | Local contexts with a root `Dockerfile`, `args` and `target`. A local build takes precedence over `image`. |
| [`pull_policy`](#image-cache) | Partial | `missing`, `if_not_present`, `always`, `never` and `build`. Explicit `--pull` takes precedence. |
| [`command`, `entrypoint`](#commands-and-guest-users) | Supported | Strings and argument lists, including empty overrides. Shell operators require an explicit guest shell. |
| `user`, `working_dir` | Supported | Guest user and optional group by name or ID. Use an absolute guest directory. |
| [`environment`, `env_file`](#profiles-and-environment-files) | Supported | String maps or lists, bare variable names, ordered files, optional files and raw values. |
| [`depends_on`](#health-checks-and-restarts) | Partial | Short lists order startup only. Long syntax supports `service_started`, `service_healthy` and `service_completed_successfully`. Dependencies must be required. |
| [`healthcheck`](#health-checks-and-restarts) | Partial | Explicit Compose checks, timing, retries and disabling. Image-defined checks do not run automatically. |
| [`restart`](#health-checks-and-restarts) | Partial | `no`, `on-failure[:N]`, `always` and `unless-stopped` while the CLI runs. |
| [`volumes`](#volumes) | Partial | Directory binds and project-local named volumes, short or long syntax, writable or read-only. |
| Networking | Partial | One private network with service-name resolution. No custom networks, aliases or outbound guest internet access. |
| `ports` | Partial | Fixed TCP mappings such as `"8080:80"` or `"127.0.0.1:8080:80"`. Listeners bind to loopback only. |
| `version`, `x-*` | Ignored | Obsolete `version` emits a warning. Top-level and service extensions can hold reusable YAML defaults. |
| Detached mode and service selection | Unsupported | No `up -d`, `up SERVICE`, `down`, `ps`, `exec`, `run` or `logs` commands. |
| Deployment and host controls | Unsupported | No `deploy`, scaling, resource limits, privileged mode, devices, host networking, `secrets` or `configs`. |

Use trusted images and build contexts. Guest writes outside mounted
directories disappear when the guest exits. An exit without a pending retry
stops the stack, except for successful jobs required by completion conditions.
Shutdown stops dependents first.

See the [implementation plan](IMPLEMENTATION_PLAN.md) for future scope.

## Combine Compose files

Repeat `-f` in order from base to override. Relative build contexts, bind
mounts, service environment files and the default `.env` all use the first
file’s directory. Try the [base file](testdata/compat/compose.yaml) with
its [override](testdata/compat/override.yaml).

```sh
./go-compose -f testdata/compat/compose.yaml -f testdata/compat/override.yaml up --no-tui
```

The service prints `demo override 1000:1001` and exits. The base uses a
YAML anchor and `<<` to share defaults. Anchors are local to each file.
The override replaces the command and changes one environment variable.

- Mappings merge by key. Lists generally append. Commands, entrypoints
  and health check commands replace previous values. Mounts with the same
  guest target replace earlier mounts.
- On service fields, use `ports: !reset []` to remove inherited ports or
  `ports: !override ["9090:90"]` to replace the list.
- The last top-level `name` sets the project name unless
  `COMPOSE_PROJECT_NAME` overrides it. Use lowercase letters, digits,
  hyphens and underscores, starting with a letter or digit. The name is
  available as `${COMPOSE_PROJECT_NAME}` during service interpolation.
  Named projects store volumes under `.go-compose/volumes-<name>/`.
  Unnamed projects keep using `.go-compose/volumes/`.

## Include local Compose projects

Use top-level [`include`](https://docs.docker.com/reference/compose-file/include/)
to bring services and named volumes from another directory into the same
stack. The [example](testdata/include/compose.yaml) waits for a job defined
in [jobs/compose.yaml](testdata/include/jobs/compose.yaml).

```yaml
include:
  - jobs/compose.yaml

services:
  client:
    image: busybox:1.37
    depends_on:
      prepare:
        condition: service_completed_successfully
    command: ["echo", "client started"]
```

Run `./go-compose -f testdata/include/compose.yaml up --no-tui` to see
`preparation complete` followed by `client started`.

Each included file can include other files. Its directory is the default
base for build contexts, bind mounts, service environment files and nested
includes. All services share the root project's named volumes. Duplicate
service or volume names across projects and include cycles are errors.

Use the long form to merge overrides within one included project, change
its base directory or supply interpolation defaults.

```yaml
include:
  - path: [api/compose.yaml, api/dev.yaml]
    project_directory: api
    env_file: [api/defaults.env, api/dev.env]
```

Paths in the include entry are relative to the project declaring it.
The files in `path` merge in order using the same rules as repeated `-f`.
Without `env_file`, the included project reads its optional `.env`.
Later environment files override earlier ones. The parent project's
variables and shell values take precedence. Included defaults stay local
to that project and its descendants.

## Commands and guest users

`command` and `entrypoint` accept argument lists or quoted command strings.
Strings split into arguments without starting a shell. To use shell
operators, explicitly run a guest shell, for example
`command: ["/bin/sh", "-c", "echo $$HOME && id"]`.

An omitted or null field inherits its image default. Setting `entrypoint`
also drops the image’s default command. An empty string or `[]` clears
the corresponding default. The result must include an executable.
Set `user` to a guest name or numeric UID with an optional group or GID,
such as `user: "1000:1001"`. Health checks run as that user too.

## Profiles and environment files

Run the [lifecycle example](testdata/lifecycle/compose.yaml) from the repository root.

```sh
./go-compose -f testdata/lifecycle/compose.yaml --env-file testdata/lifecycle/local.env --profile check up --no-tui
```

The client waits for the web server to become healthy, prints
`hello from dotenv`, and exits. Without `--profile check`, only the server runs.

- Unprofiled services always run. Repeat `--profile` to select several profiles
  or use `--profile '*'` for all. Explicit flags override comma-separated
  `COMPOSE_PROFILES`. An active service cannot require a disabled dependency.
- For YAML interpolation, shell values override the project’s `.env` beside
  the Compose file. Explicit `--env-file` paths are relative to the working
  directory and replace the default file. Later files take precedence.
  Use `$VAR`, `${VAR:-default}`, `${VAR:?required}`, or `$$` for a literal dollar.
  An unset variable without a default expands to an empty string.
- Service `env_file` accepts a path or ordered list relative to the Compose file.
  A list can mix strings and objects such as `{path: local.env, required: false}`
  or `{path: values.env, format: raw}`. Files are required by default.
  Raw values preserve quotes and dollar signs.
- Later files override earlier ones. Explicit `environment` values win.
  Use string mappings or lists such as `["MODE=dev", "TOKEN", "EMPTY="]`.
  A bare name takes its value from the shell or project variables. If unset,
  the variable is removed from the service environment.
  Project variables enter a guest only when referenced or explicitly passed.

## Health checks and restarts

Use `healthcheck.test` with a shell string, `[CMD, ...]`, or
`[CMD-SHELL, ...]`. Checks run in the guest. Set `interval`, `timeout`
(both default to 30s), `retries` (default 3), `start_period`, and optionally
`start_interval`. Use `disable: true` or `[NONE]` to disable a check.
Only explicit Compose checks run. The dashboard shows checking, healthy,
and unhealthy states. A failed check alone does not trigger a restart.

Long-form `depends_on` supports `service_started`, `service_healthy` and
`service_completed_successfully`. A required unhealthy dependency fails
startup. A successful one-shot dependency lets its dependents proceed.

Set `restart` to `"no"` (default), `on-failure`, `on-failure:2`, `always`,
or `unless-stopped`. Retries recreate the guest with the same mounts and
back off from 100ms to 10s. The retry limit counts additional attempts.
Both always-on policies last only while the foreground CLI runs.
Ctrl-C cancels pending retries.

## PostgreSQL example

Start [PostgreSQL 17](testdata/postgres/compose.yaml) with a persistent named volume.

```sh
./go-compose -f testdata/postgres/compose.yaml up
```

On first startup, wait for `database system is ready to accept connections`
after the IPv4 listener starts. The earlier temporary server initializes the
database. From a second terminal, run

```sh
psql 'postgresql://app:localpass@127.0.0.1:15432/app' -c 'SELECT current_database(), current_user;'
```

These credentials are for local development only. Stop with Ctrl-C and rerun
the same command to reuse `testdata/postgres/.go-compose/volumes/pgdata/`.
The fixture sets the guest `postgres` UID to 1000 to match go-linux mount
ownership. This change applies only inside the guest.

## Build a local service

Use `build: ./app` for a directory containing a `Dockerfile`. Paths are
relative to the Compose file. The mapping form also accepts a named target
and explicit arguments as a string map or a list of `NAME=value` strings.

```yaml
services:
  hello:
    build:
      context: .
      target: app
      args:
        GREETING: Hello from go-compose
```

To run [this example](testdata/build/compose.yaml) offline, compile its
guest executable from the repository root and copy the build inputs into
a temporary directory.

```sh
work=$(mktemp -d)
cp testdata/build/compose.yaml testdata/build/Dockerfile "$work"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$work/hello" ./testdata/build
go run . -f "$work/compose.yaml" build --pull never
go run . -f "$work/compose.yaml" up --no-tui --pull never
```

The service prints `Hello from go-compose` and exits. The standalone
`build` step is optional. It builds enabled local services and caches the
converted images by digest without starting the stack. Each `up` evaluates
the Dockerfiles again before starting any services. If a service specifies
both `build` and `image`, it runs its own build. The image name is neither
pulled nor registered as a tag for other services.

Use trusted contexts only. [go-linux-buildkit](https://github.com/suguru/go-linux-buildkit)
reads the context root's `Dockerfile` and builds for Linux ARM64. Custom
Dockerfile paths, remote contexts, remote ADD sources and networking in
RUN instructions are disabled. Both `--pull missing` and `--pull always`
allow anonymous pulls for Dockerfile bases. The builder cannot use the
runtime image cache for bases. Use `--pull never` with `FROM scratch` or
stages derived from scratch for offline builds.

## Image cache

For services without `build`, `up` normally reuses converted images from the shared go-linux cache
(`go-linux/images` under the OS user cache directory). A cache hit skips
registry requests entirely, including for mutable tags like `latest`.
Both plain and TUI modes accept the same policies.

Set `pull_policy` per service to `missing` (also `if_not_present`), `always`,
or `never`. An explicit `--pull` overrides service policies. Services with
`build` always build locally, and `never` blocks base-image pulls.
`pull_policy: build` requires a build context. Time-based policies are
unsupported.

| Command | Behavior |
| --- | --- |
| `go-compose up --pull missing` | Default. Pull only references absent from the cache. |
| `go-compose up --pull always` | Check the registry for updates and reuse unchanged images. |
| `go-compose up --pull never` | Require cached images. Fail before startup if any are missing. |

Run `up --pull always` when you want to refresh a tag. Only the base image
is cached. Each run still starts fresh guests.

## Dashboard

The dashboard uses [Bubble Tea](https://github.com/charmbracelet/bubbletea).
Select a service with **j/k** or **↓/↑**. Press **Enter** to collapse or
expand its logs. Hidden logs continue updating. Press **r** to restart the
selected running service in a fresh guest using its current image, mounts,
and configuration. Other services keep running. Unmounted changes are lost.
Restart the CLI to pick up Compose or dotenv edits.
Press **q** for a clean exit or **Ctrl-C**
to interrupt. Both wait for service shutdown. The dashboard includes
uptime and published ports. Each service row shows its latest 12 log lines
below it, combining stdout (`|`) and stderr (`!`). Scroll by service to see
more when the terminal is short. `up --no-tui` still streams all output.

Press **Space** on a service to inspect its image, mounts, dependencies,
health settings, uptime, and restart count. CPU and memory charts show up
to 60 samples, scaled to each metric’s peak since the last restart. Load
averages and task counts come from the guest’s `/proc/loadavg`.

The detail screen retains the latest 300 timestamped log lines per service
across restarts in the current session. **Tab** toggles a larger log view.
Use **↑/↓** or **PgUp/PgDn** to scroll, **←/→** to pan, and **End** to
resume following new output. **Space** or **Esc** returns to the overview.
**r** still restarts the selected service and **q** stops the stack.

Each second the dashboard reads guest CPU
counters from `/proc/stat` and calculates used memory as total minus available
from `/proc/meminfo`. These are guest-wide measurements. Host overhead is
excluded. A dash means there is no usable sample yet.

## Volumes

Run the [volume example](testdata/volumes/compose.yaml) twice with
`./go-compose -f testdata/volumes/compose.yaml up --no-tui`. Each run appends one
line from the read-only input to a named volume and copies the accumulated
text to `testdata/volumes/output/messages.txt`.

- **Bind directories** use `./input:/input:ro` or `./output:/output:rw`.
  Paths are absolute or relative to the Compose file (`./` or `../`).
  Writable binds create missing directories. Read-only sources must exist.
  Review bind paths before running a stack. Writable mounts let the guest
  change host files.
- **Named volumes** use `history:/history` with `history: {}` under top-level
  `volumes:`. Services in the same project directory share
  `.go-compose/volumes/history/`. New volumes start empty and survive shutdown.
- Long syntax accepts `type` (`bind` or `volume`), `source`, `target`, and
  `read_only`. Mounts default to writable. Only directories are supported.
  Anonymous volumes, external drivers, and copying image contents into new
  volumes are unsupported.

Run `GO_COMPOSE_SMOKE=1 go test -count=1 -run TestVolumeSmoke ./internal/runner`
to verify persistence and read-only enforcement in a temporary directory.

## Development checks

Run `go test ./...` and `go vet ./...` for local checks.
Run `GO_COMPOSE_SMOKE=1 go test -count=1 -run TestSmoke ./internal/runner` with port 8080 free for the real-image check.

## Publishing releases

The [release workflow](.github/workflows/release.yml) runs tests and publishes
to GitHub Releases when a version tag such as `v0.1.0` is pushed. Tags such
as `v0.1.0-rc.1` produce prereleases. Each release includes four binary
archives with dependency notices, a source archive, and `checksums.txt`.

To preview the archives locally with GoReleaser v2.20.6, run

```sh
goreleaser check
goreleaser release --snapshot --clean --parallelism 2
(cd dist && shasum -a 256 -c checksums.txt)
```

Snapshot mode replaces generated files in `dist/` without publishing.
To publish, tag the intended commit and push that tag to GitHub.
