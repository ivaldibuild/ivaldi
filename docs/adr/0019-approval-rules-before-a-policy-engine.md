# ADR 0019: Approval rules before a policy engine

- Status: Proposed
- Date: 2026-11-29
- Related: [ADR 0003](0003-identity-access-and-policy.md), [ADR 0006](0006-release-and-delivery-tracking.md), [ADR 0007](0007-teams-and-agent-identity.md), [approvals](../design/approvals.md), [approval rules](../design/approval-rules.md)

## Context

[ADR 0003](0003-identity-access-and-policy.md) puts governance in the policy capability: rules that Organizations write, whose outcomes include "requires approval", applied by the single authorizer after IAM allows. It leaves the rule language open (OPA/Rego, Cedar, or an Ivaldi format), and `pkg/policy` is still empty.

Meanwhile, the only rules that exist are built in. Policy requires approval for a Deployment an agent Session requests, and refuses Sessions some administrative permissions. The approval machinery behind them is complete: requests, listing, deciding, notifications ([approvals](../design/approvals.md)). But nothing lets an Organization say the most common thing it wants to say: a person must approve Deployments to production. Today a user with `deployment.create` on a production Environment deploys there at once, and so does a CI service account.

[ADR 0006](0006-release-and-delivery-tracking.md) already expects this to be a policy rule matching an Environment's `tier`, not delivery code, and the [workspace data model](../design/workspace-data-model.md) rules out a setting that decides whether an action needs approval.

## Decision

**Organizations write approval rules: typed records in the policy capability, evaluated by Go code in the single authorizer.** There is no rule language yet.

- **A rule has one effect: an action it matches requires a person's approval.** It never allows something IAM refused, and never denies. Deny rules, such as deployment freezes, and allow-with-constraints are left for later.
- **A rule matches one action, so far `deployment.create`, on Environments named by tier or by ID.** A rule for `tier = production` covers every production Environment, including ones created later.
- **A rule belongs to an Organization or a Workspace, and rules only add.** An Organization's rule applies to every Workspace's Environments, and a Workspace's rule only to its own. A Workspace admin can add rules but cannot change or archive the Organization's, as with setting locks.
- **The gated capability states the facts a rule matches on.** Delivery passes the Environment's ID, Workspace, and tier in the authorization request, in a type policy owns. Policy matches on them and reads nothing from delivery, so a policy engine can later take the same facts as its input.
- **Approving works as it does today.** A matched Deployment waits in `awaiting_approval` with an approval request. Any human user who holds the access the Deployment needs, and who is not its requester, can approve it. Rules do not name approvers. The request still goes to the Application's owning Team.
- **Agent Sessions cannot create, change, or archive rules.** This is part of the built-in `builtin.agent_session_administration` rule.
- **No rule exists by default.** An Organization opts in, and the web app offers it where it matters, on production Environments.

## Consequences

- An Organization can require a person's approval for production Deployments, by anyone or anything that requests them, without a policy engine.
- A requester can never approve their own Deployment. An Organization with one person who deploys cannot use a rule, unless it removes the rule when it must ship, which is audited. That is deliberate: a rule that its own requester could satisfy would add a click, not a check.
- CI pipelines that deploy to production with a service account will wait for a person once a rule matches. Exempting principals is left for later.
- The typed record is a second rule format beside the future engine's. When an engine arrives, approval rules become rules in its language, or stay as a simple form that compiles to it. The facts delivery passes are the contract that survives either way.
- Rules match facts the caller states. A Workspace admin who can change an Environment's tier can move it out of an Organization rule's reach. Rules that name Environments by ID are not affected (see [approval rules](../design/approval-rules.md#open-questions)).

## Alternatives considered

- **A `requires_approval` flag on each Environment.** Rejected: it puts a governance decision in delivery's configuration, which [ADR 0003](0003-identity-access-and-policy.md) and the workspace data model rule out. It also cannot express an Organization-wide rule that Workspaces cannot weaken.
- **An approval step on a Lifecycle phase**, like an Octopus manual intervention. Rejected: approval belongs to where software runs, not to the path a Release takes. Two Channels whose Lifecycles both reach production would each need the step, and a hotfix Lifecycle could leave it out.
- **Choose a policy engine first.** Rejected for now: the first rule Organizations need is narrow, and choosing an engine is a larger decision that this one does not constrain. Delivery already passes typed facts, which is the input any engine would need.
- **Policy reads the Environment from delivery.** Rejected: policy would depend on delivery's data and make a call into it on every authorization, and a policy engine evaluated in the data plane could not make that call.

## Open questions

- Whether changing an Environment's tier should be checked against the rules that match it ([approval rules](../design/approval-rules.md#open-questions)).
