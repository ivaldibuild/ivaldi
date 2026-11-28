# Repository Guidelines

## Product Direction

Ivaldi is an **agentic software craft shop**, not a software factory or a coding tool. Its Agents run in harnesses such as Codex, Claude Code, and OpenCode, while Ivaldi owns context, orchestration, policy, infrastructure, state, observability, integrations, and provenance. Optimize for collaborative understanding and controlled delivery, not maximum code generation. Agents should make software development more observable, not less.

Preserve the lifecycle `Intent → Context → Plan → Craft → Verify → Review → Ship → Observe → Learn`. Important work should remain traceable from Work Item through Session, Change, commit, pull request, CI, build, deployment, and release. Prefer deterministic evidence—tests, builds, checks, repository state, and policy decisions—over an agent's assertion that work is complete.

## Project Structure & Module Organization

Ivaldi is a multi-module Go repository that builds three binaries ([ADR 0010](docs/adr/0010-one-binary-for-the-components.md), [ADR 0013](docs/adr/0013-one-agent-per-runtime.md)). `apps/control-plane` builds `ivaldi`, which runs the control plane, gateway, worker, and indexer as subcommands: each component's command is in `cmd/<component>` and its code in `internal/<component>`. `apps/k8s-agent` builds the Kubernetes runtime agent, `ivaldi-k8s-agent`, and `apps/cli` builds the `ivaldictl` CLI. This version targets Kubernetes; another runtime, such as a VPS host, gets its own runtime agent rather than a provider in the Kubernetes one. Components in `ivaldi` never import each other or the control plane, a rule `internal/boundaries` tests; what they share goes in `pkg/`. Shared libraries live in `pkg/`. Keep package tests beside their implementation as `*_test.go`. Architecture and product notes belong in `docs/`.

The root `go.work` includes the shared package module and every app module, so run Go commands from the repository root.

## Architecture Principles

- Define capability boundaries before service boundaries; a domain concept does not automatically need a microservice.
- Keep Ivaldi's domain independent of vendors. Sandbox, VCS, CI, harness, queue, and code-intelligence integrations should sit behind Ivaldi-owned interfaces when real provider variation exists.
- Treat graph engines such as Gortex and storage systems such as Turbopuffer as replaceable implementation choices, not product boundaries or required developer tooling.
- Keep orchestration state in Ivaldi rather than relying on a Session's conversation as the source of truth.
- Apply least privilege by session, repository, environment, tool, credential, and network destination. Policy and approval decisions must not be buried in provider code.
- Preserve provenance: indexed knowledge identifies its repository and commit/generation; changes link to Sessions and Work Items; deployments link to builds and commits.
- Keep humans in the workflow through review, approval, steering, and intervention.
- Before adding complexity for a speculative or vanishingly unlikely race or security edge case, explain the concrete failure mode, likelihood, and complexity cost to the user and get their buy-in. Do not silently expand scope for theoretical robustness.

Use established terms consistently: Workspace, Project, Source, Work Item, Session, Agent, Policy, Change, Build, Deployment, Release, Application, Channel, Lifecycle, Environment, Target, Registry, Cluster, Secret Store, and Variable. PostgreSQL, Redis Streams, AWS/EKS, Next.js, and individual sandbox or intelligence providers are current directions or replaceable choices—not reasons to couple domain logic to infrastructure.

"Agent" is the most overloaded of these, so keep its senses apart ([ADR 0018](docs/adr/0018-agent-vocabulary.md)):

- **Agent**: the durable AI identity ([ADR 0007](docs/adr/0007-teams-and-agent-identity.md)), an IAM principal that belongs to Teams and holds grants. "Agent" alone always means this.
- **Session**: one run of an Agent (an agent Session).
- **Harness**: the coding tool a Session runs in, such as Claude Code, Codex, or OpenCode. Not "coding agent" or "execution engine".
- **Model**: the language model a harness calls.
- **Runtime agent**: the process installed in a customer's runtime that observes and applies Deployments, today `ivaldi-k8s-agent`, one per Cluster. Always say "runtime agent" in code, the API (`/v1/runtime-agent/…`), the database, the web app, and docs, never bare "agent". Only its artifact names keep the short form: `ivaldi-k8s-agent` (the binary and its Helm chart), `apps/k8s-agent`, and `runners.agent_*`.

## Build, Test, and Development Commands

- `mise install` installs the repository's pinned tools: the Go toolchain (Go 1.27.1) and the golang-migrate CLI (`migrate` 4.20.1) used by the Makefile's migration targets.
- `go test ./pkg/... ./apps/cli/... ./apps/control-plane/... ./apps/k8s-agent/...` tests every module in the root workspace. List each module; `./apps/...` fails in workspace mode because `apps/` is not itself a module.
- `make build` builds `bin/ivaldi` and `bin/ivaldictl`, stamped with the version from `git describe`.
- `go run ./apps/control-plane/cmd serve` starts the control plane locally; `gateway`, `worker`, and `indexer` start the other components.
- `go run ./apps/cli/cmd` runs the CLI from source.
- `go vet <package-pattern>` performs static checks before review.
- `go run ./apps/control-plane/cmd migrate up` applies every capability's migrations with the copies embedded in the binary; `migrate version` prints each capability's current version, and `migrate down --capability <c> --steps <n>` rolls one back. The Makefile's `migrate_*` targets run the golang-migrate CLI against the same tables for authoring.

## Coding Style & Naming Conventions

* Use standard Go formatting: tabs for indentation, `gofmt` on every changed `.go` file, and idiomatic package names that are short, lowercase, and singular.
* Exported identifiers use `PascalCase`; unexported identifiers use `camelCase`.
* Keep Cobra command setup in `cmd/`, reusable business logic out of `main` packages, and provider details away from domain logic.
* Return errors with useful context. Avoid catch-all packages such as `utils`, `helpers`, or `common`; app-specific code belongs in `apps/<app>/internal`.
* Use interfaces to define public contracts, and testing easier.
* Make code readable where possible.
* Only write tests that are objectively necessary.

## Testing Guidelines

Use Go's `testing` package; `testify` is available in `pkg` for assertions and mocks. Name tests `TestThing` in `thing_test.go`, prefer table-driven cases for parsers and configuration behavior, and use `t.Run` for readable scenarios. Add regression coverage with behavioral changes. No coverage threshold is enforced, but new code should exercise success and error paths.

## Releases

Each component is released from its own tag (`ivaldi/vX.Y.Z`, `ivaldi-k8s-agent/vX.Y.Z`, `ivaldictl/vX.Y.Z`) by the **Release** workflow, never from a tag push. Images are promoted by digest from the `sha-<full>` image CI built and tested on `main`, so a release ships the artifact that passed. The control plane image also serves the web app ([ADR 0016](docs/adr/0016-control-plane-serves-the-web-app.md)). Versioning, rollback, migration compatibility, and the upgrade procedure are in [`docs/releases/README.md`](docs/releases/README.md).

## Commit & Pull Request Guidelines

Prefer concise Conventional Commit subjects, matching recent history: `feat(env): add validation errors` or `fix(cli): handle missing config`. Keep commits focused. Pull requests should explain the motivation and behavior, list verification commands, link relevant work, and call out configuration, security, compatibility, or architectural changes. Record consequential architecture decisions as ADRs. Include screenshots only for user-visible output changes.

## Security & Configuration

Do not commit credentials, tokens, local environment files, or generated logs. Document new configuration keys and provide safe defaults where possible; tests should inject environment lookups instead of mutating developer machines.
