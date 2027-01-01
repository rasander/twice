# Implementation map

The [requirements](requirements.md) define the operating workflow. The
[ONCE review](once.md) explains the design influences. See
[operations and recovery](operations.md) for setup, deployment limits,
verification and recovery procedures.

## Implementation status

| Stage | Implementation | Checks |
| --- | --- | --- |
| 0 · Harness and release state | Go module, Make, CI, [release store](../internal/state/release.go) and [operation records](../internal/state/operation.go) | Atomic replacement, locking, interrupted operations and independent versions |
| 1 · Dashboard (R1–R2, R9, R15) | [Launcher](../cmd/twice/main.go), [catalog](../internal/config/config.go), [deployment list](../internal/ui/dashboard.go), [host health](../internal/ui/host.go) and [deployment overview](../internal/ui/overview.go) | Expansion, host inventory, read-only navigation, component actions, live stats, deployment times, uptime, responsive columns, reload and invalid files |
| 2 · Inventory (R2–R4, R8–R9) | [Compose model](../internal/compose/model.go) and [live status](../internal/deployment/status.go) | Render checks, multiple mounts, scoped inspection, replicas and drift |
| 3 · Release picker (R5, R10) | [Registry client](../internal/registry/registry.go) and [release view](../internal/ui/releases.go) | Pagination, sorting, credentials, moved tags, cancellation and errors |
| 4 · Action menu (R6–R7, R11) | [Keyboard flow](../internal/ui/keys.go), [deployment log](../internal/ui/operation.go), [stats](../internal/ui/stats.go), console and restart | Live command output, history, scoped restarts and terminal checks |
| 5 · Deploy and promote (R3–R10, R12) | [Preview](../internal/deployment/plan.go) and [execution](../internal/deployment/execute.go) | [Authenticated Docker exercise](../integration/deploy_test.go) and [TUI driver](../integration/ui_test.go) |
| 6 · Packaging | `make dist` builds Linux and macOS binaries for amd64 and arm64, checksums and an [installer](../install.sh) with opt-in prerelease updates. | [Offline installer checks](../scripts/test-install.sh), [manual stable and prerelease publishing](operations.md#publishing-twice) and [compatibility](operations.md#verification) |

## Packages

| Package | Responsibility |
| --- | --- |
| `cmd/twice` | Parse the optional `--config` flag, check for a terminal, wire dependencies and launch the TUI. Explain the TTY requirement when launched without one. |
| `internal/ui` | Bubble Tea, Bubbles and Lip Gloss. Own selection, [environment colors](../internal/ui/theme.go), focus, filtering, previews, progress and keyboard help. Run I/O as cancellable commands. |
| `internal/config` | Load the catalog and referenced deployment files, apply defaults, validate IDs and resolve paths. Leave Compose YAML to Compose. |
| `internal/compose` | Construct scoped argument vectors, run cancellable processes, extract typed models and connect terminal streams. |
| `internal/registry` | Parse image names, list tags and resolve a chosen tag to a digest. Start with [go-containerregistry](https://pkg.go.dev/github.com/google/go-containerregistry/pkg/v1/remote) and [Docker credentials](https://docs.docker.com/reference/cli/docker/login/#credential-stores). |
| `internal/deployment` | Combine declared, observed and recorded state. Plan actions and execute approved plans. Emit progress events for the dashboard. |
| [`internal/state`](../internal/state/release.go) | Read and atomically replace the last verified release per project. Lock projects and keep attempts and history separate from verified releases. |

The dashboard delegates operations to the coordinator. Tests substitute
subprocess and registry responses without launching any containers by default.

### Reading and reloading YAML

The catalog's version covers both Twice file types. Resolve each deployment
path against the directory containing `twice.yaml`. Resolve the ordered
`compose` paths against the directory containing `twice.deploy.yaml`. A
deployment's `wait_timeout` overrides the host default. Keep Twice fields out
of Docker inputs and do not infer settings from custom labels or extensions.

On `R`, read a fresh snapshot and revalidate it. Preserve focus by ID. If the
selected ID disappears, close its detail view and discard pending actions.
Invalidate old previews and ignore late results by deployment ID and reload
generation. Flag broken entries with their file paths. Keep unrelated healthy
entries usable. On a broken catalog, show a retry screen and block operations
until a valid reload. Reload never changes running services.

Recheck the target and its files before restart or deploy even if nobody
pressed `R`. If an operator or agent has edited them since preview, request
a reload and a new confirmation.

### Compose owns the stack

Use the installed `docker compose` plugin. It already understands
[file merging](https://docs.docker.com/compose/how-tos/multiple-compose-files/merge/),
[project naming](https://docs.docker.com/compose/how-tos/project-name/) and
[interpolation](https://docs.docker.com/compose/how-tos/environment-variables/variable-interpolation/).
Run from the first Compose file's directory with absolute `-f` paths and an
explicit `-p`. Pass only the ordered Compose files and, during deployment,
the image override on stdin. Keep the endpoint fixed per operation. Reject
remote endpoints for the initial single-host design and prevent inherited
Compose settings from expanding scope or removing orphans.

Project names scope default resource names. Explicit volume names, external
resources, bind paths and published host ports can still overlap. Flag shared
storage and port conflicts during validation and show affected mounts before
deploy. Preserve intentional sharing. Refuse changes that would silently switch
a live release service to different storage.

- Use [config](https://docs.docker.com/reference/cli/docker/compose/config/)
  for effective services and repositories. Treat files as trusted operator
  input. Keep any resolved secrets in memory and extract only necessary fields.
- Use [ps --all --format json](https://docs.docker.com/reference/cli/docker/compose/ps/)
  and scoped container inspection for the project's actual service instances.
  Verify project and service labels, exclude one-off jobs and handle JSON
  Lines. Test against the supported plugin versions before setting a minimum.
- [Host discovery](../internal/compose/host.go) uses formatted Docker info
  and container listings plus a local filesystem space check. Keep this
  read-only inventory separate from actionable Compose instances. Determine
  [project ownership](../internal/deployment/host.go) independently of the
  dashboard filter and individual deployment scans.
- Use [stats](https://docs.docker.com/reference/cli/docker/container/stats/)
  snapshots and bounded logs for the current view. Run
  [exec](https://docs.docker.com/reference/cli/docker/container/exec/) against
  the inspected container ID so a replacement at the same replica index
  cannot receive the command. Suspend the dashboard and restore it on exit.
- [Restart](https://docs.docker.com/reference/cli/docker/compose/restart/)
  uses `restart --no-deps` with an explicit list of existing Compose services.
  All services includes helpers. Scoped restarts can target an individual
  service or the release group. Confirm and lock the same project as deploy.
  Verify container identity, start time, image and readiness.

### Which version is deployed?

| Evidence | Meaning |
| --- | --- |
| Rendered Compose `image` | The operator's declared reference and repository, shown as **Compose**. It can differ from a deployed release. |
| Live container image reference and local image ID | What each instance was created with. A tag alone does not establish immutable identity. |
| Saved release record | The last verified tag and digest for this deployment. Associate it with running instances only when identity matches. |

Compare the daemon's image ID for the pinned reference and platform with each
running container's image ID. A multi-platform index digest, a platform
manifest digest and a local image ID are different identifiers. Preserve the
registry digest separately. Show a short digest or unverified reference if the
tag cannot be established. Show `mixed` for divergent release instances and
`drift` for a mismatch with the last verified release. Distinguish an empty
project from an unreachable Docker host. A service running without a health
check is `running`.

Fetch [OCI tags](https://github.com/opencontainers/distribution-spec/blob/main/spec.md#listing-tags)
when the operator chooses Release or refreshes the picker. Opening the
deployment dashboard uses only local Docker data. Follow pagination,
deduplicate, then check new, active, changed and due tags with at most six
concurrent lookups (three on Docker Hub). Prioritize the cursor, running
tag and visible rows. Share a [rate limit](../internal/registry/limits.go)
across repositories on a single registry and honor `Retry-After`.
Group tags by full registry digest and order the rows newest first as
results arrive. Preserve an explicit selection by tag. For multi-platform
tags, use the requested platform's
[image creation time](https://github.com/opencontainers/image-spec/blob/main/config.md#properties)
and keep the top-level digest for deployment. Reuse a complete listing for
one minute. Persist the [tag index](../internal/registry/index.go) and
[creation dates](../internal/registry/cache.go) separately. The
[refresh policy](registry-cache.md) schedules historical checks and
revalidates affected alias groups. Resolve deployment requests independently.

### Persistent release state

The [store](../internal/state/release.go) uses a private JSON file under
`<state_dir>/releases/<project>.json`. The host default is `/var/lib/twice`.
For example, [shop-production.json](../examples/testdata/releases/shop-production.json)
and [shop-staging.json](../examples/testdata/releases/shop-staging.json)
refer to the same repository but different verified digests.

- Use the validated Compose project name as the filename. Check the stored
  deployment ID, project, repository and ordered service list against the
  current target. Resolve the repository from the operator's Compose input
  before looking up a saved image.
- A missing file means no saved selection. An unreadable, unsupported or
  mismatched record needs attention. Show the path and block replacement
  until the operator repairs or archives it. Keep live inspection available.
- The [command recorder](../internal/compose/trace.go) captures Docker arguments,
  safe progress and exit status for a single operation. The TUI follows the
  bounded transcript and the journal stores it with the attempt result.
- Only the deployment coordinator can decide whether verification succeeded.
  Call `SaveVerified` under the project lock after that check. The store
  writes a private temporary file, syncs and closes it, then renames it over
  the old record. Avoid secrets and rendered configuration in state.
- The Compose override is temporary. For a confirmed redeploy, rebuild it
  from the saved digest and current target. Startup, reload and restart
  never replay it. Show drift if Docker disagrees with the saved release.

### Deployment protocol

1. **Preview.** Check the target project, local endpoint, selected services,
   running dependencies, repository and writable state location. For a tag
   selection, resolve the [immutable digest](https://docs.docker.com/dhi/explore/security-concepts/digests/).
   For redeploy, use the saved digest. For promotion, require staging's saved
   digest to match all running release instances for the same app. Check
   repository, platform and health. Carry over only the verified image
   identity and display tag. Build the plan from production's own settings.
   Render the operator's Compose files with and without a final image-only
   override like [the Compose test](../examples/compose_test.go) using
   `-f -` and stdin. Only the release images may differ. Compare with live
   state too. Show running, declared and selected versions, pending changes
   to affected services and possible downtime. Focus Cancel. For an empty
   project show the dependencies, ports and mounts before first deployment.
   Refuse an unavailable Docker host or ambiguous target.
2. **Confirm and recheck.** After confirmation, take an exclusive lock keyed by
   host and project in a shared local state directory. For promotion, lock
   both projects in a stable order and recheck staging. Invalidate the preview
   if the source, target or inputs changed. Recheck a tag only for a new tag
   selection. Promotion and redeploy use the verified digest even if that tag
   moved. Save a pending attempt separately before applying changes.
3. **Apply.** Supply the same in-memory override on stdin for each pull and
   apply invocation. Pull the named release services by digest. On first
   deployment include dependencies and use `--no-recreate`. For updates,
   keep existing replica counts and use `--no-deps` to leave helpers alone.
   [Compose up](https://docs.docker.com/reference/cli/docker/compose/up/) can
   recreate services and apply pending edits to them. Validate the scoped
   command, stdin handling and dependencies in integration tests. Never use
   `down`, prune, orphan removal or volume renewal for deployment.
4. **Verify and record.** Reinspect every target replica. Require the planned
   image, intact storage and successful health checks where defined. Compare
   mounts, including volume subpaths, with the declared stack on first
   deployment and the previous replica's actual mounts on updates.
   Commit only the target's
   release record with the new verification time. Report a save failure as
   deployed but unsaved and refresh live status. Discard the temporary
   override. A direct `docker compose up` can use the YAML tag or implicit `latest`.
5. **Recover.** On failure, cancellation or an interrupted pending attempt,
   keep the previous successful record. Refresh live state, mark partial changes
   and show the failed phase plus recovery options. Offer a new preview or
   show the last verified digest for manual recovery. Restoring an image
   cannot reverse migrations or data writes.

## End-to-end acceptance exercise

Use a disposable local registry, two uniquely named Compose projects and a
tiny test app with two good tags and one unhealthy tag. Limit cleanup to
resources created by that test run.

1. Start production with Compose and leave staging empty for its first
   deployment. Write markers to the production web volumes. Record the
   helper container ID and snapshot all input YAML.
2. Deploy different versions to production and staging. Record staging's
   container IDs. Relaunch Twice and check both saved digests. Move the
   staging tag to another image. In production, preview promotion and cancel. Assert zero changes. Confirm
   a new preview and verify production runs the original staging digest.
3. Verify markers, mounted paths, shared worker access, unchanged Redis and
   staging IDs and byte-identical input files. Relaunch Twice. Check that the
   running, saved and declared versions are shown separately. Confirm
   staging's state file and containers were unchanged by promotion.
4. Move a tag between preview and confirmation. Simulate a competing deploy,
   a pull denial, an unhealthy worker and interrupted verification. Check
   visible errors, lock release, focus recovery and no false success.
5. Edit a deployment file and a Compose file externally during preview.
   Verify stale confirmation is rejected. Reload and verify the new settings
   appear without container changes. Change one service outside Twice and
   check the dashboard reports drift.
