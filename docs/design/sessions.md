# Sessions, sandboxes, and harnesses

- Status: Draft
- Date: 2026-12-20
- Related: [ADR 0001](../adr/0001-deployment-topology.md), [ADR 0002](../adr/0002-gateway-integration-ingress.md), [ADR 0003](../adr/0003-identity-access-and-policy.md), [ADR 0004](../adr/0004-credentials-and-keys.md), [ADR 0007](../adr/0007-teams-and-agent-identity.md), [ADR 0008](../adr/0008-reaching-customer-systems.md), [ADR 0017](../adr/0017-control-plane-grants-secret-store-access.md), [ADR 0018](../adr/0018-agent-vocabulary.md), [ADR 0020](../adr/0020-runner-channel.md), [IAM data model](iam-data-model.md), [provenance data model](provenance-data-model.md), [approvals](approvals.md), [workload enrolment](workload-enrolment.md)

A **Session** is one run of an Agent on a Work Item ([ADR 0018](../adr/0018-agent-vocabulary.md)). This document designs how Ivaldi starts a Session, where it runs, how the harness inside it is driven, what it may reach, and what Ivaldi records about it. It covers the Craft and Verify steps of `Intent → Context → Plan → Craft → Verify → Review → Ship`, and the hand-off to Review: a pull request whose commits are recorded as a Change.

Most of what a Session needs around it already exists:

- IAM has the identity: `agent_session` principals, `agent_session_scopes`, and Agents ([ADR 0007](../adr/0007-teams-and-agent-identity.md)).
- Policy already holds agent Sessions' Deployments for approval and denies them administration.
- Provenance records Changes that name a Session.
- `orchestration` stores Agent configuration, Sandbox Profiles, Sessions and their event logs.

IAM creates a Session identity, issues its credentials and revokes them. The control plane queues Sessions, leases them to workers, and routes steering and cancellation through the runner inbox. `ivaldi worker` enrols, heartbeats, and polls its inbox ([running workers](../self-hosting/workers.md)). With a sandbox provider set up, it runs Sessions in [OpenCode](#opencode-first) or [Claude Code](#claude-code). Without one it advertises no contracts, so the control plane sends it no Sessions.

## Decisions this design is built on

- **A Session works on one Work Item.** `iam.agent_sessions.work_item_id` is already required. The Work Item carries the intent and its acceptance criteria, which are what the Session verifies against. A Session started without one has no recorded intent, so the API refuses it. This needs the Work Item core first: Phase 1 of the intake and Work Item plan.
- **Every Session runs as an Agent** ([ADR 0007](../adr/0007-teams-and-agent-identity.md)). The first version builds only Sessions a person starts, which act with that person as delegator. Autonomous Sessions, started by a Work Item assignment or an incident with no delegator, come after (see [Building it](#building-it)).
- **Orchestration owns the Session, and IAM owns its identity.** The Session record, its events, the Agent's run configuration, Sandbox Profiles, and the Session API live in `apps/control-plane/internal/orchestration`. The `agent_session` principal, its scope, and its tokens stay in IAM, as [ADR 0005](../adr/0005-data-model-ownership.md) places data with its capability.
- **Ivaldi holds the Session's state, not the harness's conversation.** The Session's status, plan, checks, commits, pull request, and every person's intervention are Ivaldi records. The harness's conversation is input to them, not the source of truth (`AGENTS.md`).
- **The worker runs Sessions, never the runtime agent.** `ivaldi worker` is the data-plane component that runs Sessions ([ADR 0001](../adr/0001-deployment-topology.md)). The runtime agent has write access to production clusters. Running untrusted code next to it would put that access one escape away, and [ADR 0013](../adr/0013-one-agent-per-runtime.md) keeps each runtime agent to its runtime.
- **One disposable sandbox per Session.** It is created when the Session starts and destroyed when it ends. Nothing in it survives except what the Session pushed to its branch and what it reported. A Session continuing earlier work starts a new sandbox from that branch.
- **The sandbox holds no credentials.** The model API key, the Git token, and the Session's Ivaldi token stay in the worker. The sandbox reaches the model, Git, and Ivaldi through the worker's egress proxy, which adds the credentials on the way out (see [Credentials and egress](#credentials-and-egress)). Whatever the harness or the code it runs does, it cannot read a credential it never had.
- **The Session pushes only to its own branches.** The egress proxy refuses any ref update outside `ivaldi/<session ID>/…`. Merging into any other branch is a Change being released, which [ADR 0007](../adr/0007-teams-and-agent-identity.md) gives to people and to policy.
- **Harnesses and sandboxes sit behind Ivaldi-owned interfaces.** They vary for real: OpenCode, Claude Code, and Codex differ in how they are started and what they emit, and sandboxes can be hosted VMs or Kubernetes Pods. Both interfaces live in the worker, so the control plane sees only Ivaldi's own Session events.
- **OpenCode is the first harness.** It runs as a server inside the sandbox with an HTTP API, so the worker sends prompts, steers, and interrupts, and reads what it did, with requests rather than through a process's input and output.
- **Hosted VMs are the first sandboxes: boxd and exe.dev.** A self-hosted operator gives the worker a provider's API token and runs nothing else for sandboxes. Running sandboxes on the operator's own Kubernetes cluster comes later (see [Sandboxes](#sandboxes)).
- **The worker reaches each sandbox over SSH, and the sandbox reaches the worker back through the same connection.** The worker runs commands, copies files, and talks to the harness's server over SSH. It opens a reverse tunnel in that connection, so the sandbox reaches the worker's egress proxy at an address on its own loopback interface. The proxy needs no public address, and the provider only has to block other outbound traffic.
- **Ivaldi's tools reach the harness through MCP.** The harness calls Ivaldi, to read the Work Item, update its plan, record a check, or open a pull request, through the gateway's MCP module ([ADR 0002](../adr/0002-gateway-integration-ingress.md)) with the Session's token. The gateway never forwards that token. It trades it for a token of its own for the same Session (see [Authorization](#authorization)). Every call is authorized by the single authorizer and audited.
- **The worker talks to the control plane over the runner channel** ([ADR 0020](../adr/0020-runner-channel.md)): plain requests up, a long-polled inbox down.

## Vocabulary

This design adds three terms. `AGENTS.md` lists them once the design is accepted.

| Term | Meaning | Not to be confused with |
|---|---|---|
| **Worker Pool** | A named group of enrolled workers that run Sessions, and later [ADR 0008](../adr/0008-reaching-customer-systems.md)'s data-plane lookups. | a Cluster, which runtime agents serve |
| **Sandbox** | The disposable, isolated machine one Session runs in. | an Environment, which is where Releases are deployed |
| **Sandbox Profile** | A Project's recipe for its Sessions' sandboxes: what they start from, resources, setup commands, and the network destinations allowed beyond Ivaldi's own. | an Environment |

"Environment" is never used for a sandbox, in code or in the API.

## Domain model

```mermaid
erDiagram
    sessions }o--|| work_items : "works on"
    sessions }o--|| agents : "runs as"
    sessions ||--|| agent_sessions : "acts with"
    sessions ||--o{ session_events : "records"
    sessions }o--|| sandbox_profiles : "runs in"
    sessions }o--o| worker_pools : "placed on"
    worker_pools ||--o{ workloads : "served by"
```

`work_items` belong to `workitem`, `agents` and `agent_sessions` to IAM, and `workloads` to IAM. They are referred to by plain IDs.

### Session (`orchestration.sessions`, prefix `ses`)

- **Scope:** `organization_id`, `workspace_id`, `project_id`, `work_item_id`. The Project is the Work Item's, copied and immutable.
- **Who:**
  - `agent_id`: the Agent principal the Session runs as.
  - `principal_id`: the `agent_session` principal created for it, unique.
  - `delegator_principal_id`: the person who started it. Nullable for autonomous Sessions, once they exist.
  - `trigger`: `person`, or `comment` when a comment at the provider started it, whose address is `trigger_url`. Later also `work_item_assigned`, `incident`, and `schedule` with autonomous Sessions.
- **What it works on:**
  - `sources`: the Sources it may clone and push to, all in the Project.
  - `base_ref`: the branch, tag, or commit it starts from. It applies to every Source that has it, and the others start from their default branch.
  - `branch`: `ivaldi/<session ID>/<slug of the Work Item's title>`.
  - `continues`: the open pull requests of an earlier Session that it works further on, at most one per Source (see [Working further on a pull request](#working-further-on-a-pull-request)). In those Sources it uses the pull request's branch.
  - `instructions`: what the person asked for on top of the Work Item, at most 16 KB.
  - `background`: what other people wrote around a comment that started it, at most 32 KB. The prompt gives it to the model as information, not as instructions. It is never read back through the API.
- **How it runs:** `harness`, `model`, `sandbox_profile_id`, `worker_pool_id`, and `mode`:
  - `plan_first` plans, and changes nothing until a person approves the plan (see [Approving a plan](#approving-a-plan));
  - `direct` goes straight to work.

  They are copied from the Agent's configuration and the Project's settings when the Session is created, so changing the Agent later does not change a Session already running.
- **Where it runs:** `worker_principal_id` and `lease_expires_at`, set while a worker holds it.
- **State:**
  - `status`, `status_reason`, `started_at`, `ended_at`;
  - `usage`: model tokens in and out, and the sandbox's running seconds.

  The plan and the pull requests are not fields of the Session. Its events hold them (`plan_proposed`, `plan_updated` and `pull_request`), and the Change names the Session. Only `plan_approved_at`, when a person approved the plan, is kept on it. What becomes of a pull request is kept beside the Session (see [After the pull request](#after-the-pull-request)).

### Status

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> provisioning : a worker claims it
    queued --> failed : invalid specification
    provisioning --> running : the harness started
    running --> waiting : it asks a person, or proposes its plan
    waiting --> running : the harness has the answer
    running --> succeeded : a turn ended with nothing left to do
    running --> failed
    provisioning --> failed
    waiting --> failed : no answer before the deadline
    queued --> cancelled
    provisioning --> cancelled
    running --> cancelled
    waiting --> cancelled
```

- `succeeded` means the harness finished its work. The worker decides that, not the harness. A server harness such as OpenCode waits for more input after every turn, so a Session succeeds when a turn ends with no steer queued, no question open, and no command running in the background (see [OpenCode first](#opencode-first)). It does not mean the Work Item is done: the Work Item's acceptance criteria and its review decide that.
- `failed` carries a reason:
  - `invalid_spec`: the Work Item or a Source became unavailable before the worker could claim the Session. The claim continues to the next queued Session. Transient lookup errors leave the Session queued.
  - `harness_failed`: the harness failed, or its process exited;
  - `limit_reached`: the harness would have gone on past the Agent's `max_turns` or `max_cost`;
  - `push_failed`: the harness finished, but its commits could not be pushed;
  - `unsupported_mode`: the worker does not know the Session's mode, for example because it is older than the control plane;
  - `unsupported_harness`: the worker does not have the Agent's harness, for example because it is older than the control plane;
  - `worker_stopped`: the worker was stopped while it ran the Session;
  - `credentials_failed`: the worker could not get or renew the Session's credentials;
  - `repository_permission_missing`: Ivaldi's App lacks a permission it needs on the account that holds the Session's repositories. The worker does not ask again, its log names the permission, and so does an `error` event when the Session had not started;
  - `clone_failed`: a Source could not be cloned, or no Source has the base ref;
  - `setup_failed`: one of the Sandbox Profile's setup commands failed;
  - `model_credential_missing`: the worker does not have the model credential the Agent names, or cannot read it. No sandbox is created;
  - `sandbox_failed`: the sandbox could not be created or died;
  - `sandbox_key_refused`: the sandbox provider did not accept the worker's key, or does not let it do what the worker needs;
  - `sandbox_lost`: the worker could not reconnect to the sandbox for `sandbox.reconnect_timeout`, 10 minutes by default;
  - `runner_lost`: the worker stopped renewing its lease for three heartbeat intervals;
  - `timed_out`: the Session ran past its Sandbox Profile's maximum duration, 4 hours by default, not counting the time it waited for answers;
  - `unanswered`: nobody answered its question in time (see [Asking a person](#asking-a-person));
  - `plan_not_approved`: nobody approved its plan, or asked for changes to it, in time (see [Approving a plan](#approving-a-plan)).
- Before it deletes the sandbox, the worker pushes the Session's branch in each Source where it has commits that the remote lacks. It does so when the Session failed too, after stopping the harness, but not when a person stopped it, the sandbox is lost, or its plan was never approved. Work that was not committed is gone.
- A lost worker is not retried in another sandbox. Anything not pushed is gone. A person can start a Session that continues the branch.
- Ending a Session, in any final status, revokes its `agent_session` principal and its Git token, and asks the worker to destroy the sandbox.

**The Work Item moves with its Sessions and their pull requests.** Starting a Session on an `open` or `ready` Work Item moves it to `in_progress`, and opening a pull request moves it from `in_progress` to `in_review`, both as the system. Nothing a Session does moves a Work Item back, or to `done` or `cancelled`. What a person does with its pull request can: merging it can move the item to `done`, and closing it moves the item back.

### After the pull request

A Session usually ends long before anyone reviews its pull request, so Ivaldi follows the pull request rather than keeping the Session, its sandbox, and its worker's slot waiting. `orchestration.session_pull_requests` holds each one a Session opened, by Source and number, with its status: `open`, `merged`, or `closed`, which means without being merged.

1. **Ivaldi learns that it changed.** GitHub sends a webhook when a pull request is merged, closed, or reopened, and the gateway passes it on as `versioncontrol.v1.provider.pull_request_changed` with the number only. The control plane then reads the pull request from GitHub, so webhooks that are late, repeated, or out of order do no harm. `serve` also reads each open one every 15 minutes, in case a webhook was missed or the App sends none. It asks once a day about one it cannot read, such as when the Connection is suspended. A closed one is not checked: only a webhook says that it was reopened.
2. **The outcome is recorded** in one transaction, as the system: the status, a `pull_request_changed` event in the Session's log, which may come after the Session has ended, an audit record, and the domain event `orchestration.v1.session.pull_request_changed`, which [notifies](notifications.md#a-sessions-pull-request-is-merged-or-closed) the person who started the Session. A merge is final.
3. **The commits that landed are recorded as a Change** with the Session and the Work Item, unless a Change holds them already. A squash or a rebase makes commits that the Session never pushed, and a Release built from them would otherwise not be traced to it. A rebase is recognised by its commits' messages. Of a pull request with more than 100 commits, only the merge commit is recorded.
4. **The Work Item moves**, if it is `in_review` and no other pull request of its Sessions is open:
   - **merged:** to `done`, when every acceptance criterion is confirmed and no other Session is working on it. Otherwise it stays, and the person is asked to confirm the criteria that are left;
   - **closed:** to `ready`, or to `in_progress` while a Session works on it;
   - **reopened:** back to `in_review`, from either.

   When a Session has one pull request merged and another closed, the item stays in review for a person to decide. An item that a person has moved elsewhere is left alone.
5. **Agents are told.** A Session still running gets the outcome as a `steer` message, unless it waits for an answer. A Session started later on the same Work Item finds its earlier pull requests and their outcomes in its first prompt.

### Working further on a pull request

Someone who reviews a pull request can tag Ivaldi in a comment there ([set-up](../self-hosting/version-control.md#talking-to-ivaldi-on-a-pull-request)). `orchestration/comments` acts on it:

1. **The gateway passes the comment on** as `versioncontrol.v1.provider.comment_added`, when a person wrote it and it contains an `@`. The control plane checks that it names Ivaldi outside quotes and code.
2. **Whoever wrote it acts as themselves.** Their GitHub account's ID, never its name or an email address, leads to the User who connected it. Every check below is made for that User. Someone unknown who belongs to the repository is told once how to connect, and anyone else gets no answer.
3. **A Session that still works on the pull request gets the comment as a message**, or as the answer to its question. This needs the same permission as steering it in the web app.
4. **Otherwise a new Session starts**, as the commenter, with the earlier Session's Agent and Sources. It `continues` the pull request, and those the earlier Session has open in other Sources. The comment is its `instructions`. The description and the other comments are its `background`, because anyone may have written them.
5. **Ivaldi replies** where the comment was written. `orchestration.comment_replies` queues the replies, in the transaction that makes each one true, and `serve` sends them, trying again while the provider is away.

`orchestration.comment_requests` holds each comment acted on, so a webhook that is delivered twice does nothing the second time. The Work Item's lock makes comments take turns, so two never start two Sessions on one branch.

A continued branch is the one exception to the rule that a Session has its own branches. The worker's proxy allows a push to exactly that branch, in that Source only. Other people may push to it as well, so a push that is refused for being behind is rebased onto theirs and tried again. Nothing is ever pushed with force by the worker.

`session_pull_requests.session_id` stays the Session that opened the pull request, and `current_session_id` is the last one that worked on it. What becomes of the pull request goes into both logs. Each Session's commits are recorded as its own Change. The person who started the first Session is the one who is notified of a merge.

Only a worker that advertises `work_available` [v2](../../schemas/work-available.v2.json) gets such a Session, because an older one would start a new branch.

### Asking a person

An Agent that lists the `ask_question` tool can ask a question, with up to six choices, when it cannot go on without the answer.

1. **The Session starts to wait.** The gateway passes the call to `POST /v1/sessions/{id}/questions`. In one transaction the control plane records a `question` event, keeps the question on the Session (`question`, prefix `qst`), and moves the Session to `waiting`, which [notifies](notifications.md#a-session-waits-moves-on-or-fails) the person who started it. The tool's result tells the model to end its turn.
2. **The worker keeps the sandbox.** When the turn ends, the worker asks the control plane whether a question is open. If one is, it waits instead of finishing the Session.
3. **A person answers.** Whatever a person sends to a waiting Session with `POST /v1/sessions/{id}/messages` is the answer, whether or not it is one of the choices. It is recorded as a `steer` event that names the question, and reaches the worker as an `answer` message. An Agent's Session cannot answer. Whoever may steer the Session may answer.
4. **The Session goes on.** The worker gives the answer to the harness and reports `running`. Until then the Session stays `waiting`, so an answer on its way is never lost to a worker that finishes the Session first.

A Session has one question open at a time, and asking another is refused. Its questions share 24 hours in all, because its identity expires that long after its maximum duration. The worker fails the Session as `unanswered` when the time is up, after pushing its commits. If the worker is lost meanwhile, the lease expires as usual.

`max_duration` stands still while the Session only waits for an answer. The Agent's `max_turns` and `max_cost` still hold: a Session that has reached one fails as `limit_reached` when it asks, since an answer could not move it on. The Session keeps its slot on the worker and its sandbox while it waits, and ends as `worker_stopped` if the worker is stopped.

A worker that does not advertise `answer` would finish the Session at the end of the turn, so the tool refuses there and tells the model to go on without an answer. Upgrade the control plane before its workers.

### Approving a plan

A Session started with `mode: plan_first` shows a person its plan before it changes anything. It needs no tool of Ivaldi's, so it works without the gateway's MCP module.

1. **It plans.** The first prompt asks for a plan and says that nothing may change yet. OpenCode uses its `plan` agent to disable edits. For Claude Code the worker denies permission requests for edits and shell commands. Both can still read and search.
2. **It proposes the plan.** What the harness says last in the turn is the plan. The worker sends it as a `plan_proposed` event, and in the same transaction the control plane keeps it on the Session as an open question of the kind `plan` and moves the Session to `waiting`, which notifies the person who started it. If the turn ends without a word, the worker asks for the plan once more, and then fails the Session as `harness_failed`.
3. **A person decides.**
   - **Approve:** `POST /v1/sessions/{id}/plan/approve` with the plan's `question_id`. The ID makes sure that a person approves the plan they read: if another has replaced it, the answer is 409. It is recorded as a `plan_approved` event and as `session.plan_approved` in the audit log.
   - **Ask for changes:** any message to the waiting Session. The harness plans again, and its next plan replaces this one.

   Both need `session.steer`, and an Agent's Session can do neither. Both reach the worker as an [`answer`](../../schemas/answer.v2.json) message whose `decision` is `approved` or `changes_requested`.
4. **It works.** Once the plan is approved, the worker gives the harness its editing tools back and tells it to carry out the plan. From there it is like any other Session.

Until then nothing leaves the sandbox. The worker's proxy refuses every push, the control plane refuses `open_pull_request` and `propose_criterion_met`, and when the Session ends the worker does not push its commits. A command that the harness runs could still change files in the sandbox. The prompt forbids it, and the gates above hold even if the model does not listen.

A Session can also ask questions while it plans. Plans and questions share the 24 hours and the rules on `max_duration`, `max_turns` and `max_cost` above. When the time is up on a plan, the Session fails as `plan_not_approved`.

Starting such a Session is refused with 409 while the pool has workers but none that advertises `answer` version 2.

### Session events (`orchestration.session_events`)

The control plane assigns a sequence number to every event in a Session, including human messages and status changes. Readers use that number as their cursor. Each entry also carries the Session ID, kind, time and body.

The worker numbers its own inputs separately, starting at 1. Send up to 64 events at a time with `sequence`, `kind`, `occurred_at` and a JSON object as `body`. The control plane ignores already committed inputs and rejects gaps atomically. A worker can retry an upload even if a person has steered the Session since its last request. To report `running`, send `status_changed` with that `status` in the body, and with the `question_id` when the harness has just been given an answer. The control plane validates the transition and records the canonical event. It ignores the report when the Session already runs or has asked another question since. Only a question makes a Session wait, so a worker cannot report `waiting`. Use `finish` for `succeeded` or `failed`.

| Kind | From | Body |
|---|---|---|
| `status_changed` | control plane | status, reason |
| `message` | harness | role (`assistant` or `user`), text |
| `tool_call` | harness | the call's ID, tool name, input |
| `tool_result` | harness | the call's ID, tool name, output, whether it failed |
| `plan_updated` | Ivaldi tool | the plan |
| `plan_proposed` | worker | the plan that a person has to approve, with its ID and when it must be approved by |
| `plan_approved` | person | the plan's `question_id`, and who approved it |
| `check` | Ivaldi tool | command, exit code, summary, and the acceptance criterion it is evidence for, if any |
| `commit` | worker | SHA, branch, message |
| `pull_request` | Ivaldi tool | URL, the Change recorded |
| `pull_request_changed` | control plane | URL, number, Source, the new status, and the Work Item's status after it |
| `question` | Ivaldi tool | what it asks a person: its ID, the text, the choices offered, and when it must be answered by |
| `steer` | person | the message, who sent it, the `question_id` it answers, if any, and the `comment_url` when it was written in a comment |
| `continued` | control plane | the later Session that works further on its pull request, and the pull request's URL |
| `usage` | harness | tokens in and out, tokens read from and written to the cache, cost, model |
| `setup` | worker | a command that prepares the sandbox (see [Preparing the sandbox](#preparing-the-sandbox)) |
| `error` | worker | what failed |

Session events are not domain events. They are the Session's own record, like a Deployment's reports, and are not written to the outbox. A Session's status changes are domain events (`orchestration.v1.session.*`).

Bodies are capped at 64 KB. In a larger body the longest text is cut, and the event says so. A `setup` event keeps the end of its output, at most 32 KB, rather than the start. What the bodies may contain, and so where they may be stored, is an open question for bring-your-own-compute (see [What leaves the data plane](#what-leaves-the-data-plane)).

### Agent configuration

`orchestration.agent_configs` gains how an Agent runs:

- `harness`: `opencode` first;
- `model`: a model name the harness accepts;
- `model_credential`: the name of a credential configured on the worker (see [Credentials and egress](#credentials-and-egress));
- `tools`: which of Ivaldi's MCP tools its Sessions may call: `get_work_item`, `update_plan`, `propose_criterion_met`, `open_pull_request`, and `ask_question`. A tool that is not listed is not offered, so an empty list allows none. External MCP servers may join it later;
- `max_turns` and `max_cost`: limits after which the worker stops the harness.

### Sandbox Profile (`orchestration.sandbox_profiles`, prefix `sbp`)

Belongs to a Project, which names one as its default with the setting `orchestration.default_sandbox_profile`. A Sandbox Profile holds:

- `base`: what the sandbox starts from, in the pool's provider's terms: an OCI image by digest for exe.dev, or an OCI image or a saved snapshot for boxd. It must contain the harness. Ivaldi publishes an OCI image with each supported harness (see [The sandbox image](#the-sandbox-image)).
- `resources`: CPU, memory, and disk.
- `setup`: commands run once after cloning, such as installing dependencies. They run in the directory that holds every checkout, so one starts with `cd acme/checkout`.
- `egress`: hosts the Session may reach beyond the model, Git, and Ivaldi, such as a package registry. An empty list reaches nothing else.
- `max_duration`: 4 hours by default, at most 24.

Changing a Sandbox Profile needs `sandbox_profile.manage` on the Project, which members do not hold. Widening `egress` is a policy decision ([ADR 0003](../adr/0003-identity-access-and-policy.md)), so it has a permission of its own rather than one every member needs, and an agent Session may not change Sandbox Profiles at all: `sandbox_profile.manage` joins `agentSessionAdministration`.

### Worker Pool (`runner.worker_pools`, prefix `wpl`)

Owned by the new `runner` package, which also owns the inbox ([ADR 0020](../adr/0020-runner-channel.md)) and will run [ADR 0008](../adr/0008-reaching-customer-systems.md)'s lookups. A Worker Pool belongs to an Organization and has a slug, a name, and a `sandbox_provider`, which tells Projects what its workers can run.

Workers enrol into a pool with a one-time token, the way runtime agents enrol into a Cluster ([workload enrolment](workload-enrolment.md)), as `worker` workload principals (`iam.ComponentWorker` already exists). Unlike a Cluster, a pool has many workers at once: enrolling one does not replace the others. Each worker reports in its heartbeat its version, the contracts it speaks, its sandbox provider, its free slots, and the names of its credentials.

A Project names its pool with the setting `orchestration.worker_pool`, which the Workspace and Organization can set for all their Projects. In the managed cloud without bring-your-own-compute, Ivaldi runs one pool per Organization.

### Default Agent

A Workspace can name a default Agent for all its Projects, and a Project its own, with the setting `orchestration.default_agent`. It is used when work starts and nobody picked an Agent, such as from a tagged comment. The start page also preselects it, unless the Work Item has an assigned Agent or was worked on before.

- **Choosing it** needs `session.manage` on the Workspace or Project, and the Agent must be active. It grants nothing, so an Agent without a role on the Project can be chosen but can't work there until it gets one.
- **Whether it can work** is checked whenever it is used: it must be active, hold a role on the Project, and have a model and a model credential. `sessions.Service.DefaultAgent` returns the Agent or the reason there is none, for callers inside the control plane. Ivaldi never falls back to another Agent.
- **Suspending it** is allowed. The Agent's page first lists the Projects that would lose their default (`GET /v1/agents/{id}/default-projects`), and their pages then warn until another is chosen.

## Running a Session

1. **A person starts it.** `POST /v1/work-items/{id}/sessions` names the Agent and may add instructions, the Sources, the base ref, and the mode. The person needs `session.create` on the Project. The Agent must be active and hold `work_item.read` on the Project, directly or through a Team. The base ref defaults to `HEAD` and the mode to `direct`.
2. **The control plane records it.** In one transaction it:
   - creates the Session as `queued`;
   - creates the `agent_session` principal, with the person as delegator, the Agent, the Project as its scope, and an expiry of the Sandbox Profile's maximum duration plus the waiting timeout;
   - moves the Work Item forward;
   - writes a `work_available` message to the inbox of each eligible worker in the pool.

   A worker is eligible when it is active in the selected pool, has sent a heartbeat within three intervals, advertises [`work_available` v1](../../schemas/work-available.v1.json) and has capacity. The same worker must support the Session mode and report a compatible harness, provider and credential in `model_routes`. Workers that omit routes can only run OpenCode. A route with an owner requires a personal Session with the same delegator. Shared routes only take Sessions without personal billing. An explicit `free_slots: 0` marks it busy. Workers that omit this field remain eligible. If no worker qualifies, the start returns 409 and the whole transaction rolls back.
3. **A worker claims it.** `POST /v1/worker/sessions/claim` takes the oldest compatible queued Session in the worker's pool, locking it with `FOR UPDATE SKIP LOCKED`, and moves it to `provisioning` with a lease. The response is the Session's specification:
   - the Work Item's title, description, and acceptance criteria;
   - the Agent's name and system prompt, and the person's instructions;
   - the harness, model, tools, and Sandbox Profile;
   - the Sources with their clone paths, the base ref, and the branch.

   It holds no credentials. Other workers' claims find nothing and go back to waiting.

   A `work_available` message only tells the worker to look. The worker claims while it has a free slot (`worker.max_sessions`), and looks again when a Session ends and every minute, so a Session that was queued while the worker was full is not forgotten. A steer or a stop can reach the inbox before the answer to the claim does. The worker handles neither while a claim is being answered.
4. **The worker asks for its credentials.** `POST /v1/worker/sessions/{id}/credentials` returns the Session's Ivaldi access token, 15 minutes, and a Git token for its Sources: for GitHub, an installation token limited to those repositories with `contents: write` and `pull_requests: read`, for at most an hour. The worker refreshes both on the same path while the Session runs. Each issuance is audited on the Session ([ADR 0004](../adr/0004-credentials-and-keys.md)). The worker keeps them in memory only.
5. **The worker provisions the sandbox.** It creates the sandbox from the Sandbox Profile with an SSH key it generated for this sandbox alone, connects over SSH, and opens the reverse tunnel to its egress proxy. It clones each Source through the tunnel, creates the branch, and runs the setup commands. Their output goes up as events (see [Preparing the sandbox](#preparing-the-sandbox)).
6. **The worker starts the harness.** It gives the harness its configuration, pointing the model, Git, and Ivaldi's MCP server at the tunnel, and starts the harness's server. It sends the first prompt: the system prompt, the Work Item, and the instructions. The Session moves to `running`. In `plan_first` mode it first [has its plan approved](#approving-a-plan).
7. **While it runs:**
   - the worker turns the harness's output into Session events and uploads them in batches, `POST /v1/worker/sessions/{id}/events`, every 500 ms or 64 events;
   - it renews its lease in the same request;
   - the people watching read the events live, `GET /v1/sessions/{id}/events?stream=true`, as server-sent events from the control plane;
   - a person's `POST /v1/sessions/{id}/messages` writes a `steer` event and a `steer` message to the worker's inbox in one transaction, and the worker passes it to the harness;
   - `POST /v1/sessions/{id}/stop` does the same with `stop`.
8. **It opens a pull request.** The harness calls the `open_pull_request` tool. The branch is always the Session's own, which it has pushed through the worker's proxy. The pull request goes to the Session's base ref when that is a branch, and to the default branch otherwise. The control plane opens it through the Source's Connection. Then, in one transaction, it records a Change for the commits that the branch adds, with the Session, the Work Item, and the pull request as its `external_ref` ([#49](https://github.com/ivaldibuild/ivaldi/issues/49)), and moves the Work Item to `in_review`. A commit belongs to at most one Change, so commits that CI already recorded are left out. The Session continues if the harness has more to do. If it pushes more commits, it calls the tool again: the open pull request is returned, and a further Change records the new commits.
9. **It ends.**
   - The worker decides the harness is done: a turn ended with nothing left to do, a person stopped it, or a limit was reached.
   - The worker pushes the commits that the harness did not.
   - The worker reports the result: `POST /v1/worker/sessions/{id}/finish` with the status and a summary.
   - The control plane ends the Session and revokes its principal.
   - The worker destroys the sandbox.

   If the worker is gone, the lease expires and the control plane fails the Session as `runner_lost`. Another worker in the pool deletes the sandbox when it next reaps, asking the control plane which of its tagged sandboxes' Sessions have ended (`POST /v1/worker/sessions/status`), and boxd's delete-after timer deletes it anyway.

## Sandboxes

A sandbox provider creates and deletes machines. Everything else the worker does over SSH, the same way for every provider:

```go
// Provider creates and deletes sandboxes; one per Session.
type Provider interface {
	// Create starts a sandbox that accepts the given public key, tagged with
	// the Session's ID, and returns how to reach it.
	Create(ctx context.Context, spec Spec, key ssh.PublicKey) (Endpoint, error)
	Delete(ctx context.Context, id string) error
	// List returns the sandboxes carrying Ivaldi's tag, for the reaper.
	List(ctx context.Context) ([]Instance, error)
}

// Endpoint is where the worker connects: host, port, user, and the host key
// to pin when the provider gives one.
type Endpoint struct { /* … */ }
```

The worker's SSH layer, built on `golang.org/x/crypto/ssh`, gives the harness adapter one `Sandbox`:

```go
type Sandbox interface {
	// Exec runs a command to completion and returns its output.
	Exec(ctx context.Context, cmd Command) (Result, error)
	// Start runs a command in the background, detached from the SSH
	// connection, with its output in a log file in the sandbox.
	Start(ctx context.Context, cmd Command) (ProcessID, error)
	// Follow streams a background process's log from an offset.
	Follow(ctx context.Context, id ProcessID, offset int64) (io.ReadCloser, error)
	// Dial opens a connection to a port inside the sandbox (ssh -L).
	Dial(ctx context.Context, port int) (net.Conn, error)
	WriteFile(ctx context.Context, path string, data []byte) error
	ReadFile(ctx context.Context, path string) ([]byte, error)
}
```

- **One SSH key per sandbox.** The worker generates an Ed25519 key pair when it creates the sandbox, gives the provider only the public key, and forgets the private key when the Session ends. It pins the host key the provider returns, or the provider's SSH proxy key where it has one.
- **The reverse tunnel.** Every connection opens a remote forward (`ssh -R`): a port on the sandbox's loopback interface that leads back through the connection to the worker's egress proxy. The traffic is inside SSH, so the plain HTTP it carries is encrypted on the way, and the proxy needs no address anyone else can reach.
- **Connections drop, so nothing depends on one.** The harness runs in the background, detached from the connection. When a connection drops, the worker connects again, reopens the tunnel, and picks up the harness's events from where it was (see [Harness adapters](#harness-adapters)). While the tunnel is down, the sandbox's requests to the model and Git fail, and the harness retries them.
- **The worker reaps what it created.** Every sandbox is tagged with its Session's ID. At start and every few minutes, the worker lists its provider's tagged sandboxes, asks the control plane about their Sessions, and deletes the sandboxes of those that have ended. It leaves alone the sandboxes of Sessions that it runs itself, which it deletes after saving their work, and of Sessions that the control plane does not know in its pool, since pools and Ivaldi installations can share a provider account. A worker that died without deleting its sandboxes is cleaned up by the next one in the pool, once the lease has expired and the Session has failed as `runner_lost`.

### Worker SSH transport

The [sandbox package](../../apps/control-plane/internal/worker/sandbox) implements the worker side. `Run.ExecuteInSandbox` gives the harness a Session-scoped `Sandbox`. The worker supplies an HTTP handler for that Session. SSH allocates a loopback port inside the guest on first connection. `ProxyAddr()` returns that address. The worker requests the same port on every reconnect and serves the handler directly over SSH. That handler is the egress proxy ([Credentials and egress](#credentials-and-egress)), which the [proxy package](../../apps/control-plane/internal/worker/proxy) builds for each Session.

Providers must return the host key through a trusted control channel. The worker rejects a missing or changed pin. It retries connection failures for up to ten minutes by default. An initial failure reports `sandbox_failed`. Exhausting the reconnect window reports `sandbox_lost`. Closing the Session discards its in-memory Ed25519 key and deletes the machine.

Commands take an argument vector and an optional working directory. Invoke `sh -c` explicitly for shell syntax. Background commands require `nohup`, `setsid` and `tail -c` in the guest. `Follow` reads their combined stdout and stderr from a zero-based byte offset. On reconnect it resumes at the first unread byte. The worker never replays `Exec` or `Start`, since the command might already have run.

For tests, run `go test -race -count=1 -tags local ./apps/control-plane/internal/worker/...` with Docker available. The `local` build tag enables a disposable OpenSSH container that publishes SSH only on host loopback. An `ivaldi` built with that tag runs Sessions in such containers when no other provider is set up, from the Sandbox Profile's `base` image; the end-to-end test uses it. It shares the host kernel and is for trusted test commands only. Production providers must meet the requirements below.

### Preparing the sandbox

Before it starts the harness, the worker prepares the sandbox. The Session stays `provisioning` meanwhile. The image needs `git`.

1. **Clone.** Each Source is cloned from `http://127.0.0.1:<port>/git/<source>/` into its path, such as `acme/checkout`, under `~/work`. The remote keeps that address, so the harness's own fetches and pushes go through the proxy too. The clone is partial (`--filter=blob:none`): it has every commit, and Git fetches the contents of older files through the proxy when something reads them.
2. **Check out.** The base ref is looked up in each Source as a remote branch, then a tag, then anything else that names a commit. The Session's branch starts there. A Source without the base ref starts from its default branch, and its event says `base_ref_missing`. When no Source has it, the Session fails as `clone_failed`.
3. **Set up.** The Sandbox Profile's `setup` commands run in order in `~/work`, each in its own `sh`, with `HTTPS_PROXY` pointing at the tunnel. The first that fails ends the Session as `setup_failed`.

Commits are authored by the Agent: its name, and `<Agent ID>@noreply.ivaldi.build`. The branch names the Session.

Each command sends a `setup` event when it starts and another when it ends. Both have `step` (`clone`, `checkout`, or `setup`), `command`, and the `source` for the first two. A `checkout` also has `base_ref` and `commit`. The second adds `exit_code` and the end of the `output`, masked, with `truncated` when some was cut. When the Sources cannot be checked out for a reason that no command reports, one event says why in `error`.

These commands run detached from the SSH connection, so a dropped connection does not end them. Stopping the Session, or reaching `max_duration`, deletes the machine and them with it. The heartbeat's `active_session_ids` renews the lease while they are quiet, and the worker renews the Session's credentials from the moment it first gets them.

Git LFS and submodules are not supported: the proxy's Git path refuses the one and cannot reach the other.

### The sandbox image

`ghcr.io/ivaldibuild/ivaldi-sandbox-opencode` is what a sandbox starts from when its harness is OpenCode ([Dockerfile](../../deploy/sandbox/opencode/Dockerfile)). It is Ubuntu with Git, a C toolchain, common command-line tools, and the one OpenCode version that the worker accepts.

- **The worker signs in as `sandbox`,** which has no password and no `sudo`. The image names that user in the label that exe.dev reads. It has an SSH server for providers that do not bring their own, and no host keys, so two sandboxes never share one.
- **It has no language toolchains.** A project adds its own in an image built from this one, or in its Sandbox Profile's `setup` commands.
- **It follows OpenCode's version, not a component's release.** CI runs the worker's tests in the image, OpenCode included, and publishes that same image from `main`, as `sha-<commit>` and as the OpenCode version. The version tag moves when the image is rebuilt with newer packages, so a Sandbox Profile names it by digest.
- **It starts systemd.** A VM needs a first process that keeps running (see [The boxd provider](#the-boxd-provider)). The distribution's own SSH server is masked, so only the provider's runs. Systemd does not put `/tmp` in memory, though boxd does.
- **It is built for `linux/amd64` only.**

exe.dev boots it and signs in as `sandbox`. boxd boots it too, and the provider starts `sshd` there (see [The boxd provider](#the-boxd-provider)).

### Production providers

Every provider must:

- **Run each sandbox as its own VM**, with its own kernel. Containers that share a kernel are not enough: the harness runs code from the repository and from the model.
- **Accept SSH with a key given at creation, including reverse port forwarding.**
- **Block outbound traffic, while still accepting the worker's SSH.** The sandbox then reaches only what the tunnel leads to. A pool whose provider account cannot block outbound traffic still runs Sessions, with the gap reported (see [Credentials and egress](#credentials-and-egress)).
- **Mount no credentials.** No cloud identity, and no metadata endpoint that hands out credentials, can be reachable.

### The first providers: boxd and exe.dev

| | boxd | exe.dev |
|---|---|---|
| Creating and deleting | gRPC API with a published proto | `POST https://exe.dev/exec` with the CLI's command as its body (`new`, `ls --json`, `rm`) |
| Its API token | An API key | An `exe1.…` token limited to the commands the worker needs, including `ssh-key add` and `ssh-key remove`, with an expiry |
| SSH | Our own `sshd`, started over boxd's exec API with a host key made in the sandbox, and reached through a raw TCP port forward. boxd's own SSH is turned off, because it takes only account-wide keys | Through exe.dev's SSH proxy, as `vm+<name>@vm.exe.xyz`, with a key added for that VM only. The proxy's host key is pinned by the fingerprint exe.dev [publishes](https://exe.dev/docs/faq/host-key) |
| What a sandbox starts from | An OCI image, or a snapshot | An OCI image (`new --image`) |
| Blocking outbound traffic | The allow-list `none`, on every plan. **Verified** that the port forward and the tunnel keep working under it | `--egress=integrations` blocks the internet. **Verified** that SSH and the tunnel keep working under it. The account's integrations and exe.dev's email sender stay reachable until each is turned off (see [What the test found](#what-the-test-found)) |
| Ending a sandbox | A delete-after timer, set to the Session's maximum duration plus a margin; the worker deletes it at the end | Nothing found deletes it but `rm`, so the reaper matters most here. The VM's SSH key has to be removed as well |
| Notes | Machines are created `isolated`, with a label naming the Session. The allow-list cannot yet be set in the same call as a custom image | exe.dev's documentation says creating a VM can take up to nine minutes, which the Session shows as `provisioning`. In the test it took seconds |

A self-hosted operator chooses one per Worker Pool and gives its workers the provider's API token as a named credential. Their network must allow the worker outbound connections to boxd's API and its forwarded TCP ports, or SSH to `vm.exe.xyz`.

#### What the test found

boxd, boat, and exe.dev were tested on 2026-12-24 ([#159](https://github.com/ivaldibuild/ivaldi/issues/159)) with [`check-sandbox-tunnel.sh`](../../scripts/check-sandbox-tunnel.sh), run from a laptop.

| | boxd, allow-list `none` | exe.dev, `--egress=integrations` | boat, outbound open |
|---|---|---|---|
| SSH with the sandbox's own key and a pinned host key | Pass | Pass | Pass |
| Reverse tunnel, and a fetch through it | Pass | Pass | Pass |
| Drop the connection and reopen the tunnel on the same port | Pass, 1 s | Pass, 0 to 1 s | Pass, 6 s |
| Direct HTTPS, TCP, and DNS to the internet fail | Pass | Pass | Not testable: `outbound: deny` was refused with `plan_required` |
| The metadata address `169.254.169.254` does not answer | Pass | **Fail**: it leads to the account's integrations and exe.dev's email sender | Pass |
| Time to create a machine | 0.6 s with boxd's image; 22 s and 37 s with Ivaldi's | 1.3 s with exe.dev's image; 11.2 s with Ivaldi's | About 2 s |

boxd ran in its Frankfurt region, through its Python SDK 0.3.11, with both its default image and `ivaldi-sandbox-opencode:2.6.7`. Its New York region was not tested. The delete-after timer, filtering by label, and turning off its own SSH all work.

The boxd provider has to handle (see [how it does](#the-boxd-provider)):

- **A possible open window with a custom image.** `none` applies from the first boot only through a machine spec, and a spec cannot be combined with an image. The test set the allow-list just after the create call returned, before the machine reported ready, and did not show whether anything could get out before that. boxd's documentation says a snapshot of a machine made with the spec keeps the block, so starting from a snapshot should close the window. That is not tested.
- **`sshd` ending with the exec call.** On Ivaldi's image, whatever an exec starts ends when the call does. The test kept `sshd` in an exec that stayed open. Giving it as the machine's start command had no effect, for a reason not found. A worker that restarts or loses that call would lose `sshd` too, so the provider needs a better way.
- **A locked account.** `sshd` with `UsePAM no` refuses the `sandbox` user, whose account is locked. `usermod -p '*' sandbox` allows key sign-in and still no password.

exe.dev ran in its London region, with its default image and with `ivaldi-sandbox-opencode:2.6.7`, twice each. On the default image, a probe started about a second after boot found the internet already blocked. On Ivaldi's image, the internet was already blocked at the first check over SSH, 1.15 s after boot. Switching the VM to open egress made every blocked check fail, and switching it back blocked them again.

The exe.dev provider has to handle (see [how it does](#the-exedev-provider)):

- **Integrations that stay reachable.** `--egress=integrations` leaves the exe.dev account's integrations open to anything in the VM, without a credential. `reflection` returns the account owner's email address and the VM's tags, `llm` is a model gateway, and `notify` and `bug` were attached too. With `llm`, `notify`, and `bug` detached from the account, a new VM was refused all three. `reflection` stayed: the writes tried on it were answered with 200 but changed nothing, so no way to send data out through it was found. exe.dev's help lists `integrations edit reflection --fields=none` to hide the email address, which was not run. An operator should use an exe.dev account only for Ivaldi, with every integration but `reflection` detached.
- **An email sender that is not an integration.** `POST http://169.254.169.254/gateway/email/send` answers a blocked VM without a credential, and detaching integrations does not turn it off. exe.dev's documentation says it accepts attachments, and by default writes only to the owner, their team, people the VM is shared with, and people who emailed the VM. `share receive-email <vm> --reply-policy=none` turns it off: the one email tried after that, to the owner, was refused with 403 and an error naming the policy. The same email was not tried under the default policy. No way for the VM to change the policy back was found. The policy can be set only once the VM exists, about 0.25 s after `new` returned in the test, so the provider sets it and reads it back before it puts anything on the VM. The worker's token needs `share receive-email` as well.
- **A shared DNS cache.** A blocked VM can still look up names under `int.exe.xyz`, and two VMs can share a cache. In one of three tries, one VM could tell from a name's remaining cache time that the other had looked it up. That is a slow way to pass data between exe.dev VMs. Whether it works between accounts was not tested.
- **SSH keys that outlive their VM.** Deleting a VM leaves its key on the account, so the provider and the reaper remove both. A key also takes on the expiry of the API token that added it, so a Session must not outlast the worker's token.
- **Finding its VMs.** `new --tag` works, but `ls` has no filter by tag. `ls` shows tags with `--group=tag`, and accepts a name pattern.

A key added for one VM was refused by another VM and by exe.dev's own commands. Tokens are held to their list of commands. A token limited to the tag `ivaldi` ran every command the provider needs.

boat is not one of the first providers because blocking outbound traffic there needs its $500/month plan. Its SSH and tunnel work. The VM's own address was a private one, so the worker would connect to the `sshEndpoint` that boat returns. Its auto-stop keeps the disk rather than deleting the sandbox, so the reaper would still have to delete it.

#### The exe.dev provider

`sandbox/exedev` runs exe.dev's commands through its HTTPS API. For each Session it:

1. creates a VM with `--egress=integrations`, named after the Session, tagged `ivaldi`, and with the Session's ID in its comment;
2. turns off the VM's email and reads the setting back;
3. asks `reflection`, from inside the VM, what is attached, and refuses anything but `reflection` itself;
4. adds the Session's SSH key for that VM only;
5. checks the SSH proxy's host key against the fingerprints exe.dev publishes. The proxy also offers host certificates, whose fingerprints are not published, so the worker asks for the plain key.

If any step fails, it deletes the VM and its key. The reaper finds VMs by tag and comment, and leaves every other VM alone. The shared DNS cache remains.

A pool on exe.dev reports `open` until the control socket in each VM, `/exe.dev/run/guestd.sock`, is known to be no way out.

#### The boxd provider

`internal/worker/sandbox/boxd` was built after that test ([#174](https://github.com/ivaldibuild/ivaldi/issues/174)). It settles what the test left open:

- **A snapshot starts with the internet blocked.** The provider sends the allow-list `none` in the machine spec of the call that starts it. A snapshot keeps the processes of the machine it was made from, so a probe that was reaching the internet when the snapshot was made carried on in each machine started from it. In 14 starts it never reached the internet again, trying four to eight times a second. A shorter opening would not have been seen.
- **An image starts with the internet open for a moment.** boxd refuses a spec together with an image, so the provider sets the allow-list right after the create call returns. The Session's work, key, and tokens reach the machine only later, once the worker has read back that the allow-list is `none`. A Sandbox Profile that must have no such moment uses a snapshot.
- **`sshd` needs an image that starts something lasting.** boxd runs the image's `CMD` as the machine's first process. Ivaldi's image used to start a shell, which ended, and boxd then gave each exec a process namespace of its own that ended with it. With systemd as the `CMD`, `sshd` and what a Session starts outlive the exec. The provider checks that `sshd` still runs after the exec returned, and refuses the machine if not. In a test, one SSH connection carried a command for ten minutes, and after each of two cuts the tunnel was back within half a second with the Session's process still running.
- **It deletes what it cannot vouch for.** After a start it reads the machine back. If the allow-list is not exactly `none`, the machine is not isolated, boxd's own SSH is on, or the machine is smaller than the Sandbox Profile asks for, it deletes the machine and the Session fails.
- **boxd's own services in the machine.** Under systemd, boxd runs its coding agent API as root. The `sandbox` user is refused its socket and `/dev/vsock`, and boxd's token service on the gateway does not answer. That user is also refused boxd's exec port, by the next point.
- **boxd's exec port is closed to the Session.** boxd confirmed on 2026-12-29 that port 57073 in a machine runs commands as root for any local caller, and that it will block them. No other machine can reach the port, and boxd is the only one that does from outside. Until boxd's fix, and beside it afterwards, `sshd.sh` adds an `nftables` rule that lets only root connect, then checks as `sandbox` that it holds, before it starts `sshd`. It reads the port from the kernel's command line. A Session with root could remove the rule, so a machine where `sandbox` has passwordless `sudo` is refused, as is one without `nft`. A reboot loses the rule, but the Session's `sshd` and processes with it.
- **boxd's identity token gives a Session nothing.** boxd puts `BOXD_IDENTITY` in the environment of root's commands. boxd says it names the user and the machine, never expires, and is accepted only by the API on that machine's own gateway, which an isolated machine cannot reach. `sshd.sh` removes it before it starts anything.

### Other providers

Evaluated before the first providers were chosen, except boxd, which was added afterwards and then replaced boat. The comparison stays as the basis for adding providers later.

Evaluated on 2026-12-20 from each provider's own documentation and pricing. This market changes monthly, so check again before building one. The table holds against the requirements above.

| Provider | Isolation | Driving it from Go | Egress control | Longest run | Own account or self-hosted | Status | 2 vCPU / 4 GB, 1 h |
|---|---|---|---|---|---|---|---|
| **E2B** | Firecracker microVM | REST and Connect RPC, no Go SDK; stdin supported | Deny all, allow by domain or CIDR, and a host-side SOCKS5 proxy of your own | 24 h (Pro) | BYOC on AWS, GCP, Azure (Enterprise); self-hosted under Apache-2.0 | GA, SOC 2 Type II | ≈ $0.17 |
| **Daytona** | Containers by default; a VM class with its own kernel | Official Go SDK; stdin supported | Domain and CIDR allow-lists, block all, upstream proxy through `HTTP_PROXY`; per-sandbox rules from Tier 3 | No maximum found | Your own runners under Daytona's control plane; the open-source repository was archived in June 2026 | GA, SOC 2 Type II | ≈ $0.17 |
| **AWS Bedrock AgentCore Runtime** | microVM per session | AWS Go SDK; streamed commands up to 1 h each, an interactive shell | Your VPC's routing and security groups, including no internet | 8 h (microVM) | Runs in the customer's AWS account and VPC; AWS only | GA since October 2025 | ≈ $0.14–0.38, CPU billed only when busy |
| **DigitalOcean Harness Runtime** | Firecracker microVM | HTTP API and `godo`; stdin with streamed exec only up to 900 s | Hostname allow-list, deny all, or egress through your VPC | Up to 24 h, or no cap | Hosted only, one region | Public preview | ≤ $0.13 |
| **Cloudflare Sandboxes** | microVM | Only from a Cloudflare Worker, in TypeScript; needs a Worker of ours in front | Strongest: no internet, plus handlers outside the sandbox that allow-list and add credentials | Up to 6 h idle; no running time guaranteed | Hosted only | GA (April 2026) | ≈ $0.07–0.18 plus $5/month |
| **Railway Sandboxes** | VM (hypervisor not named) | HTTP API with durable exec sessions and stdin; no Go SDK | **None**: outbound internet is always on | Up to 7 days per command | Hosted only, four regions | GA (September 2026), SOC 2 Type II | ≈ $0.22 at full use |
| **boat** | VM with its own kernel | REST with OpenAPI; stdin not documented | Host-enforced allow-list, only on the $500/month plan | No cap when detached | Hosted only, EU only | SOC 2 in progress | ≈ $0.02 plus starts and $20/month |
| **exe.dev** | KVM VM | SSH, and an HTTPS exec that stops when the client disconnects; no stdin over HTTPS | Internet on or off; no allow-list | Persistent | BYOC on Enterprise | SOC 2 not found | ≈ $0.11 plus subscription |
| **boxd** | KVM microVM | gRPC with a published proto and server reflection, no Go SDK; exec and file transfer over the API | Host-enforced allow-list by host, wildcard, or CIDR, or `none`, on every plan and from the first boot; DNS follows it | No cap; a delete-after timer that boxd enforces | Hosted in Frankfurt and New York; BYOC on its Scale plan; self-hosted on AWS, GCP, or any KVM host, free up to 16 vCPUs | DPA; SOC 2 Type II and ISO 27001 in progress | ≈ €0.13 at full use, billed on active vCPU and memory |

- **E2B** meets every requirement and is the only one a customer can run in their own cloud or self-host. It is the likeliest next provider.
- **AgentCore Runtime** fits AWS customers under bring-your-own-compute: Sessions run in their own account and VPC.
- **Daytona** has an official Go SDK, but must use its VM class to meet the isolation requirement.
- **DigitalOcean** is in public preview, in one region.
- **Cloudflare** is driven only from inside a Cloudflare Worker and does not promise how long a sandbox runs.
- **Railway** cannot block outbound traffic.
- **boxd** meets the SSH and egress requirements in testing, apart from a possible open window with a custom image, and unlike boat it blocks outbound traffic on every plan. Its own SSH proxy accepts only keys linked to the boxd account, not to one machine, and does not document remote forwarding. A boxd provider would therefore turn boxd's SSH off and run its own `sshd` in the sandbox, set up over boxd's exec API and reached through a raw TCP port forward. That keeps one key per sandbox, a host key the worker generates and pins, and `-R`. It would create each machine `isolated`, which leaves out boxd's in-machine CLI, metadata endpoint, credential helpers, and agent logins, with the allow-list `none` in its machine spec, a label naming the Session, and a delete-after timer. boxd's operators keep support access to isolated machines. A raw port forward still accepts connections under `none` (see [What the test found](#what-the-test-found)). Its self-hosted edition is a second way, beside E2B, for an operator to run sandboxes in their own cloud.

Sources: [E2B security](https://docs.e2b.dev/faq/security-and-compliance), [E2B internet access](https://docs.e2b.dev/network/internet-access), [E2B BYOC](https://docs.e2b.dev/byoc), [Daytona network limits](https://www.daytona.io/docs/en/network-limits), [Daytona isolation](https://www.daytona.io/docs/en/isolation), [AgentCore commands](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/runtime-execute-command.html), [AgentCore limits](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/bedrock-agentcore-limits.html), [AgentCore VPC](https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/agentcore-vpc.html), [DigitalOcean Harness Runtime egress](https://docs.digitalocean.com/products/managed-agents/agent-harness-runtime/concepts/egress/), [Cloudflare outbound traffic](https://developers.cloudflare.com/containers/configuration/outbound-traffic/), [Cloudflare sandbox lifetime](https://developers.cloudflare.com/sandbox/concepts/lifetime/), [Railway Sandboxes HTTP API](https://docs.railway.com/sandboxes/http-api), [boat outbound network policy](https://docs.boat.dev/network-policy/outbound), [boat SSH access](https://docs.boat.dev/ssh-access), [exe.dev internet access](https://exe.dev/docs/internet-access), [exe.dev SSH destinations](https://exe.dev/docs/faq/ssh-destination), [exe.dev HTTPS API](https://exe.dev/docs/https-api), [exe.dev host keys](https://exe.dev/docs/faq/host-key), [boxd sandboxes](https://docs.boxd.sh/use-cases/sandboxes), [boxd egress allow-list](https://docs.boxd.sh/guides/egress-allowlist), [boxd port forwarding](https://docs.boxd.sh/guides/port-forwarding), [boxd CLI and SSH](https://docs.boxd.sh/cli/commands), [boxd gRPC API](https://docs.boxd.sh/reference/grpc-api), [boxd pricing](https://boxd.sh/pricing/), [boxd self-hosting](https://boxd.sh/self-hosting/), [OpenCode server](https://opencode.ai/docs/cli/web/), [OpenCode API](https://opencode.ai/docs/build/api/).

### Later: the Kubernetes provider

For operators who want sandboxes on their own cluster. The worker creates one Pod per Session, in a namespace of its own, using the Kubernetes API's exec and port forwarding rather than SSH, and a NetworkPolicy that allows egress only to the worker's proxy. Pods run under gVisor or Kata through `runtimeClassName`. EKS has neither built in, so the worker's chart would install gVisor on a labelled node pool, and the worker would check its own isolation with a probe Pod and report the result in its heartbeat.

## Harness adapters

The worker drives a harness through an interface, in [`harness.go`](../../apps/control-plane/internal/worker/harness.go):

```go
// Harness starts one coding tool in a sandbox and turns its output into
// Session events. It translates and decides nothing: limits are the worker's.
type Harness interface {
	Start(ctx context.Context, in Input) (Running, error)
}

type Running interface {
	Events() <-chan Event // message, tool_call, tool_result, usage, error
	Steer(ctx context.Context, text string) error
	AllowChanges(ctx context.Context) error // a person approved the plan
	Interrupt(ctx context.Context) error // stop the current turn, keep the conversation
	Wait(ctx context.Context) (Result, error)
}
```

`Wait` returns when the harness has nothing left to do. If a steer arrived meanwhile, the worker passes it on and waits again.

### OpenCode first

OpenCode runs as a server inside the sandbox, and the worker uses its HTTP API through `Sandbox.Dial`. The adapter is [`worker/opencode`](../../apps/control-plane/internal/worker/opencode):

1. **Configure.** The configuration is passed in `OPENCODE_CONFIG_CONTENT`, because a repository's own `opencode.json` wins over a file in the home directory but not over that variable. The repository's `AGENTS.md` still applies. It sets:
   - the model provider's `settings.baseURL` at the tunnel's `/model/v1`. The Agent's model is written `provider/model`. Anthropic and OpenAI use their own APIs, and any other provider is called through the API that is compatible with OpenAI's;
   - Ivaldi's MCP server as a `remote` server at the tunnel's `/ivaldi/mcp` path, with `oauth: false` and no headers, because the proxy adds the token, and `codemode: false`. OpenCode's v2 API reaches MCP servers through its Code Mode by default, so without it Ivaldi's tools would not be offered to the model as tools;
   - `permissions` allowing every action, because the sandbox and the proxy are the boundary, and Ivaldi's tools are authorized on each call. Three tools are denied, which also hides them from the model: `subagent`, because a subagent in the background outlives its parent's turn and its cost is missing from the parent's; `question`, because what it asks reaches nobody, so an Agent asks with Ivaldi's `ask_question` instead; and `websearch`, because it sends queries to a third party the Sandbox Profile did not name.
2. **Start.** It runs `opencode serve --port 0` in the background, on localhost, with `OPENCODE_PASSWORD` set to a random password it keeps. It reads the port that OpenCode chose from its log. With one Source, OpenCode opens in its checkout. With several, it opens in the directory above them.
3. **Run.** It creates a session, `POST /api/session`, and sends the first prompt, `POST /api/session/{id}/prompt`. Both take IDs the caller chooses and return what already exists for an ID they have seen, so a retry creates nothing twice.
4. **Follow.** Every second it reads the session's newest messages, `GET /api/session/{id}/message`, and turns what is new and final in them into Session events: `message`, `tool_call`, `tool_result`, and `usage`, which has the tokens and cost of one call to the model.
5. **Steer and interrupt.** A person's steer is another prompt, which OpenCode queues until the running turn's next step. Stopping a turn is `POST /api/session/{id}/interrupt`.
6. **End.** An `idle` message ends each turn and says how it went. The harness is done when the turn succeeded, no prompt is queued, and no command still runs in the background. OpenCode starts another turn by itself when such a command ends, so the adapter waits up to 10 minutes for it. A command that still runs then, such as a development server, ends with the Session, and an `error` event says so. The Session succeeds. If the turn or the `opencode serve` process fails, or the model has not answered for 10 minutes, the Session fails as `harness_failed`.

Four things in OpenCode shape the adapter:

- **Its event stream keeps nothing.** Events sent while the worker is disconnected, or while it reads too slowly, are lost, and the worker would have to read the messages to recover them. So it reads only the messages, and one path serves both cases. Messages and their parts have IDs, so an event is never uploaded twice. People see a message when it is finished, not while it is written.
- **Its API is marked experimental, and v2 renamed its fields and paths.** The adapter accepts one OpenCode version, which it checks with `GET /api/info`. It is `Version` in the adapter, which the sandbox image pins too, and CI runs the adapter's tests against that release with a fake model.
- **It can ask the person itself**, when an action needs permission or the model asks a question. The configuration prevents both. If one happens anyway, the Session fails rather than wait for an answer nobody can give.
- **It knows prices only for the models in its catalog.** Any other costs nothing in its reports, so a Session whose Agent has a `max_cost` and such a model fails at the start.

### Claude Code

The [adapter](../../apps/control-plane/internal/worker/claudecode) checks the pinned CLI version and starts one detached process. API keys and Bedrock use bare mode. [Personal Claude subscriptions](../adr/0022-personal-claude-subscriptions.md) use restricted mode, which preserves OAuth and the explicitly configured MCP server. It disables project settings, slash commands and session persistence, and configures only the worker's MCP endpoint. Bare mode skips automatic instruction loading, so the prompt asks Claude to read CLAUDE.md and AGENTS.md in each checkout before starting. The worker sets the model endpoint to its proxy and supplies [the credential](../self-hosting/workers.md#claude-code) there.

The worker appends stream-json messages to a file that feeds stdin and follows stdout by byte offset. It processes tool requests during a turn, holds back permission for changes during planning, and sends queued steering messages together after the current turn. An interrupt uses the control channel. Each completed model call contributes usage once. The result reports cost for the conversation so far, so only the increase is recorded. The CLI checks `--max-budget-usd` between calls. Its `error_max_budget_usd` result ends the Session as `limit_reached`.

See [ADR 0021](../adr/0021-claude-code.md) for dispatch and authentication.

### For every harness

- **Adapters translate, they do not decide.** An adapter maps the harness's output to Session events and passes steering in. It never decides whether a tool call is allowed. That is the sandbox's, the proxy's, and the authorizer's job.
- **Limits are the worker's.** The worker counts turns and tokens from the events, and interrupts and stops the harness at the Agent's `max_turns` and `max_cost`. It does not trust the harness to stop itself. A harness that reaches a limit with its last call has finished, so its Session succeeds, unless a steer gives it more to do.
  - The cost is what the harness reports. A limit is checked after each call to the model, so a Session can go over it by one call. Code in the sandbox can also call the model through the proxy directly, which the harness does not see. Counting in the proxy would close that gap.

## Credentials and egress

The worker runs an egress proxy for its sandboxes. Each sandbox reaches it through its reverse tunnel, at `127.0.0.1:<port>` on the sandbox's loopback interface. The proxy opens no port of its own: each connection the sandbox makes arrives at the worker as a channel on that sandbox's SSH connection, and the worker serves it there. Nothing else can reach the proxy, and it knows which Session every request belongs to without a token.

| Destination | How the sandbox reaches it | What the proxy adds |
|---|---|---|
| Model API | The harness's base URL is `http://127.0.0.1:<port>/model/` | The model credential named in the Agent's configuration |
| Git | Remotes are `http://127.0.0.1:<port>/git/<source>/` | The Session's Git token. It refuses pushes to any ref outside `ivaldi/<session ID>/…` by reading the receive-pack commands before passing them on |
| Ivaldi MCP | The MCP configuration points at `http://127.0.0.1:<port>/ivaldi/mcp` | The Session's Ivaldi access token |
| The Sandbox Profile's `egress` hosts | `HTTPS_PROXY=http://127.0.0.1:<port>`, with `CONNECT` | Nothing. It refuses hosts not on the list |

The proxy does not intercept TLS. Each credentialed destination has its own path on the proxy, which talks HTTPS onward, so the sandbox needs no extra certificate authority, and the proxy never sees the content of the Sandbox Profile's other hosts.

Rules the proxy applies:

- **Git.** Only fetches and pushes pass, and only for the Session's Sources. One ref outside the Session's branches refuses the whole push, and Git shows the reason. A refused push over 256 MiB, or that takes longer than a minute to send, has its connection closed instead. A push the proxy cannot read in full, such as a signed or compressed one, is refused.
- **Egress hosts.** A host matches exactly, without its subdomains, on port 443. It must be a full name: the worker's DNS search domains are not applied. A host whose address is loopback or link-local is refused, so an entry cannot lead to the worker's own machine or a cloud metadata service. Private addresses are allowed, for registries on the operator's network. The worker connects directly, not through its own `HTTPS_PROXY`.
- **Credentials.** Git and Ivaldi tokens are read on every request, because they rotate. The model key is looked up for each request too, so a running Session gets a replaced one ([worker keys](worker-keys.md)). Whatever credential headers the sandbox sends are dropped.

**When the provider account cannot block outbound traffic,** such as a boat account below the $500 plan, the sandbox can reach the internet directly as well as through the tunnel. Its credentials are still safe, because it has none. What is lost is control of where code and data can go: the harness, or code it runs, could send the repository anywhere, and the Sandbox Profile's `egress` list no longer binds anything that ignores `HTTPS_PROXY`. The worker reports which it is in its heartbeat (`outbound: blocked` or `open`), and the web app shows it on the pool and on every Session it runs.

**Model credentials live on the worker.** The worker reads them, with the sandbox provider's API token, from the Secret Stores its pool names ([worker keys](worker-keys.md)), or from files or Kubernetes Secrets named by its configuration, as the runtime agent does with `--secret-credentials`, and reports their names in its heartbeat. The Agent names the credential, and a Session is refused if its pool's workers do not have it. This keeps model keys in the customer's environment under bring-your-own-compute. Minting a model key for each Session, as [ADR 0004](../adr/0004-credentials-and-keys.md) describes, comes later and can reuse [ADR 0017](../adr/0017-control-plane-grants-secret-store-access.md)'s minting layer.

**Logs and events are masked.** The worker masks every credential it holds in everything it uploads, as the runtime agent masks secrets.

## Authorization

- **Permissions on the Project:**
  - `session.create` starts a Session, and lets the person who started it steer and stop it. Members hold it already.
  - `session.read` reads Sessions and their events.
  - `session.manage` steers and stops any Session in the Project, and chooses its [default Agent](#default-agent). Members do not hold it.
  - `sandbox_profile.manage` creates and changes Sandbox Profiles and sets the Project's default. Members do not hold it.

  Steering and stopping therefore ask the authorizer twice: `session.manage`, and failing that `session.create` when the caller is the Session's delegator. The second decision is the one recorded.
- **The Agent too.** Starting a Session also needs the Agent's own access to the Project. `iam.agent_sessions.agent_principal_id` references an Agent in the same Organization. The authorizer intersects the delegator's access, the Agent's access and the Session's scope ([ADR 0007](../adr/0007-teams-and-agent-identity.md)). The delegator remains required until autonomous Sessions arrive.
- **The Session's token.** IAM issues a token for the `agent_session` principal with its Session ID in `sid`. It lasts 15 minutes by default (`auth.session_credential_ttl`) and expires no later than the Session. The worker refreshes it by requesting a new token. The API audience is always included. Set `auth.session_token_audiences` to override the default additional audience, `<external_url>/mcp`, for the gateway.
- **Authentication and audit.** IAM checks that the Organization, Agent and delegator are active when it creates the identity, issues a token or authenticates a Session request. Creation, each issuance and revocation produce audit records for the Session principal. Orchestration supplies the caller and authorization decision, or the system actor for an automatic revocation. Issuance records include the Session ID, token ID and expiry. The bearer value stays out of the audit log.
- **Ending a Session.** Orchestration calls IAM's `Revoke` in the transaction that ends the Session. Once it commits, the API rejects all tokens for that identity and IAM refuses further issuance.
- **The gateway trades the token rather than forwarding it.** [ADR 0002](../adr/0002-gateway-integration-ingress.md) says the gateway never forwards a client's token to the control plane. The gateway's MCP module checks the Session's token against the control plane's published keys and accepts only `agent_session` tokens. For each call it exchanges that token at the control plane's token endpoint ([RFC 8693](https://www.rfc-editor.org/rfc/rfc8693) token exchange), authenticating as the gateway's platform workload, which needs `iam.session_token.exchange`. The control plane checks that the Session is still usable, and returns a token for the same `agent_session` principal and Session, with the API's audience only, valid for 5 minutes. The gateway caches it until shortly before it expires. The token endpoint's metadata does not list this grant, because no OAuth client can use it. The control plane therefore authorizes every tool call as the Session, from a token it issued, and never trusts the gateway's word for who is calling.
- **Tools are authorized per call.** Each tool is an operation under `/v1/sessions/{id}/…` that only the Session's own token may call. A token for another Session is refused, and so is a tool missing from the Agent's `tools`. Each names its permission and resource:
  - reading the Work Item needs `work_item.read` on the Project;
  - updating the plan needs `session.create` on the Project, the permission the delegator started the Session with;
  - proposing an acceptance criterion as met needs `work_item.manage` on the Project. It records the proposal and its evidence on the Work Item, and never marks the criterion met: a person confirms it;
  - `open_pull_request` needs `change.record` on the Source and `session.create` on the Project.

  The built-in `member` role on the Project holds all of these. The Agent and the person who started the Session both need it.

  Each call is audited ([ADR 0002](../adr/0002-gateway-integration-ingress.md)).
- **Workers.** A worker may claim only Sessions in its own pool, and read, report on, and get credentials only for Sessions it holds. This is checked the way delivery checks that a caller is its Cluster's runtime agent.
- **Policy is unchanged.** Agent Sessions' Deployments already wait for a person's approval, and their administration is already denied. `sandbox_profile.manage` and `worker_pool.manage` join the administration list.

## What leaves the data plane

The control plane always stores the Session's record and the metadata of its events: kinds, times, tool names, exit codes, commits, the plan, checks, and usage.

Event bodies hold the conversation: the model's messages, tool inputs and outputs, and so code. Under self-hosting and the managed cloud without bring-your-own-compute, the code is already where the control plane is, and the bodies are stored in `orchestration.session_events`. Under bring-your-own-compute, storing them in the managed control plane moves code into Ivaldi's cloud, which [ADR 0008](../adr/0008-reaching-customer-systems.md) says needs its own decision. Until that decision, a pool can be configured to upload metadata only (`content: metadata_only`). Its Sessions' pages then show what happened but not what was said.

## API

| Operation | Permission |
|---|---|
| `POST /v1/work-items/{id}/sessions` | `session.create` on the Project |
| `GET /v1/work-items/{id}/sessions`, `GET /v1/projects/{id}/sessions` | `session.read` |
| `GET /v1/sessions/{id}`, `GET /v1/sessions/{id}/worker-pool` | `session.read` |
| `GET /v1/projects/{id}/session-setup` | `session.read` on the Project |
| `GET /v1/agents/{id}/default-projects` | `agent.read` on the Organization |
| `GET /v1/sessions/{id}/events` (`?stream=true` for server-sent events) | `session.read` |
| `POST /v1/sessions/{id}/messages` | `session.manage`, or `session.create` for the Session's delegator |
| `POST /v1/sessions/{id}/stop` | `session.manage`, or `session.create` for the Session's delegator |
| `GET`/`POST /v1/projects/{id}/sandbox-profiles`, `GET`/`PATCH /v1/sandbox-profiles/{id}`, `/archive`, `/restore` | `session.read`, `sandbox_profile.manage` |
| `GET`/`POST /v1/worker-pools`, `GET`/`PATCH /v1/worker-pools/{id}`, `GET /v1/worker-pools/{id}/workers`, `POST /v1/worker-pools/{id}/enrolments` | `worker_pool.read`, `worker_pool.manage` on the Organization |

For a first run, create a Sandbox Profile with `name` and `base`, set its ID as the Project's `orchestration.default_sandbox_profile`, and set or inherit `orchestration.worker_pool`. Resources use `cpu_millis`, `memory_mib` and `disk_gib`. Specify `max_duration` as a duration in whole seconds, for example `90m`. The Agent's `max_cost` is in USD. Zero leaves a cost or turn limit unset.

`GET /v1/projects/{id}/session-setup` answers what a Session in the Project would run with: its default Sandbox Profile, its Worker Pool with the free slots, `outbound` and model credentials its connected workers report, for each Agent its model and whether it holds a role there, and the default Agent with what stops it from working, if anything. The web app reads it to say what is missing before a Session can start. A start may name another `worker_pool_id` than the setting's, which also takes `worker_pool.manage` on the Organization and is refused while a policy locks the setting. `GET /v1/sessions/{id}/worker-pool` describes the pool to people who may read the Session but not the Organization's pools.

The events endpoint reads in increasing sequence order, with `after` as an exclusive cursor and `limit` from 1 to 100. With `stream=true` each server-sent event uses the sequence as its ID, the kind as its event name and the complete event as JSON data. The stream follows new events for up to 25 seconds per connection. Reconnect with `Last-Event-ID` to resume. Once the final event has been read, a subsequent stream request returns 204 to stop reconnection.

The gateway calls these for the tools, with the token it got for the Session in exchange for the Session's own (see [Authorization](#authorization)):

- `GET /v1/sessions/{id}/work-item`;
- `PUT /v1/sessions/{id}/plan`;
- `POST /v1/sessions/{id}/criteria/{criterion_id}/proposals`;
- `POST /v1/sessions/{id}/pull-requests`.

It also reads `GET /v1/sessions/{id}`, whose `tools` say which tools to offer. It only filters the list by them: the control plane checks each call.

A person confirms a proposal by marking the criterion met, `PUT /v1/work-items/{id}/criteria/{criterion_id}/met`, or turns it down with `DELETE` on the same path.

Workers use, besides the inbox and heartbeat ([ADR 0020](../adr/0020-runner-channel.md)):

- `POST /v1/worker/sessions/claim`;
- `POST /v1/worker/sessions/{id}/credentials`;
- `POST /v1/worker/sessions/{id}/events`;
- `POST /v1/worker/sessions/{id}/finish`;
- `POST /v1/worker/sessions/status`, which says which of the given Sessions have ended, for the reaper, and which question one waits on.

A claim returns `data.session` when work is available and an empty `data` object otherwise. Only the holder can upload, finish or refresh credentials. Each accepted upload or heartbeat extends a live lease to three heartbeat intervals. Send `active_session_ids` on heartbeats, including an empty array after restarting, so abandoned leases can expire. Omitting the field renews all live leases belonging to that worker.

Advertise `work_available`, [`steer`](../../schemas/steer.v1.json), [`answer`](../../schemas/answer.v1.json) and [`stop`](../../schemas/stop.v1.json) at version 1, `work_available` at [version 2](../../schemas/work-available.v2.json) too if it can continue an open pull request, and `answer` at [version 2](../../schemas/answer.v2.json) too if it runs `plan_first` Sessions. The worker claims on a work notification and routes controls by Session ID. The claim transaction forwards steering messages submitted before a worker held the lease. Cancellation ends the Session at once. The worker then interrupts the harness and sends its last events in a batch marked `stopped`, the only one a cancelled Session accepts, so the log still shows what the last call to the model cost. A call that is interrupted while the model still answers reports no usage. Cancellation revokes the Session identity even if a downgraded worker no longer supports `stop`.

GitHub credentials are issued separately for each Connection and identify their Source IDs. They expire within an hour. The control plane revokes the Ivaldi identity on termination and blocks further Git credential requests. An already issued GitHub token stays valid until its provider expiry.

`ivaldictl session start|list|get|logs|steer|stop` follows the API. `logs` follows the event stream.

## Building it

Each step is a pull request that leaves `main` working. [#158](https://github.com/ivaldibuild/ivaldi/issues/158) tracks them, one issue per pull request.

1. **Work Item core.** The trimmed Phase 1 of the intake and Work Item plan: Work Items with acceptance criteria, created, read, updated, assigned, and moved directly.
2. **The runner channel and Worker Pools.** The `runner` package's inbox, `LISTEN`/`NOTIFY` wake-ups, Worker Pools, and worker enrolment. `ivaldi worker` enrols, heartbeats, and long-polls.
3. **Sessions without a sandbox.** The Session record, events, IAM's Agent column and Session tokens, the API, and the worker's claim and event upload. A fake harness exists for tests only.
4. **The SSH sandbox and the egress proxy.** The SSH transport, the reverse tunnel, the proxy with the Git path's ref check, and a `local` provider for tests: a container running `sshd`, behind a build tag.
5. **The exe.dev and boxd providers.**
6. **The OpenCode adapter**, steering, stopping, and the live event stream.
7. **Ivaldi's MCP tools in the gateway**, `open_pull_request`, and recording the Change ([#176](https://github.com/ivaldibuild/ivaldi/issues/176), [#49](https://github.com/ivaldibuild/ivaldi/issues/49)).
8. **The web app:** start a Session from a Work Item, watch it, steer it, stop it, and confirm the criteria it proposes, with pages for Worker Pools and a Project's Session setup ([#177](https://github.com/ivaldibuild/ivaldi/issues/177)). Then edit an Agent's harness, model, and limits ([#179](https://github.com/ivaldibuild/ivaldi/issues/179)), and notify the person who started a Session when it waits for them or fails ([#180](https://github.com/ivaldibuild/ivaldi/issues/180), [notifications](notifications.md#a-session-waits-moves-on-or-fails)).
9. **End-to-end test.** A worker, the `local` SSH provider, a Git server, and a fake model API that replays a recorded OpenCode run, beside the control plane the runtime agent's end-to-end test already starts. A real model and a real provider run only when their keys are set, as the Doppler tests do. It is `TestSessionOpensAPullRequest` in `apps/k8s-agent/e2e`, run by `make k8s_agent_e2e` and in CI; [`run.sh`](../../apps/k8s-agent/e2e/run.sh) lists the variables for a real model, a real provider, and a new recording ([#178](https://github.com/ivaldibuild/ivaldi/issues/178)).

[#205](https://github.com/ivaldibuild/ivaldi/issues/205) joined steps 2 to 6 in `ivaldi worker`, which runs Sessions once it has a sandbox provider.

Later: autonomous Sessions and their triggers, Codex, the Kubernetes, E2B, and AgentCore sandbox providers, brokered model keys, and Session content under bring-your-own-compute.

## Open questions

- **Session content under bring-your-own-compute.** Keep it in the customer's object storage and have the web app read it from there, or not keep it at all?
- **Git for Connections whose lookups run in the data plane** ([ADR 0008](../adr/0008-reaching-customer-systems.md)). The control plane cannot mint a token for a self-hosted Git server it cannot reach. The worker could mint it, with a credential configured on it.
- **Checks as evidence.** A `check` event is what the harness says it ran. Stronger evidence is CI on the pull request, which needs the CI integration. Until then, a Session only proposes an acceptance criterion as met, naming the check it relied on, and a person decides.
- **Cost limits across Sessions.** `max_cost` limits one Session. A budget per Project or Organization needs usage to be priced, which needs model prices Ivaldi does not keep.
- **When an exe.dev pool may report `blocked`.** Not before the provider turns the email sender off and checks, through `reflection`, that no other integration is attached. exe.dev also has a control socket in each VM, `/exe.dev/run/guestd.sock`, which any user there can write to. Check that it gives no way out; until then exe.dev pools report `open`. Decide too whether the shared DNS cache is acceptable in a pool that reports `blocked`.
- **Pools that cannot block outbound traffic.** exe.dev is one until the question above is settled, and boat is one below its $500/month plan. Decide whether Ivaldi allows that by default, or only when the operator says so.
- **OpenCode's API changing under us.** Its server API is marked experimental. Pinning the version in the base image contains it, but each upgrade needs the adapter checked against the new version.
- **Which provider the managed cloud runs.** The same hosted providers, E2B, or Ivaldi's own Kubernetes provider. Decide once Sessions have run on boxd and exe.dev.
- **Warm sandboxes.** Starting from a prepared image with dependencies installed would make Sessions start faster, but it means images per Project. Measure how long setup takes first.
