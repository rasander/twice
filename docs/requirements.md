# Twice · initial requirements

**Run `twice`, select a deployment, and operate it from the keyboard.**
The dashboard is the primary interface. People and agents edit the YAML
directly. The tool reads those files and never writes back to them.

These are the v1 requirements. See the [implementation map](plan.md) for
the corresponding packages and [operations guide](operations.md) for setup.

## Terminal flow

### 1. Find a deployment

Launch `twice` on the Docker host. The dashboard lists every configured
deployment, including stacks that are stopped or missing. Illustrative data
below fits an 80×24 terminal.

```text
 twice     cedar                    unix:///var/run/docker.sock    PRODUCTION
 ═══════════════════════════════════════════════════════════════════════════
 ● Docker online · 6 running · 2 stopped       6 managed / 8 total containers
 Docker disk  42% free (84.0 GiB) · 4 CPUs · 8.0 GiB RAM · 22 images
 Deployments                                          2 of 2  ·  2 unmanaged
    APP        ENV        RUNNING    READY  HEALTH             CPU        MEM
 ›▾ shop       PRODUCTION 1.37.0     3/3    ● running         3.2%  184.0 MiB
    ├─ web #1             busybox:1.37.0    ● healthy         2.0%   96.0 MiB
    ├─ worker #1          busybox:1.37.0    ● running         1.1%   64.0 MiB
    └─ redis #1           redis:7-alpine    ● running         0.1%   24.0 MiB
  ▸ shop       staging    1.38.0     3/3    ● running         0.7%   16.4 MiB

   shop/production  /  shop-production
   CPU 3.2%  MEM 184.0 MiB  Uptime 2h 14m
   Last deploy (UTC) 2026-12-29 12:00

 ↑↓ move  Space collapse  +/- all  ↵ open  u unmanaged  / filter  ?  q quit
```

Keep the selected row visible across refreshes and resizes. Use a cursor,
explicit environment names and health text so the view works without color.
Show the selected environment in the header across screens. Use amber and
a double rule for production. Label the production confirmation explicitly
and keep Cancel focused.
Keep each deployment on one line and use Space to toggle nested replica
rows. Use `+` and `-` for the whole catalog. Show Docker availability,
container counts and disk health. The `u` view lists unmanaged containers
without opening them or exposing deployment actions.
Hide Last deploy, Uptime, CPU and MEM in
that order as the terminal narrows. `d` toggles the selected deployment's
summary with all four values. `i` opens service details and file paths.
A broken registry must never block the dashboard.

### 2. Open a deployment

Enter opens the deployment dashboard using only local inventory and stats.
Keep the current version, readiness and resource usage visible alongside
the services and their replicas. The action list has initial focus.

```text
 shop / PRODUCTION   shop-production                               ● running
 ╭─────────────────╮ ╭────────────────╮ ╭────────────────╮ ╭────────────────╮
 │ RUNNING         │ │ READY          │ │ CPU            │ │ MEMORY         │
 │ 1.37.0          │ │ 3/3            │ │ 3.2%           │ │ 184.0 MiB      │
 ╰─────────────────╯ ╰────────────────╯ ╰────────────────╯ ╰────────────────╯

 Last deploy (UTC) 2026-12-29 12:00                             Uptime 2h 14m
 Components ───────────────────────────────────────────────────────── 3 total
    SERVICE   IMAGE          STATE          CPU    MEMORY    DEPLOYED  UPTIME
    web #1    busybox:1.37.0 ● healthy     2.0%     96MiB 12-29 12:00  2h 14m
    worker #1 busybox:1.37.0 ● running     1.0%     64MiB 12-29 12:00  2h 14m
    redis #1  redis:7-alpine ● running     0.2%     24MiB 12-27 08:14   2d 6h

 Actions ────────────────────────────────── l deployment log · a all actions
  › Release     Choose a version for web, worker
    Restart     All services, release group or one service
    Console     Choose a running replica
    Logs        Follow all services

 ↑↓ move   enter select   tab components   a all actions   i info   esc back
```

Tab focuses Components. Use arrows or `j/k` to choose a replica. Enter
opens its actions. Console targets that replica, Logs targets its service,
and Restart targets all replicas of the selected service. Helpers can
restart independently of the release group.

### 3. Select a release

Choosing **Release** fetches registry tags. Keep the running version and
local actions accessible while tags load or if the registry is offline.

```text
 ‹ shop / PRODUCTION                                  project shop-production
   Running     1.37.0   sha256:5b0da9…                web + worker
   Saved       1.37.0   sha256:5b0da9…
   Compose     untagged
   Repository  index.docker.io/library/busybox

   Releases
     TAG       ALIASES         CREATED (UTC)     DETAILS
 ›   1.38.0    1.38, latest    2026-05-13 02:21  stable · staging
   ★ 1.37.0    1.37            2024-09-26 21:31  stable · saved · production

 enter preview    / filter    r refresh tags    a actions    g logs    esc back
```

Use arrows or `j/k` in both lists. Sort by platform image creation time,
newest first, with unknown dates last. Group only tags with identical
nonempty top-level digests. Prefer full version tags and show other names
as comma-separated aliases. `/` searches all tags and ←/→ selects the
exact tag for preview. Keep the chosen tag selected while results arrive.
Mark the running row with ★ only with matching digest evidence. Flag moved
tags and mixed versions. Keep ★ separate from the cursor.
Prioritize visible rows, back off on registry rate limits and automatically
resume while the picker remains open. Reuse historical tag associations and
creation times across sessions. Verify new and active tags and changed
alias groups on a fresh list. Limit routine historical checks to 25 per list.
Press `r` to recheck everything. Keep deployment decisions independent of
the display cache.

### 4. Operate the selected deployment

`a` opens the full deployment menu. Keep the app, environment and affected
services visible through each action. Esc or `q` backs out one level.
Only the outer deployment list exits on `q`. When editing a filter, accept
`q` as text. During an active operation both navigation keys are disabled.

| Action | Behavior |
| --- | --- |
| Release | Open the tag picker. Enter on a tag opens a preview. Only explicit confirmation starts deployment. |
| Deploy version running in staging | In production, preview the exact digest verified in staging for this app. Keep the production project, services and configuration. |
| Redeploy saved release | Preview the target's saved digest, even if its original tag has moved. |
| Restart | Choose all services, the release group or an individual service. Preview every target, including stopped containers. Keep current images and settings. |
| Console | Choose a running service and replica when necessary. Suspend the TUI for the configured command and restore it on exit. |
| Stats | Show CPU and memory by service and replica. Refresh while visible. |
| Logs | Show bounded recent logs, filter by service, follow new lines and stop streaming on exit. |
| Deployment log | Show exact Docker invocations, filtered progress, exit status, duration and verification. Keep the final log available for review. |

```text
 Deploy to shop / PRODUCTION?                         cedar · shop-production

   Services     web, worker                       Redis stays running
   Running      1.37.0   sha256:5b0da9…
   From staging 1.38.0   sha256:850f8d…
   Compose      untagged  YAML stays unchanged

   Services may be briefly unavailable. A later manual Compose up can
   reapply the version in YAML.

                                  [ Cancel ]    Deploy
```

Focus **Cancel** initially. Show pull, apply, wait and verify stages in the
TUI. After success, failure or timeout, refresh actual status and stay on
the selected deployment. Explain partial changes and the failed phase.

### 5. Promote a tested release

GitHub Actions can publish a distinct tag for each build. Select that tag in
staging and verify the app. In production, use **Deploy version running in
staging** to deploy the same image. Transfer only the image identity. Use
production's Compose inputs, volumes, ports, service list and timeout.

Require the saved staging digest to match all running release instances of
the same app. Check the target repository and platform. Disable the shortcut
with a reason if staging is stopped, mixed, unhealthy or cannot be verified.
Recheck the source before applying. If staging changed, cancel the stale
preview. A moved tag must never redirect promotion to another build.

## Configuration owned by the operator

The v1 format separates host settings, deployment settings and the
Compose stack. All three are read-only inputs to Twice.

**Host catalog** — [`twice.yaml`](../examples/twice.yaml) contains global
defaults and an explicit map of stable `app/environment` IDs to files.
Resolve the catalog via `--config PATH`, then `TWICE_CONFIG`, then `./twice.yaml`.

```yaml
version: 1
# Keep the demo's saved releases beside this catalog, outside version control.
state_dir: ./.twice-state
defaults:
  wait_timeout: 90s

deployments:
  shop/production: shop/production/twice.deploy.yaml
  shop/staging: shop/staging/twice.deploy.yaml
```

**Deployment settings** — Each deployment has its own
[`twice.deploy.yaml`](../examples/shop/production/twice.deploy.yaml)
beside its environment's [`compose.yaml`](../examples/shop/production/compose.yaml).

```yaml
project: shop-production
compose: [../compose.yaml, compose.yaml]
release_services: [web, worker]
console: [sh]
```

- Resolve the deployment path relative to the catalog, then each `compose`
  path relative to the deployment file. Preserve file order. One file such
  as `compose: [compose.yaml]` is sufficient for a standalone stack.
- `project` matches the actual Compose project. Require a unique ID and
  project per deployment. `wait_timeout` bounds the readiness wait. The
  [staging file](../examples/shop/staging/twice.deploy.yaml) overrides the
  global default with `45s`.
- `release_services: [web]` updates just the main application. Include a
  worker only if it should always follow the web release. Infer the image
  repository from the first service's rendered image. For v1, require all
  release services to use the same repository. Leave other images alone.
- `console` is an optional argument array for the first release service.
  Use `sh` by default and report a missing executable clearly.

**Standard Compose** — Keep services, volumes, health checks, networks,
secrets and ports in the [base](../examples/shop/compose.yaml) and any
environment overrides. Keep Twice fields out of Compose, including custom
labels and `x-twice` extensions. Use Docker's existing registry credentials.

### After editing YAML

Press `R` to reload the catalog, deployment settings and Compose inputs. Keep
the selection by ID when possible. Removing an entry removes a row from the
dashboard and leaves Docker untouched. Reload never pulls, restarts or applies
anything. Show the failing file and field on errors, allow a retry and disable
operations that depend on invalid or stale settings.

A confirmed deploy can pick up pending Compose changes to its target services.
Disclose them in the preview and invalidate it if inputs change before
confirmation. A later manual `docker compose up` may use the YAML version
or implicit `latest`. Show the difference and offer an explicit redeploy of
the saved digest. Never reconcile it automatically.

### Release state owned by Twice

Keep the last verified release for each project in
`<state_dir>/releases/<project>.json`, outside the YAML files. The default
parent is `/var/lib/twice`. The [production](../examples/testdata/releases/shop-production.json)
and [staging](../examples/testdata/releases/shop-staging.json) examples show
the independent records. The saved version survives relaunch and reload.

Show **Running** from Docker, **Saved** from this file and **Compose** from
the rendered YAML. Before the first successful Twice deployment, show no
saved release. Browsing, cancelling, restarting, failing or seeing a new
version in Docker must leave the saved release unchanged.

## Acceptance checklist

| ID | First-release requirement | Acceptance check |
| --- | --- | --- |
| R1 | Go TUI on one Docker host | Launch directly into a keyboard-navigable dashboard. Test 80×24, terminal resize and no color. |
| R2 | Read operator-managed YAML | Load both environments from another directory. Check file order, inherited settings and a local timeout override. |
| R3 | Preserve storage and dependencies | Keep data in both web volumes, worker access to the shared volume and the Redis container and volume across an upgrade. |
| R4 | Show deployed version and health | Distinguish stopped, absent, unreachable, unhealthy and mixed instances. Show declared and running versions separately. |
| R5 | Browse registry tags through Release | Opening a deployment uses local data. Choosing Release fetches the tags. Search and refresh without blocking local actions and discard stale responses. |
| R6 | Operate entirely through the TUI | Complete deploy, single-service and project-wide restart, console and stats via keys. Return to the same selection and show failures. |
| R7 | Control the target of every change | Preview the endpoint, project, affected services and release. Default to cancel. Reject concurrent changes to the same project. |
| R8 | Remember each verified release | Save the tag, repository, digest, target, services and verification time independently per project. Reopen the store and recover distinct versions. Failed attempts never replace a good record. |
| R9 | Reload safely | Edit files externally, reload and recover from invalid YAML. No runtime changes on reload, no stale confirmations and no writes to input files during any action. |
| R10 | Support private registries | Use Docker credentials. Explain denied access, timeouts and throttling without exposing secrets or rendered environments. |
| R11 | Inspect logs | Follow application logs by service. Independently follow deployment commands and reopen their outcomes without leaking secrets or application output. |
| R12 | Promote the running staging image | Confirm production receives the verified digest even after a tag moves. Preserve staging's saved release and both environments' YAML. |
| R13 | Install or update Twice with one command | Default to stable releases. With `USE_PRERELEASE=1`, select the most recently published prerelease even before the first stable build. Verify the checksum and startup, preserve the current installation on failure and leave Docker, YAML and saved releases untouched. |
| R14 | Publish Twice manually | Provide separate GitHub Actions for prereleases and stable releases. Require a matching version and passing checks. Merges and tag pushes must never publish builds. |
| R15 | Inspect the host and expand deployments | Test nested rows, scrolling, expansion across reloads, Docker availability, accurate counts and low disk space. Verify that unmanaged containers are read-only. |

## Scope for the first release

- Support existing projects and first deployment from a tag selected in
  the TUI. Keep catalog entries and Compose settings hand-edited.
- Keep the launcher small. `twice` and `twice --config PATH` open the TUI.
  `twice --version` prints the installed build without opening a terminal.
  Defer scriptable subcommands, JSON output and unattended deployments.
- Plan for brief interruptions during Compose recreation. Revisit routing,
  readiness and worker handoff if zero downtime is required.
- Later candidates include independently versioned service groups, rollback
  by digest, start/stop, host charts, scheduling and application-aware backups.
  Multi-host orchestration, building images and a web dashboard are outside
  the initial scope.
