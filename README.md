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
`config` validates the supported syntax offline and prints a valid dependency order,
images, dependencies, ports, and mounts.

## Compose support matrix

Run `go-compose -f compose.yaml config` to check your file offline. It validates
the active services and prints a valid dependency order without building images
or starting guests. Each service needs `image` or `build`.

| Feature | Support | Behavior and limits |
| --- | --- | --- |
| `config`, `build`, `up` | Partial | All enabled services, one instance each. `up` runs in the foreground with a [dashboard](#dashboard) or `--no-tui`. |
| [Project files](#combine-compose-files) | Supported | Repeatable `-f`, top-level `name`, file-local YAML anchors and merge keys, and service field `!reset` and `!override`. |
| [`include`](#include-local-compose-projects) | Partial | Local files, nested includes, override lists, `project_directory` and `env_file`. Remote sources are unsupported. |
| [Profiles and interpolation](#profiles-and-environment-files) | Supported | `profiles`, `--profile`, `COMPOSE_PROFILES`, shell variables, `.env` and repeatable `--env-file`. |
| `image` | Partial | Public Linux ARM64 images by tag, digest or both. In `name:tag@sha256:…`, the digest pins the image. Guest CPU execution is emulated on all hosts. |
| [`build`](#build-a-local-service) | Partial | Local contexts with `dockerfile`, `args`, `target`, `network` and `no_cache`. A local build takes precedence over `image`. |
| [`pull_policy`](#image-cache) | Partial | `missing`, `if_not_present`, `always`, `never` and `build`. Explicit `--pull` takes precedence. |
| [`command`, `entrypoint`](#commands-and-guest-users) | Supported | Strings and argument lists, including empty overrides. Shell operators require an explicit guest shell. |
| [`shm_size`](#guest-resource-limits) | Partial | Per-service `/dev/shm` capacity. |
| [`ulimits`](#guest-resource-limits) | Partial | Per-process limits for services and health checks. Requires a guest shell. |
| `user`, `working_dir` | Supported | Guest user and optional group by name or ID. Use an absolute guest directory. |
| [`environment`, `env_file`](#profiles-and-environment-files) | Supported | String maps or lists, bare variable names, ordered files, optional files and raw values. |
| [`depends_on`](#health-checks-and-restarts) | Partial | Short lists order startup only. Long syntax supports `service_started`, `service_healthy` and `service_completed_successfully`. Dependencies must be required. |
| [`healthcheck`](#health-checks-and-restarts) | Partial | Explicit Compose checks, timing, retries and disabling. Image-defined checks do not run automatically. |
| [`restart`](#health-checks-and-restarts) | Partial | `no`, `on-failure[:N]`, `always` and `unless-stopped` while the CLI runs. |
| [`volumes`](#volumes) | Partial | File and directory binds, local named volumes and anonymous volumes in short or long syntax. |
| `container_name` | Supported | Sets the guest hostname. Peers can use either the service name or the container name. |
| Networking | Partial | One private network with service-name resolution. No custom networks, user-defined network aliases or outbound internet access for running services. |
| `ports` | Partial | Fixed TCP mappings such as `"8080:80"` or `"127.0.0.1:8080:80"`. Listeners bind to loopback only. |
| `version`, `x-*` | Ignored | Obsolete `version` emits a warning. Top-level and service extensions can hold reusable YAML defaults. |
| Detached mode and service selection | Unsupported | No `up -d`, `up SERVICE`, `down`, `ps`, `exec`, `run` or `logs` commands. |
| Deployment and host controls | Unsupported | No `deploy`, scaling, resource limits, privileged mode, devices, host networking, `secrets` or `configs`. |

Use trusted images and build contexts. Guest writes outside mounted
directories disappear when the guest exits. The dashboard stays open when a
service exits, even after all services have stopped. It shows exit codes and
keeps logs available until you quit. With `--no-tui`, an exit without a pending
retry stops the stack, except for successful jobs required by completion conditions.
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

For example, `services: {mysql: {image: "mysql:8.4", container_name: dev-mysql}}`
lets peers connect to either `mysql` or `dev-mysql`. Use the service key
`mysql` in `depends_on`. Logs and dashboard rows also use the service key.
Container names must be unique across active services, ignoring case.
They follow the same 63-character limit as service names.

## Guest resource limits

Set `ulimits` on a service. An integer sets both limits. Use `soft` and
`hard` to set them separately. The value `-1` means unlimited.

```yaml
services:
  search:
    build:
      context: .
      dockerfile: ./docker/compose/Dockerfile.opensearch
    shm_size: 256m
    ulimits:
      memlock: {soft: -1, hard: -1}
      nofile: 65536
```

Set `shm_size` to a positive byte count or a size such as `256m` or `1g`.
Before starting the service, go-compose uses bundled tools to create a
private tmpfs at `/dev/shm`. The service and health checks
share it as the configured user. Its contents disappear on restart. The
size limits filesystem capacity without increasing guest RAM. Omit
`shm_size` to keep the guest default. Volume mounts at `/dev`, `/dev/shm`
or below `/dev/shm` conflict with this setting.

The guest's `/bin/sh` applies the limits before running the service and
each health check. It uses `prlimit` when available. Otherwise, the shell
must support the requested `ulimit` flags. For example, `memlock` is in
bytes and requires `prlimit` for values that are not whole KiB.
If the guest user lacks permission to raise a hard limit or the guest
cannot apply a limit, the command fails. Host limits are unchanged.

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

After preparing all images, `up` starts independent services in parallel.
Each service starts as soon as its own dependencies satisfy their conditions.
For example, if `api` depends only on `db`, it can start while an unrelated
`worker` is still booting. Short-form `depends_on` waits for the dependency's
process to start. Use `service_healthy` to wait for its health check.
Shutdown follows reverse dependency order.

Long-form `depends_on` supports `service_started`, `service_healthy` and
`service_completed_successfully`. A required unhealthy dependency fails
startup. A successful one-shot dependency lets its dependents proceed.

Set `restart` to `"no"` (default), `on-failure`, `on-failure:2`, `always`,
or `unless-stopped`. Retries recreate the guest with the same mounts and
back off from 100ms to 10s. The retry limit counts additional attempts.
Both always-on policies last only while the foreground CLI runs.
Ctrl-C cancels pending retries.

## MySQL data volumes

For the official MySQL server image from Docker Hub or its public ECR
mirror, go-compose gives the standard server entrypoint 1 GiB of guest RAM.
With a writable mount at `/var/lib/mysql`, it defaults to `user: "1000:mysql"`.
go-linux presents mounted files as UID 1000 and ignores guest ownership
changes. This lets MySQL initialize a private data directory without
changing host permissions. When using this default user, go-compose creates
a missing `/var/log/mysql` inside the guest before MySQL starts. If you mount
that directory or a parent, ensure UID 1000 can write to the log directory.
An explicit `user` takes precedence. Custom
builds and entrypoint overrides keep their original runtime settings.

```yaml
services:
  mysql:
    image: mysql:8.0.43
    environment:
      MYSQL_ROOT_PASSWORD: ${MYSQL_ROOT_PASSWORD:?Set a local database password}
    volumes:
      - data:/var/lib/mysql
      - ./my.cnf:/etc/mysql/conf.d/my.cnf:ro
volumes:
  data: {}
```

Create `my.cnf` before starting or omit the second mount. On first startup,
wait for the server to listen on port 3306. The temporary server on port 0
only initializes the database.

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
For the official PostgreSQL server from Docker Hub or its public ECR mirror
and for `pgvector/pgvector`, go-compose sets the guest `postgres` UID to 1000
when `PGDATA` is on a writable volume or bind mount such as
`./db:/var/lib/postgresql/data`. This preserves the entrypoint’s directory
setup. Custom images and entrypoints use the general volume rules below.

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
`build` step is optional. It saves completed images without starting the
stack. The following `up` reuses the [cached build](#image-cache). If a
service specifies both `build` and `image`, it uses the local build. The
image name is neither pulled nor registered as a tag for other services.

Both `build` and `up` show context preparation, the selected Dockerfile and
target, live `RUN` output, and image loading. The dashboard selects each
new build or pull and prints its last 12 log lines on failure. Use
`up --no-tui` to keep the full stream in the terminal. Service image and
Dockerfile base pulls show manifest resolution and downloaded bytes for
each registry blob. Percentages appear when the registry sends a size.

To select another Dockerfile, set `dockerfile` to a path inside the build
context. For example, `COPY input /input` still reads `input` beside
`compose.yaml` in this configuration.

```yaml
services:
  search:
    build:
      context: .
      dockerfile: ./docker/compose/Dockerfile.opensearch
```

For custom paths, go-compose stages a temporary context where `Dockerfile`
refers to the selected file. Its adjacent `.dockerignore` file (for example,
`Dockerfile.opensearch.dockerignore`) takes precedence over the context's
`.dockerignore`. Staging skips ignored directories unless a negated pattern
could include files inside them. Long scans report the current path and
file counts. For large projects, exclude unneeded directories such as
`.git` and `node_modules` in the applicable ignore file.

For custom Dockerfiles, `COPY docker/config.yml /etc/app/` looks up just
that file. `ADD configs/*.json /etc/app/` lists only `configs/` and stages
the matches. Copies from other stages need no host files. A Dockerfile
without local inputs skips the context scan.

`COPY .`, variable sources, recursive globs and `RUN --mount` instructions
can require a full scan. For a large context, name specific sources when
possible. If a base image relies on inherited `ONBUILD` instructions to
copy local files, use the default root `Dockerfile` to keep the full context
available.

Use trusted contexts only. [go-linux-buildkit](https://github.com/suguru/go-linux-buildkit)
builds for Linux ARM64. Remote contexts and remote `ADD` sources are
disabled. The builder pulls public base images anonymously and cannot
use the runtime image cache for bases.

By default, Dockerfile `RUN` commands can resolve public names and reach
public destinations, so commands such as `apt-get update` can download
packages. This also applies to `build.network: default`. Private addresses,
host networking and outbound access for running services remain disabled.

If a build fails with `Failed to connect` within milliseconds, check whether
the host resolves to a private address. VPN and zero-trust clients can map
public names into ranges such as `100.64.0.0/10`. Allow each name explicitly,
including any redirect targets:

```sh
go-compose build \
  --allow-private-host github.com \
  --allow-private-host release-assets.githubusercontent.com
```

`build` and `up` accept the flag. It takes exact hostnames, not wildcards or
addresses, and lets `RUN` commands reach every private address and port behind
those names. It has no effect on running services or offline builds.

- Set `network: none` under `build` to disable networking for all `RUN`
  commands while still allowing base image pulls.
- Use `RUN --network=none` in the Dockerfile to isolate a single step.
- Use `--pull never` or `pull_policy: never` for an offline build. This
  disables both base pulls and `RUN` networking. Use `FROM scratch` or
  stages derived from scratch in this mode.

## Image cache

`build` and `up` share completed local images across invocations. A
`Using cached build image` message means go-compose skipped staging,
base image pulls and Dockerfile execution. The lookup hashes the Dockerfile,
target, arguments, build network setting, ignore rules and selected local
inputs. A broad `COPY .` still reads all included files to check for changes.
The OS user cache holds the build index under `go-compose/builds` and
converted images under `go-linux/images`.

Mutable base tags and network responses do not invalidate a cached build.
Use `go-compose build --no-cache` or `go-compose up --no-cache` to rebuild
and refresh the cache. Set `build.no_cache: true` or `pull_policy: build`
to rebuild a specific service. `--pull always` also forces a rebuild.
`--pull never` can reuse a completed build offline.

For services without `build`, `up` normally reuses converted images from the shared go-linux cache
(`go-linux/images` under the OS user cache directory). A cache hit skips
registry requests entirely, including for mutable tags like `latest`.
Both plain and TUI modes accept the same policies.

Set `pull_policy` per service to `missing` (also `if_not_present`), `always`,
or `never`. An explicit `--pull` overrides service policies. For local builds,
`never` blocks base-image pulls.
`pull_policy: build` requires a build context. Time-based policies are
unsupported.

| Command | Behavior |
| --- | --- |
| `go-compose up --pull missing` | Default. Pull only references absent from the cache. |
| `go-compose up --pull always` | Check the registry for updates and reuse unchanged images. |
| `go-compose up --pull never` | Require cached images. Fail before startup if any are missing. |

Run `up --pull always` when you want to refresh a tag. Each run starts
fresh guests, including when the image comes from the cache.

## Dashboard

The dashboard uses [Bubble Tea](https://github.com/charmbracelet/bubbletea).
Select a service with **j/k** or **↓/↑**. Press **Enter** to collapse or
expand its logs. Hidden logs continue updating. Press **r** to restart the
selected running or exited service in a fresh guest using its current image, mounts,
and configuration. Other services keep running. Unmounted changes are lost.
Restart the CLI to pick up Compose or dotenv edits.
Press **q** for a clean exit or **Ctrl-C**
to interrupt. Both wait for service shutdown. The dashboard includes
uptime and published ports. Each service row shows its latest 12 log lines
below it, combining stdout (`|`) and stderr (`!`). Scroll by service to see
more when the terminal is short. Once a service’s image is ready, the
dashboard clears its pull and build logs and follows application output.
`up --no-tui` still streams all output.

If a host port cannot be bound, the service and its other ports keep running.
The **PORTS** column marks the failed mapping with `bind error`. Press
**Space** for the reason, or check stderr with `--no-tui`. After freeing the
port, press **r** to restart that service and retry its bindings.

Press **Space** on a service to inspect its image, mounts, dependencies,
health settings, uptime, and restart count. CPU and memory charts show up
to 60 samples, scaled to each metric’s peak since the last restart. Load
averages and task counts come from the guest’s `/proc/loadavg`.
The dashboard samples metrics every second. When guest CPU is below 1%
and no new logs arrive, it samples every five seconds to reduce host CPU use.
Opening service details restores one-second sampling for that guest.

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

go-linux presents mounted files as UID 1000 and ignores guest `chown`.
For writable directory mounts, go-compose inspects the original image
directories in a temporary guest. If they identify one non-root service
account, go-compose changes that account’s UID to 1000 inside the disposable
service guest. For example, Redis can write snapshots and append-only files
to `./redis-data:/data` without making the host directory world-writable.

Automatic detection skips explicit Compose `user` settings, mounted account
files, conflicting owners and images where UID 1000 is already taken.
Programs that switch to a fixed numeric UID bypass account name resolution.
If the image supports it, set `user: "1000"` for those services.

- **Bind files** use `./opensearch.yml:/usr/share/opensearch/config/opensearch.yml:ro`
  or a long-form `type: bind` mount. Create the host file before starting.
  Only that file is shared. Other files in the guest directory remain visible.
  Writable binds update the host file in place. If an editor replaces the file
  by renaming a new one over it, run `up` again to mount the replacement.
  go-compose supplies the mount tools and removes them before starting the
  service. The image can omit both a shell and `mount`. go-linux buffers
  writable file shares in memory, up to 256 MiB per share. Use directory binds
  for large or frequently updated files.
- **Bind directories** use `./input:/input:ro` or `./output:/output:rw`.
  Paths are absolute or relative to the Compose file (`./` or `../`).
  Writable binds create missing directories. Read-only sources must exist.
  Review bind paths before running a stack. Writable mounts let the guest
  change host files.
- **Named volumes** use `history:/history` with `history: {}` under top-level
  `volumes:`. Services in the same project directory share
  `.go-compose/volumes/history/`. New volumes start empty and survive shutdown.
- **Anonymous volumes** use a target alone, such as `/cache`, or long syntax
  with `type: volume` and no `source`. Each mount starts empty and keeps its
  contents across service restarts. **Stopping the stack removes anonymous
  volumes.** Use a named volume to keep data across runs.
- Long syntax accepts `type` (`bind` or `volume`), `source`, `target`, and
  `read_only`. Mounts default to writable.
  New volumes do not copy files from the image.

```yaml
services:
  search:
    image: busybox:1.37
    volumes:
      - data:/data
      - /cache
    command: [sh, -ec, "echo started >> /data/log && touch /cache/marker"]
volumes:
  data:
    driver: local
    name: search-data
```

An explicit `name` uses `.go-compose/volumes/search-data/` in this example,
regardless of the project name. `external: true` requires an existing
directory under `.go-compose/volumes/` and accepts only `name` alongside it.
go-compose never looks up Docker daemon volumes. Local volume `labels` are
kept as metadata in the service plan.

For an existing host file or directory, use `driver: local` with
`driver_opts: {type: none, device: ./input, o: "bind,ro"}`. Relative devices
resolve from the declaring Compose directory. Use `o: bind` for writable
access. Other drivers and arbitrary host mount options are unsupported.

Run `GO_COMPOSE_SMOKE=1 go test -count=1 -run VolumeSmoke ./internal/runner`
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

## License

go-compose is licensed under the [MIT License](LICENSE).
Third-party dependencies retain their own licenses.
