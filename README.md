# twice

> [!WARNING]
> **Twice is NOT production-ready.** I built it solely for my own private use.
>
> I provide Twice as is, without warranty. If you install or run it, you do so
> entirely at your own risk. I accept no responsibility for any consequences,
> including data loss, service outages, or damage to your systems.

Twice is a keyboard-driven Go dashboard for Docker Compose deployments
on one host. Open an environment, see the running image, browse registry tags
and deploy or promote a release. You and your agents keep editing the YAML
directly.

**Inspired by [ONCE](https://github.com/basecamp/once), created by 37signals.**
Twice adapts its terminal workflow to Compose projects with multiple services
and volumes. See the [source review](docs/once.md) and
[Go conventions](AGENTS.md#coding-style).

## Install or update

**Test server.** With `jq` installed, use the following command to get the
most recently published GitHub prerelease. It works before the first stable
release, once [the installer](install.sh) is on `main` and a
[prerelease](docs/operations.md#publishing-twice) is available.

```sh
curl -fsSL https://raw.githubusercontent.com/rasander/twice/main/install.sh | USE_PRERELEASE=1 sh
```

Keep `USE_PRERELEASE=1` on the `sh` side of the pipe. If there are no
published prereleases, the installer stops and leaves your current copy in place.

**Stable builds.** Once a stable [GitHub release](https://github.com/rasander/twice/releases)
is available, use the following command to install it.

```sh
curl -fsSL https://github.com/rasander/twice/releases/latest/download/install.sh | sh
```

**To update, rerun your chosen command as the same user.** Reopen Twice
to use the new version.

The [installer](install.sh) supports Linux and macOS on amd64 and arm64.
It checks the binary's SHA-256 checksum and runs it with `--version` before
replacing `twice`. It leaves Docker, your YAML and saved releases untouched.
You need Docker with Compose to use Twice. Go is only needed to build from source.

The default location is `~/.local/bin` or `/usr/local/bin` for root.
Add the directory to your `PATH` if needed, or [choose another directory](docs/operations.md#install-or-update).

```sh
twice --version
twice --config /path/to/twice.yaml
```

## Try a Docker Hub release

Use Go 1.27 or newer, Make, the Docker CLI, Compose and a local Docker
daemon. The demo uses the official [BusyBox image](https://hub.docker.com/_/busybox)
for a small web server and worker, plus a separate Redis service. It uses
the project names `shop-production` and `shop-staging` and two loopback ports.

```sh
make demo
```

The dashboard opens without starting anything. Both release services declare
only `image: busybox`. **You choose the first tag in the TUI** for each
environment. Here is one way to test an upgrade.

1. Select `shop/production` and press Enter to open its dashboard. Choose
   **Release** to fetch Docker Hub tags. Type `/1.37.0` and press Enter to
   finish filtering. Select the exact `1.37.0` tag and press Enter to preview.
2. Review the digest, services, ports and mounts. Scroll down if needed.
   Press Tab to focus Confirm, then Enter. Twice starts web and worker at
   that digest together with their Redis dependency.
3. Repeat for `shop/staging` with `1.38.0`. Compare the version and worker
   heartbeat on [production](http://127.0.0.1:8080) and
   [staging](http://127.0.0.1:8081).
4. Open production again and choose **Release** for a new tag, or press `a` then `p` to
   promote the version running in staging. Redis stays running.

The demo saves verified releases in `examples/.twice-state/releases/`.
Quitting the dashboard leaves containers running. Run `make demo-down` to
remove both demo stacks while keeping their volumes and saved releases.
To start again, pick a tag or use `a` then `v` to preview a saved release.

## Dashboard

```text
 twice    cedar                    unix:///var/run/docker.sock    PRODUCTION
 ════════════════════════════════════════════════════════════════════════════
 Deployments                                                         2 of 2

    APP        ENV        RUNNING    READY  HEALTH             CPU        MEM
  › shop       PRODUCTION 1.37.0     3/3    ● running         3.2%  184.0 MiB
    shop       staging    1.38.0     3/3    ● running         0.7%   16.4 MiB

 shop/production  /  shop-production                    i inspect · g logs
 web #1 running   worker #1 running   redis #1 running
 CPU 3.2%  MEM 184.0 MiB  Uptime 2h 14m
 Last deploy (UTC) 2026-12-29 12:00

 ↑↓/jk move   / filter   enter open   a actions   R reload   ? help   q quit
```

The header tracks the selected environment. **Production** uses an amber
badge, a warm selection bar and a double rule. Staging and other environments
use mint and teal. The environment part of the deployment ID controls the
colors. Both `production` and `prod` match, regardless of case.

Every deployment row shows resource usage and timing as space permits.
When the terminal narrows, Twice hides **Last deploy**, **Uptime**, **CPU**
and **MEM** in that order. Press `d` to toggle the selected row's summary.

Press Enter on a deployment to see its running version, readiness, CPU,
memory, last verified deployment and uptime. **Components** shows when
Docker created each container and how long it has been running. Press
`i` for full timestamps and mount details, including volume subpaths.
Jobs required to finish successfully count as ready once they exit with
code zero.

Choose **Restart → All services** to restart the deployment including helpers
such as Redis. The menu also offers individual services and, when distinct,
the release group. Check the names and any stopped containers in the preview.
Releasing a new version still updates only the configured release group.

Press Tab to focus Components, then select a replica and press Enter.
Console opens on that replica, Logs follows its service, and Restart targets
all replicas of that service, including helpers. Press Tab
again to return to deployment actions.

| Key | Action |
| --- | --- |
| ↑ ↓ or `j` `k`, `/` | Navigate the focused list. Use `/` to filter deployments or tags |
| Enter | Open a deployment, select an action, or preview a tag |
| Tab | Switch between Actions and Components on a deployment |
| `a` | Full deployment menu, including saved releases and promotion |
| `i`, `d` | Inspect files, mounts and images, or toggle the dashboard summary |
| `c`, `s`, `g` | Console, stats and logs. With Components focused, `c` and `g` use the selected row |
| `l` | Deployment log. During confirmation, inspect the preview commands. From the dashboard, browse recent operations |
| `r`, `R` | Refresh the current list or reload the YAML |
| Tab, Enter | Change the focused confirmation button and activate it. Cancel is selected initially |
| `?` | Show keyboard help |
| Esc, `q` | Go back one level. Press `q` on the outer deployment list to quit. While editing a filter, `q` types a letter and Esc clears it. |

In the release picker, **★** marks the tag running in the selected
environment when its registry digest matches Docker. **›** follows your
cursor. **Created (UTC)** shows the image creation time for the deployment
platform. **…** means loading and **—** means the time is unavailable.

## Deployment log

Restarts, deploys, promotions and redeploys show a live log of Docker
commands, Compose progress, exit codes, elapsed time and verification.
Scroll with ↑/↓ or PgUp/PgDn and press `f` to resume following. The result
stays open until you press `q` or Esc.

Use `l` (lowercase L) to reopen recent runs and ←/→ to move between them.
Use `g` for application logs. See the [operations guide](docs/operations.md#deployment-log)
for what is stored and which output is filtered.

## Adopt a project

For an existing stack, use the exact Compose project name that owns its
containers. For a new stack, select the first release from the dashboard.
Point `twice --config /path/to/twice.yaml` at your own catalog. If you build
from source, run `make build` and use `bin/twice`. The default catalog is
`TWICE_CONFIG` or `./twice.yaml`. From another machine, use an interactive SSH session.

| Hand-edited input | Purpose |
| --- | --- |
| [twice.yaml](examples/twice.yaml) | Global timeout, optional state directory and deployment file paths |
| [shop/production/twice.deploy.yaml](examples/shop/production/twice.deploy.yaml) | Project, ordered Compose files, release services and console command |
| [shop/compose.yaml](examples/shop/compose.yaml) and [shop/production/compose.yaml](examples/shop/production/compose.yaml) | Ordinary Compose base and environment settings |

Use `release_services: [web]` to update only the main application. Use
`[web, worker]` when both share one image repository and ship together.
Twice reads the repository from the first service's rendered image and uses
your Docker login. No Twice labels or extensions are needed.

## Deploy and promote

1. Open staging, choose **Release**, select a CI tag and review the services, digest, mounts and
   pending settings. Confirm only after reviewing the entire preview.
2. After verification, Twice saves staging's tag and digest. Production
   keeps its own version.
3. In production, press `a` then `p` to deploy the verified staging image.
   Production keeps its own services, settings, ports and volumes.

**Running** comes from Docker. **Saved** is the last verified release.
**Compose** is the operator's declared image. The default saved location
is `/var/lib/twice/releases/<project>.json`. Use an absolute `state_dir` for
a shared host or a catalog-local path starting with `./` as in the demo.
Keep the same directory for everyone operating this host. The
[sample JSON files](examples/testdata/releases) are only used by tests.

Compose recreation can briefly interrupt service and apply pending YAML
edits to targeted services. A manual `docker compose up` bypasses Twice's
release store and can use `latest` for an untagged image. Twice highlights
drift and offers a confirmed redeploy.

See [operations and recovery](docs/operations.md), the
[requirements](docs/requirements.md) and the [implementation map](docs/plan.md).

## Development

```sh
make check
make check-compose
go test -race ./...
make dist
```

The Compose checks only render models. `make dist` builds Linux and macOS
binaries for amd64 and arm64, checksums and a [release installer](docs/operations.md#publishing-twice)
under `dist/`. The separate
[opt-in integration suite](docs/operations.md#verification) creates disposable
Docker projects and an authenticated loopback registry.

## Publish Twice

**Publishing is manual.** Merging to `main` or pushing a tag runs checks
without publishing a release.

In [GitHub Actions](https://github.com/rasander/twice/actions), choose
**Create prerelease** for a test build such as `v0.1.0-rc.1`, or **Create release**
for a stable build such as `v0.1.0`. Click **Run workflow**, choose the branch,
enter an unused version and confirm. The workflow tests the selected commit,
creates the tag and publishes the binaries, checksums and installer.

See [publishing instructions](docs/operations.md#publishing-twice) for GitHub CLI commands.
