# ADR 0018: "Agent" names an Agent; the deployment process is a runtime agent

- Status: Proposed
- Date: 2026-11-28
- Related: [ADR 0006](0006-release-and-delivery-tracking.md), [ADR 0007](0007-teams-and-agent-identity.md), [ADR 0013](0013-one-agent-per-runtime.md), [ADR 0014](0014-agents-serve-clusters.md), [ADR 0017](0017-control-plane-grants-secret-store-access.md)

## Context

"Agent" has come to mean four things in Ivaldi:

- **An Agent**, the durable identity of ADR 0007: a principal such as `release-agent` that belongs to Teams, holds grants, and runs Sessions.
- **The process installed in a customer's cluster** that observes and applies Deployments: `ivaldi-k8s-agent`, which ADR 0006 and ADR 0013 call a runtime agent but most code, docs, and screens call just "the agent".
- **The coding tool an Agent runs in**, such as Claude Code, Codex, or OpenCode, which `AGENTS.md` calls an execution engine, a coding agent, or an agent harness.
- **The model** behind it, sometimes called an LLM agent.

The first two meet constantly. The web app has Agent pages in settings and a Cluster page whose status card was headed "Agent". The API served `/v1/agents` (Agents) next to `/v1/agent/heartbeat` (the cluster process). A Secret Store opened "in agent mode" read like a store an Agent opens. Neither the control plane nor the runtime agent has been released, so renaming now breaks nothing deployed.

## Decision

**One word per concept.**

| Term | Means | Never call it |
|---|---|---|
| **Agent** | The durable AI identity of ADR 0007: an IAM principal of kind `agent`, a Team member, configured by orchestration. | a runtime agent, a harness, a model |
| **Session** | One run of an Agent (an agent Session), or of a human's delegated work. | an agent |
| **Harness** | The coding tool a Session runs in: Claude Code, Codex, OpenCode. Orchestration configures which one an Agent uses. | an agent, a coding agent, an execution engine |
| **Model** | The language model a harness calls. | an agent |
| **Runtime agent** | The process Ivaldi installs in a customer's runtime to observe and apply Deployments: today `ivaldi-k8s-agent`, one per Cluster (ADR 0014). | an Agent, "the agent" |

**"Agent" alone always means an Agent.** Code, the API, the database, the web app, and docs say "runtime agent" for the cluster process, never bare "agent". In this version, "the Kubernetes runtime agent" and "the Cluster's runtime agent" name the same process.

**Identifiers follow the vocabulary:**

- The runtime agent's operations are under `/v1/runtime-agent/…`, tagged `runtime-agent`, with operation IDs `runtime-agent-…`. A Cluster's runtime agent status is `GET /v1/clusters/{cluster_id}/runtime-agent`.
- A Cluster's fields, columns, and events are `runtime_agent_principal_id`, `runtime_agent_capabilities`, `runtime_agent_last_failure`, and `delivery.v1.cluster.runtime_agent_assigned`/`_unassigned`. The deploy plan's checks are `runtime_agent_assigned` and `runtime_agent_capable`.
- The Secret Store access mode in which the runtime agent opens a store with credentials it holds is `runtime_agent`, beside `federated` and `brokered`. Stored stores are migrated.
- The Helm chart is `ivaldi-k8s-agent`, named like the binary it installs, rather than `ivaldi-agent`. Its resources, and the runtime agent's defaults for its Lease and Secrets when run without the chart, are named after it.
- In Go, `delivery/runtimeagentapi` serves the runtime agent's API. Errors and types are named `ErrNotRuntimeAgent`, `RuntimeAgentRevoker`, `RuntimeAgentStatus`, and so on.

**What keeps its name.** Fields inside the runtime agent's own protocol bodies, such as a heartbeat's `agent_version`, already sit under `/v1/runtime-agent/`. The names of the runtime agent's artifacts stay as well: the binary `ivaldi-k8s-agent`, the module `apps/k8s-agent`, the `runners.agent_*` settings that configure it, and the IAM workload component `runtime_agent`. Inside `apps/k8s-agent`, where nothing else is an agent, code may say "agent" for itself.

**Historical records are not rewritten.** Earlier ADRs keep their wording, and audit records and published events keep the names they were written with.

## Consequences

- A reader can tell from one word which concept is meant: a page, endpoint, column, or log line that says "agent" is about an Agent.
- Names get longer where the runtime agent is meant. That cost falls on code and docs about deployment, which is the smaller and more operator-facing part of the product.
- The API, the database, and the store mode changed together with the runtime agent. A runtime agent built before this change cannot talk to a control plane built after it. No version of either has been released.
- A runtime agent from before the change reports the store mode `agent`, which a newer control plane does not count as `runtime_agent`. Mixed versions are not supported before the first release, so no alias is kept.
- New code and docs follow the table. Reviewers should catch a bare "agent" meaning the runtime agent.

## Alternatives considered

- **Rename the runtime agent to a new noun**, such as an outpost or a runner. Rejected for now: it would also rename the binary, module, and release tags, and "agent" is the word operators know from other platforms (GitLab's agent for Kubernetes, Octopus's Kubernetes agent). Qualifying it as "runtime agent" removes the ambiguity at less cost.
- **Rename the AI Agent**, for example to an assistant or a crafter. Rejected: Agent is the product's central term ("agentic software craft shop") and is already in ADR 0007, the API, and the web app.
- **Document the senses and leave the names.** Rejected: identifiers such as `/v1/agent/` and the `agent` store mode would still mislead anyone reading the API or the database.
