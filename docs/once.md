# What Twice can learn from Once

Source review of [basecamp/once at 864ec7c](https://github.com/basecamp/once/tree/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f) (7 October 2026).
This review follows the Go code, UI tests and integration tests. The sketches in
[requirements](requirements.md) illustrate Twice's keyboard flow.

**Keep the speed of operating one selected app. Change what is selected.**
Once can identify an app by its hostname and build its container from settings.
Twice needs to identify a Compose project even when it has no HTTP service,
multiple images, several mounts or no running containers.

## What happens when you run Once

1. [The entry point](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/cmd/once/main.go) hands control to a
   [Cobra root command](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/command/root.go).
   With no subcommand it restores a Docker namespace and opens the terminal UI.
   Commands such as `deploy`, `list`, `update` and `exec` use the same domain
   objects. [CLI progress](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/command/cli_progress.go) checks
   for a terminal. For Twice, keep the direct launch into the dashboard and
   show progress there. Defer the parallel set of subcommands.
2. [Namespace restoration](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/namespace.go#L288-L359)
   scans containers including stopped ones, inspects namespaced names and
   settings labels, and prefers the newest candidate per app. That's useful
   for Once's replacement model. In Compose, two containers may be healthy
   replicas or a partial upgrade. Twice should start from the configured
   deployments and inspect **all** their service instances.
3. [The UI root](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/app.go#L131-L268) dispatches Bubble Tea
   messages for navigation, resize, Docker events and metric refreshes.
   [The dashboard](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/dashboard.go#L100-L281) keeps selection
   by app name across updates. Twice should key selection by `app/environment`
   and discard late registry results when the operator switches deployments.

Once's [settings screens](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/settings.go)
let people edit an app in the terminal. Twice's detail view should instead
show which `twice.deploy.yaml` and Compose files it loaded, plus a reload key.
Operators and their agents maintain those files directly.

## The look and feel worth keeping

| Once interaction | Direction for Twice |
| --- | --- |
| [Host header](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/dashboard_header.go) with CPU, memory and disk above a [scrollable stack of app panels](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/dashboard_panel.go) | Show host and Docker context, then compact deployment rows. Put environment, running version and health in the first line. Expand service metrics on demand. |
| [Terminal-aware palette](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/palette.go), selected gutter, tinted background, muted separators and a persistent help row | Use a single focus accent and a visible cursor. Keep text for health and selection when color is unavailable. Reserve space for the actual versions. |
| [Arrow keys or j/k, a for actions, g for logs, d for detail](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/dashboard.go#L22-L41) and [small shortcut menus](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/actions_menu.go) | Enter opens the deployment dashboard. Tab switches between the service table and deployment actions. Choose Release to browse tags. |
| [Cancellable confirmation with Cancel focused](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/confirmation.go), [filterable live logs](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/logs.go) and [progress feedback](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/progress.go) | Preview the exact project, services and digest before changes. Show the failing phase and stay on the selected deployment after an error. |
| [Full-screen layout and terminal size guard](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/app.go#L119-L129) | Design the compact path for 80×24 first. Add charts, mouse support and motion after keyboard operation works over SSH. |

Once's resource and traffic [badges](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/dashboard_panel.go#L121-L188)
draw on metrics. For Twice, a quiet CPU graph says little about application
readiness. Report Docker health checks separately from utilization. HTTP traffic
and visits require data that a generic Compose project may never expose.

## Deployment mechanics that change the design

| Source behavior | Consequence for Twice |
| --- | --- |
| [Application storage](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/application.go#L466-L476) mounts **one** volume at both `/storage` and `/rails/storage`. [Backup logic](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/application_backup.go) works around this storage model. | Preserve every mount through Compose. An upload directory, a shared reports volume and a database have different consistency needs. Defer backup until there is an explicit contract per service. |
| [Deploy](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/application.go#L332-L404) starts a new, uniquely named container, asks [Kamal Proxy](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/proxy.go#L186-L243) to route to it, then removes previous containers. [An integration test](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/integration/docker_test.go#L188-L227) exercises gapless updates. | Compose may recreate in place. Show possible downtime and wait for health. Running duplicate workers or simultaneous writers to a volume would be unsafe for some stacks. |
| [The settings form](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/ui/settings_form_application.go) accepts an image string. [Update](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/application.go#L175-L198) pulls the configured reference and [compares image IDs](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/application.go#L299-L330). | A tag browser is new work. Infer the repository from the rendered Compose image, list tags when the operator chooses Release and pin the operator's choice by digest. |
| [Registry authentication](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/registry_auth.go) supports app credentials and a Docker keychain. [Exec](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/container.go#L67-L129) handles the terminal via the Engine API. | Use the Docker keychain and `docker exec -it` with the selected container ID. Restore the dashboard on exit and show errors on the selected deployment. |
| [Background runner](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/background/runner.go) checks updates, backups and self-update. [Operation state](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/internal/docker/state.go) tracks outcomes. | Begin with operator-initiated changes, a small local release record and live inspection. No resident process or automatic updates in the first version. |

## Engineering patterns to reuse

- [Once's Go dependencies](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/go.mod) include Cobra, Bubble Tea,
  Bubbles, Lip Gloss, go-containerregistry and the Moby client. Start with
  the UI libraries and add the registry client for release browsing. Give Compose the
  orchestration work. Introduce direct Engine calls only for measured gaps.
- [UI integration tests](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/integration/ui_test.go) drive the model
  with key and resize messages. Exercise selection, pending requests, cancel
  and errors this way before using a real terminal.
- [Docker tests](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/integration/docker_test.go) isolate namespaces
  and test authenticated image pulls. Give Twice disposable projects, a test
  registry and a second deployment as a witness to any accidental cross-project
  change. Keep those tests separate from fast local checks.

The upstream [MIT license](https://github.com/basecamp/once/blob/864ec7c61ebeb11ede79dbe6eef1beb5b4cbe19f/MIT-LICENSE) includes a notice condition.
This project starts with independent code. Preserve the upstream notice if
substantial portions are brought over later.
