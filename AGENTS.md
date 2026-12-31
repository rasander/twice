# Working on Twice

Twice is a single-host Docker Compose TUI written in Go. Running `twice`
should go directly to the dashboard. Focus the first release on keyboard
workflows. Scriptable subcommands and an in-app editor are out of scope.
Start with [README.md](README.md). Read the relevant [requirements](docs/requirements.md)
and [implementation map](docs/plan.md) before changing behavior. [Once](docs/once.md)
is a design reference.
Check the source tree to see what is implemented.

## Development loop

- Work on the requested behavior and its tests together. Use `make build`
  and `bin/twice --config examples/twice.yaml` to exercise the dashboard.
- Use idiomatic Go, `gofmt` and the Go version in `go.mod`. Keep operations
  independent of rendering. Test keyboard navigation, resize, cancellation,
  failure recovery and selection after reload with deterministic model inputs.
- Run `make check` for normal changes. Run `make check-compose` for changes to
  examples, configuration, Compose arguments or release handling. These are
  the checks used by CI. For a focused test use `go test -run TestShopCatalog ./examples`.
  Run `make integration` explicitly for live Docker work. See the
  [verification guide](docs/operations.md#verification) for prerequisites.
- Keep examples, requirements and README usage consistent with behavior.
  Update the plan when a milestone lands or a design decision changes.
  Report checks run and any unverified behavior.

## Coding style

Adapted from [ONCE by 37signals](https://github.com/basecamp/once/blob/main/AGENTS.md#coding-style).

- Write idiomatic, modern Go. Use clear names and range over integers where
  appropriate. Comment subtle behavior that the code cannot explain on its own.
- Separate imports into standard library, third-party and Twice packages.
  Leave a blank line between groups and alphabetize each group.
- Order a type's exported methods starting with constructors, then accessors,
  then other operations. Put unexported methods below `// Private`.
  Place unexported free functions at the end under `// Helpers`.
- Keep functions focused. Extract smaller functions and types when they
  clarify behavior. Avoid speculative abstractions.
- Prefer focused tests with helpers. Use a table when it makes cases easier
  to read. Use Testify `require` for preconditions and `assert` for independent
  checks. Add assertion messages only when they explain something new.
- Run formatting, tests and vet frequently. Check editor diagnostics and
  consider Go language server modernization suggestions.

## Host and data boundaries

- People and agents edit YAML directly. Twice reads `twice.yaml`, the referenced
  `twice.deploy.yaml` files and standard Compose files. Resolve each reference
  relative to its containing file. Keep Twice settings out of Compose YAML.
- Preserve project identity, file order, service scope and mounts. Reload is
  read-only. Invalidate previews after edits. Store each deployment's verified
  release separately from YAML. Replace it only after successful verification.
- Promote the verified running digest from staging. Use the target's service
  list and Compose files. Never copy source settings or resolve a mutable tag
  again to select the promoted image.
- Pass subprocess arguments as separate values with cancellation. Keep
  registry credentials, resolved environments and raw inspect data out of
  logs, examples, snapshots and state.
- Default tests use temporary files, fake subprocesses and local HTTP test
  servers. The Compose fixture check runs `config` only. Keep live Docker
  tests opt-in, use unique disposable project names and clean up only
  resources created by the test. Avoid host-wide cleanup and volume deletion
  on operator projects.
- Exercise failure paths alongside successful changes. A recorded release
  cannot substitute for inspecting the running containers.
