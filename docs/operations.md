# Operating Twice

## Install or update

Choose a build below. For updates, rerun the same command as the same user.

### Test server

Install `jq` on the host. Once a GitHub prerelease is published, run

```sh
curl -fsSL https://raw.githubusercontent.com/rasander/twice/main/install.sh | USE_PRERELEASE=1 sh
```

This fetches the installer from the repository so it works before the first
stable release. If you are testing from a pushed branch before merging,
replace `main` in the URL with the branch containing the updated installer.

Set `USE_PRERELEASE=1` on the shell side of the pipe each time. The installer
uses the GitHub API to select the most recently published prerelease by
publication time. It skips drafts and stable releases, even when a stable
version is newer. If no prerelease exists or the lookup fails, it stops.
The installer checks that the binary's version matches the selected tag.

### Stable builds

After the first stable release, download its installer with

```sh
curl -fsSL https://github.com/rasander/twice/releases/latest/download/install.sh | sh
```

### Installation location and checks

The command runs a downloaded script as your current user. To inspect it
first, download it with `curl -fsSL -o install.sh` using the same URL, read
the file, then run `USE_PRERELEASE=1 sh install.sh` for a test build or
`sh install.sh` for a stable build. Both commands need `curl`, `awk` and either
`sha256sum` or `shasum`. The binary and checksums come from the same
release. A failed download, checksum or startup
check leaves any installed binary in place.

Root installs to `/usr/local/bin`. Other
users install to `$HOME/.local/bin`. If needed, put
`export PATH="$HOME/.local/bin:$PATH"` in your shell profile. To choose
another directory, set `TWICE_INSTALL_DIR` on the shell side of the pipe
and use that same directory for updates.

```sh
curl -fsSL https://raw.githubusercontent.com/rasander/twice/main/install.sh | USE_PRERELEASE=1 TWICE_INSTALL_DIR="$HOME/bin" sh
```

Check the installed build with `twice --version`. Reopen the TUI to use the
new version. The installer leaves containers, configuration and deployment
state alone.

## First run on a host

Run the binary on the machine that runs Compose. Use the same Docker
identity, project name, file order, working environment and registry login
that you use to administer the stack. Only local Unix Docker sockets are
accepted. Twice fixes the selected socket until you reload the catalog.

```sh
docker context show
docker compose version
docker compose ls --all
```

For example, the following catalog addresses two projects. The
paths can be absolute or relative to the file containing each reference.

```yaml
version: 1
state_dir: /var/lib/twice
defaults:
  wait_timeout: 90s
deployments:
  app/production: production/twice.deploy.yaml
  app/staging: staging/twice.deploy.yaml
```

Put this file at `production/twice.deploy.yaml` beside the existing
`production/compose.yaml`. Set `project` to the actual project name.
For staging, create the analogous file with the staging project name.

```yaml
project: app-production
compose: [compose.yaml]
release_services: [web]
console: [sh]
```

The first service determines the repository and default console target.
Other running services use `sh` for the console. For multiple Compose files
supply the base first, then overrides. Compose runs from the base file's
directory. Use Compose interpolation or service `env_file` for local
settings. Twice clears inherited `COMPOSE_*` control variables. Explicit
profiles, remote contexts and custom build workflows are outside v1.

The default state directory must be writable by the operating account for
changes. On macOS or an unprivileged Linux account, set `state_dir` to a
private absolute path the account owns. For local demos, paths starting
with `./` resolve inside the catalog directory. Use one directory for all Twice
sessions on this host. Locks only coordinate Twice processes sharing that
directory. They cannot serialize manual Compose commands or CI jobs.

Open `twice --config /path/to/twice.yaml`. Inspect the host, project,
files and mounts with `i` before changing anything. `R` rereads the catalog.
Fix invalid inputs in an editor and reload. Removing a catalog entry never
removes containers, volumes or saved state.

## Deployment list

The host summary refreshes with the deployment list every six seconds.
It shows whether the local Docker daemon responds, counts containers and
flags unhealthy, restarting or paused containers. When space permits it
includes the engine version, CPU count, memory capacity and image count.
If the daemon or inventory is unavailable, the dashboard reports that
condition instead of showing zero containers.

**Managed** counts containers carrying a Compose project label that matches
a valid catalog entry and a nonempty service label. It includes stopped
replicas and excludes one-off `docker compose run` containers. **Total**
includes every container on the selected daemon. Filtering deployments
doesn't affect either count.

**Docker disk** measures space available on the filesystem containing the
daemon's data directory on Linux. If that path is inaccessible, Docker is
unavailable or the engine runs in Docker Desktop, **Host disk /** shows
the host root filesystem. This fallback does not measure free space inside
Docker Desktop's virtual machine. **LOW** appears at 20% free or less
and **CRITICAL** at 10% or less. These checks never remove Docker resources.

Press Space to expand or collapse a deployment. Use `+` or `-` to expand
or collapse the entire catalog, including filtered-out deployments.
The nested rows show each replica's image, state, resource use and, on wider
terminals, container creation time and uptime. Use ←/→ to page through a
long group. Up and Down still move between deployments. Expansion follows
the deployment ID across refreshes and YAML reloads.

Press `u` to see **Unmanaged containers**. Use ↑/↓ or PgUp/PgDn to scroll,
`r` to refresh and `u`, `q` or Esc to return. You cannot open or operate
containers in this view. Refreshing it only checks the host and container
inventory. Per-deployment Compose inspections resume on the dashboard.

The outer list samples CPU and memory for all running containers in the
catalog together. Each row totals its own replicas and helpers. Both dashboards
count each missing service as one unavailable component under **Ready**. Last deploy
is the UTC time Twice last verified a successful deployment. An ordinary
restart leaves it unchanged.

Uptime counts from the most recent container start among the configured
release services. Restarting a release replica resets uptime. Restarting
an unrelated helper does not. A dash means the timestamp or reading is
unavailable, or the release group is not fully running.

| Terminal width | Visible metric columns |
| --- | --- |
| 108 or more | CPU, MEM, Last deploy (UTC), Uptime |
| 89–107 | CPU, MEM, Uptime |
| 80–88 | CPU, MEM |
| 71–79 | MEM |
| 48–70 | All four appear only in the selected row's summary |

Use `d` to toggle that summary when the terminal is at least 19 rows tall.

## Deployment dashboard

Press Enter on a deployment to inspect it using local Docker data. The
dashboard refreshes service state and samples CPU and memory for running
replicas. A dash means a reading is unavailable. Use Tab to move between
Actions and Components. Press `q` or Esc to go back one level. Press `q`
on the deployment list to quit Twice.

**Last deploy** records the last release verified by Twice. Each component's
**Deployed** column instead uses its container creation time. **Uptime**
counts from its latest start and is blank for stopped containers. Restarting
an existing container resets only its uptime. Times are UTC. On smaller
terminals the year or time columns may be hidden. Press `i` for full dates.

| Action | From Actions | From a component row |
| --- | --- | --- |
| Release | Fetch tags for the configured release group | Available at deployment level only |
| Restart | All services, a distinct release group or one service | Restart all replicas of the selected service, including a helper |
| Console | Pick a running replica | Enter the selected running replica |
| Logs | Follow the whole project | Follow the selected service across replicas |

Twice keeps the selected console target by container ID across refreshes.
If the container disappears, select its replacement before opening a console.
Press `a` for the full deployment menu. Application logs include both stdout
and stderr. Tab cycles through services and `f` pauses or resumes following.

**All services** includes configured services with existing containers in
this Compose project. It excludes orphaned services and one-off jobs.
Restart can start stopped containers. Review the list before confirming.
Twice verifies that the same containers restarted with their existing
images and waits for configured health checks within `wait_timeout`.

## Deployment log

Press `l` at confirmation to review the commands used to build the preview.
Returning to confirmation focuses Cancel. After confirming, the log follows
execution automatically. Scroll up to pause, press `f` to follow again, and
use Ctrl+C to request interruption. Changes may already have taken effect.

The log shows UTC timestamps, working directories, shell-quoted Docker
arguments, image overrides supplied to `-f -`, lifecycle messages, command
exit status, duration and the verification result. Registry lookups run in
Go and appear as steps. To protect secrets, Twice filters process output
to recognized progress and diagnostics. It omits raw Compose configuration,
inspect responses, credential values and application logs.

Open **Actions → Deployment log** or press `l` on a deployment. Left moves
to older runs and Right to newer ones. Twice reads up to 20 recent attempts
from the last 2 MiB of `operations/<project>.jsonl` under `state_dir`.
Each transcript retains up to 1,024 entries and 128 KiB of text. History is
written when a started attempt finishes. Cancelled previews and failures
before the attempt begins are not saved. Earlier versions' entries show
their original summaries. Protect the journal like the rest of the state
directory, as it includes local paths, project names and image references.

## Release semantics

- Put the image repository in Compose, for example `image: busybox`. Twice
  displays `untagged` for that declaration. Choose a version from the TUI.
  Running Compose directly can use its implicit `latest` instead.
- When Docker reports an empty project, the first deployment preview shows
  the release group and its dependencies, published ports and mounts. After
  confirmation Twice starts that group and its dependencies. Twice checks
  each expected replica before saving the release. A job that exits with
  code zero satisfies `service_completed_successfully` and counts as ready
  for promotion. Failed or unfinished jobs block promotion. Subsequent
  deployments target the release group only. Provision unrelated services
  separately if needed.
- Publish a distinct tag for each build. Authenticate to the registry with
  Docker. Twice uses the standard OCI registry API and Docker credentials
  for all registries, including GHCR. It caches the tag list and tag
  lookups in memory for one minute. Press `r` to recheck the tags.
- The picker starts with up to six concurrent tag lookups per registry,
  or three for Docker Hub. It prioritizes the selected tag, running tag
  and visible rows. An HTTP 429 pauses that registry and halves concurrency
  down to one. The countdown follows `Retry-After` when supplied. Without
  a usable delay, repeated throttling increases the wait from five seconds
  to at most five minutes. Twice resumes automatically while the picker
  is open and gradually restores concurrency after successful lookups.
  For a permission error, check `docker login` and press `r` to retry.
- **Created (UTC)** comes from the platform image's configuration. A push,
  retag or deployment may have happened later. Twice checks every tag
  on the first scan and sorts by creation time, newest first. Undated images
  appear last.
- The [tag cache](registry-cache.md) under `<state_dir>/cache/registry/`
  stores creation dates and the digests last observed for hashed tag names.
  The picker shows cached rows once the registry returns a complete tag list.
  Each fresh list checks new, running, saved, floating and recently moved
  tags and their aliases, plus up to 25 overdue historical tags. When a tag
  moves, Twice checks both affected groups. Stable tags can go weeks between
  checks, so a displayed association may be stale. Use `r` to force a full
  check. Removing the cache leaves verified releases and history intact.
- A failed check leaves the previous result unverified and does not reset
  its expiry. A missing or unwritable cache does not block the picker.
- Tags pointing to the same full manifest or index digest share one row.
  Twice prefers a full stable version as the display name. The star marks
  the row containing the running tag, including an alias, once the tag
  has been checked and its digest matches the live image. Use ←/→ to
  cycle through all names, including any that do not fit. Filtering with
  `/` matches aliases too. The footer
  identifies the exact tag that Enter will preview and save on success.
- New tag selections resolve to a digest at preview and again inside the
  project lock. A moved tag invalidates that preview. Saved redeploys and
  promotions use the digest directly. The registry must still serve it.
- Promotion pairs `app/production` with `app/staging`. It requires the same
  repository and compatible platform. Twice checks the source against its
  saved release and rechecks both projects before applying the selection.
- The release group may include cooperating services from one repository.
  Helpers retain their own images. The preview compares the merged model
  with the original and shows services whose configuration hashes changed.
  The warning identifies affected services. Inspect the individual changes
  before confirming. Docker health checks are used where available.
  Otherwise a running container satisfies the readiness check.
- Twice blocks an update if its Compose files would detach or replace a
  live volume or bind mount, including a change to `volume.subpath`.
  Reconcile intentional storage changes with Compose first. For implicit
  image volumes, Twice checks Docker's anonymous volume label and the new
  image's volume declarations. If the new image drops a volume, Compose
  can explicitly retain the same storage at the same target. Twice checks each
  replica's storage again after recreation, before saving the release.
  If verification fails, inspect the live mounts before retrying.
- Twice passes an in-memory image override to Compose. It never writes the
  operator's YAML. Normal Compose operations do not automatically read a
  Twice release file. Keep that in mind when running Compose outside Twice.
- Restart keeps the current containers and images. A deploy may recreate
  containers in place. Neither action provides a zero-downtime guarantee.

## Recovery

| Observation | Response |
| --- | --- |
| `absent` | Verify the project name and select an initial release. If a release was saved previously, use `a` then `v` to redeploy it. |
| `unavailable` | Check the local socket and daemon permissions. Twice blocks changes until it can inspect the project. |
| A tag followed by `?` | Docker reports this creation reference. Its association with a saved release has not been verified. Inspect the digest and container IDs with `i`. |
| `mixed` or `drift` | Inspect each instance and its health. For the last verified version, open `a` then `v`, check the digest and confirm. |
| Registry error | Check Docker login, repository permissions and rate limits. Retry with `r`. Local stats, console and logs remain available. |
| Unfinished operation | Check for another running Twice process, inspect current containers and logs, and review the pending record. A subsequent confirmed operation archives the interrupted record. |
| State file mismatch | Check the target ID, project, repository and service list. If the project was intentionally repurposed, archive its old record outside `releases/` before deploying. |
| Deployed but unsaved | Check space and permissions. Inspect Docker before retrying. The previous record may no longer match the running containers. |

Interrupted or unhealthy deploys may leave a partially updated project.
Inspect the running containers and `g` logs before retrying or restoring an
image. Reverting an image does not reverse data writes or schema migrations.
Take application-appropriate backups before deploying changes that require
them. Twice performs no automatic rollback or backup.

Under `state_dir`, `releases/<project>.json` stores the last successful
release, `locks/` contains advisory file locks and `operations/` contains
pending attempts and per-project JSON Lines history. The presence of a lock
file alone does not mean a lock is held. Keep this directory private.
Console output and logs may contain application secrets.

## Verification

| Environment | Coverage |
| --- | --- |
| Go 1.27.5, macOS arm64 | Build, unit and race tests, interactive terminal |
| Docker Desktop with Engine 29.9.2 Linux arm64 and Compose 5.6.1 | Two isolated projects, authenticated registry, keyboard promotion, health failure and recovery |
| Linux arm64 | Unit suites in an isolated container and binary startup |
| Linux amd64 | Cross-build and emulated binary startup |
| macOS amd64 | Cross-build |

These are tested targets. Older Compose plugins must support JSON config,
ps, stats, ordered stdin overrides, scoped pulls and `up --wait`. The suite
has not established a minimum plugin release.

`make check` runs unit tests, formatting and vet. `make check-compose` runs
render-only checks against sample files. Neither requires a live daemon.

Run `make integration` explicitly with a working local Docker daemon,
`htpasswd` and the Compose plugin. The suite uses `registry:2` and
`busybox:1.37.0`, isolated Docker credentials, a dynamically assigned
loopback port, random project names and test-owned volumes. It removes its
own registry, application images and projects on exit. Docker may cache the
base images. The GitHub Actions workflow also has a manual live-test option.

## Publishing Twice

Run `make dist` to build four binaries, `install.sh` and `checksums.txt`
locally. Verify them with `(cd dist && shasum -a 256 -c checksums.txt)`.
Run `sh scripts/test-install.sh dist` to exercise the packaged installer
against the local host build in a temporary directory.

Publishing requires a manual run. Once the workflow files are on `main`,
open [GitHub Actions](https://github.com/rasander/twice/actions), select one
of the workflows below and click **Run workflow**. Choose the branch and
enter an unused version including the leading `v`. The workflow creates the
tag for you. Merges and tag pushes run checks only.

| Workflow | Example version | Result |
| --- | --- | --- |
| [Create prerelease](../.github/workflows/prerelease.yml) | `v0.1.0-rc.1` | Public prerelease for test servers. The latest stable release stays unchanged. |
| [Create release](../.github/workflows/release.yml) | `v0.1.0` | Public stable release marked as latest. |

You can also start the workflow from a checkout using the GitHub CLI.
For a test build, run

```sh
gh workflow run prerelease.yml --ref main -f version=v0.1.0-rc.1
```

Use a new version such as `v0.1.0-rc.2` for the next build. Once the run
succeeds, rerun the [test-server installer](#test-server).

When you want to publish a **stable release**, run

```sh
gh workflow run release.yml --ref main -f version=v0.1.0
```

Both workflows use the [same publishing steps](../.github/workflows/publish.yml).
They validate the version, run the checks, build and test the installer,
then tag the selected commit and publish the release assets. If an upload
fails after tag creation, check GitHub for an existing tag or draft before
retrying with a new version. Existing tags are never moved.
