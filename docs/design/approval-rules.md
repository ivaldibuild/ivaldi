# Approval rules

- Status: Draft for review
- Date: 2026-11-29
- Related: [ADR 0003](../adr/0003-identity-access-and-policy.md), [ADR 0006](../adr/0006-release-and-delivery-tracking.md), [ADR 0007](../adr/0007-teams-and-agent-identity.md), [ADR 0019](../adr/0019-approval-rules-before-a-policy-engine.md), [approvals](approvals.md), [delivery data model](delivery-data-model.md), [notifications](notifications.md), [workspace data model](workspace-data-model.md)

This document defines approval rules: records in which an Organization or a Workspace says that Deployments to some Environments need a person's approval, typically production. [ADR 0019](../adr/0019-approval-rules-before-a-policy-engine.md) records why they are typed records rather than rules in a policy language.

Everything after the rule already exists. A Deployment the authorizer answers with `requires_approval` waits in `awaiting_approval`, an approval request is opened, the people who could decide it are notified, and approving moves it to `applying` ([approvals](approvals.md), [notifications](notifications.md)). Today only one rule leads there: a Deployment an agent Session requests. This design adds the rules an Organization writes.

## Decisions this model is built on

- **A rule only ever requires approval.** IAM decides whether someone may deploy to an Environment at all. A rule decides that, when they may, a second person must agree first. It never allows what IAM refused and never denies outright.
- **A rule matches an action and Environments.** The only action so far is `deployment.create`. Environments are matched by `tier` (`development`, `staging`, `production`, or `other`), by ID, or both. A Deployment matches when its Environment's tier is among the rule's tiers or its ID is among the rule's Environments. Matching by tier covers Environments created later; matching by ID picks out one Environment of a tier.
- **Rules belong to an Organization or a Workspace, and only add.** An Organization's rule applies to the Environments of every Workspace; a Workspace's rule applies only to its own. Managing a rule needs `policy.manage` at its level, as setting locks do, so a Workspace admin cannot change or archive an Organization's rule. Because rules only require approval, a Workspace rule can never weaken an Organization's.
- **Every Deployment a rule matches waits, whoever requests it.** That includes users, service accounts, and agent Sessions, and rollouts, redeploys, and rollbacks alike, with one exception a rule opts into.
- **A rule can let a rollback to the previous Release start at once.** With `exempt_rollbacks`, a rollback starts without approval when all of these hold:
  - it goes to the Release the Target's current one replaced when it was rolled out;
  - that Release was healthy there;
  - it replays the Deployment Ivaldi ran then, with its variables and secret versions, so it does not ask for the latest secrets.
  
  Nothing new ships that way: the Release, its configuration, and its secrets all ran on that Target before, and were approved then if a rule applied. A rollback to any older Release, a redeploy, and a rollout still wait.

  Delivery reads the Target's history of healthy Deployments as a stack (`delivery.PreviousRelease`): a Release already on it backs out of everything above it, and any other goes on top. After 1.0 → 2.0 → 3.0 → back to 2.0, 3.0 is not a previous Release but a move forward again, so it waits, and so does going back further to 1.0; only once a new Release has been rolled out is the one it replaced previous again. Without this, two exempt Deployments in turn could put back a Release a person had just backed out of, without anyone approving it. The decision is `allow`, but it names the exempting rule, so audit records show a rule applied. When several rules match, the Deployment waits if any of them does not exempt it.
- **Agent Sessions' rollbacks still wait.** `builtin.agent_session_deployment` comes first, so a rule's exemption never reaches a Session's Deployment. This settles [ADR 0007](../adr/0007-teams-and-agent-identity.md)'s emergency rollback question: human approval stays absolute for agent Sessions, and a Session can prepare a rollback that a person approves.
- **One approval, from a human user who is not the requester.** The approvals design already decides this: the approver must hold the access the Deployment needs (`deployment.create` on the Environment and `application.read` on the Project), must be a human user, and must be neither the requester nor the person the requesting Session acts for. Rules do not change it. Two approvers stay deferred ([approvals](approvals.md#deferred)).
- **Rules do not name approvers.** The request goes to the Application's owning Team as it does today, and anyone who meets the requirements may decide it.
- **The gated capability states the facts; policy owns their type.** Policy imports no capability that registers subjects ([approvals](approvals.md)), so it cannot read an Environment's tier from delivery. Instead, delivery passes `policy.DeploymentFacts` as the authorization request's proposal: the Workspace, Project, Application, Release, Target, Environment, and the Environment's tier. Policy matches rules on those facts alone. Delivery is the control plane's own trusted code, the facts are ones it already loaded to authorize the request, and an engine evaluated in the data plane later would need exactly this input ([ADR 0003](../adr/0003-identity-access-and-policy.md)).
- **Built-in rules come first.** For an agent Session, `builtin.agent_session_deployment` already requires approval. If an Organization rule also matches, the decision still names the built-in rule, since the outcome and the approval requirement are the same. Otherwise the decision names the first matching rule: Organization rules before Workspace rules, and older before newer. `Decision.Rule` holds the rule's ID, and `Decision.Reason` its reason.
- **A decision is fixed when it is made.** Adding, changing, or archiving a rule affects only Deployments requested afterwards. A Deployment already waiting keeps waiting until it is decided or cancelled, and one already applying is not stopped. Approving reruns the deploy plan's checks, but not the rules.
- **Rules are archived, not deleted.** Approval requests and decisions keep the rule's ID, so an archived rule stays readable.
- **Agent Sessions cannot manage rules.** `builtin.agent_session_administration` covers the approval-rule actions, so a Session cannot add a rule, nor remove the one its own work would wait for.
- **No rule exists until someone adds one.** A new Organization has none, so a single person who deploys is never blocked. The web app offers a rule on production Environments.
- **Every change is audited and emits an event**, in the same transaction ([ADR 0011](../adr/0011-transactional-outbox.md)).
- **Conventions match the other capabilities.** Rules live in the `policy` schema, have `organization_id`, and have prefixed ULIDs stored as `varchar(30)`. Environment IDs and the Workspace have no foreign key.

  | Table | Prefix |
  |---|---|
  | approval_rules | `arl` |

## Entities

- **approval_rules**: one rule. Its fields:
  - `organization_id`, and `workspace_id`, which is NULL for an Organization's rule.
  - `action`: what the rule gates. So far only `deployment.create`.
  - `environment_tiers`: the tiers it matches, a `TEXT[]` of `development`, `staging`, `production`, and `other`.
  - `environment_ids`: the Environments it matches, a `TEXT[]`. A Workspace rule may name only its Workspace's Environments; an Organization rule may name any of its Organization's. At least one tier or Environment is required.
  - `reason`: what approvers and requesters are shown, such as "Production changes need a second person". At most 500 characters. When it is empty, the decision says which tier or Environment matched.
  - `exempt_rollbacks`: whether a rollback to the previous Release starts without approval, as above. False unless set.
  - `created_by_principal_id`, `created_at`, `updated_at`, `archived_at`, and `archived_by_principal_id`.

An archived Environment named by a rule needs no handling: nothing can be deployed to it. Its ID stays in the rule until someone edits it.

## How the main flows work

### Requesting a Deployment a rule matches

1. Delivery's authorizing wrapper loads the Release, the Application, and each Target, as it does today. For each Target it also loads the Environment and the placement, and builds `policy.DeploymentFacts`. The facts include `rollback`, true only for a rollback a rule may exempt, so delivery works out the Deployment's reason before authorizing, from the records the deploy plan reads.
2. It asks the single authorizer about `deployment.create` on the Environment, with the facts as the proposal. IAM checks the grant as before.
3. If IAM allows, policy applies its built-in rules, then its approval rules. It reads the active rules for the Organization's `deployment.create`, in the Organization or the Deployment's Workspace, whose tiers include the Environment's tier or whose Environments include its ID. That is one indexed query per Target.
4. If a rule matches, the decision is `requires_approval`, naming the rule. Delivery then does what it does for an agent Session's Deployment: it creates the Deployment in `awaiting_approval` and opens an approval request in the same transaction. The request's rule and reason come from the decision, so the approval page and the notification say why the Deployment waits. The lookup returns a rule that exempts the Deployment only when every matching rule does; the decision is then `allow`, naming that rule.
5. Inside the transaction, the deploy plan states the facts again and refuses the request with a conflict (409) if they differ from the ones the decision was made on. Without this, a Deployment that finished on the Target between authorizing and planning could make a rollout pass as an exempt rollback.

From there, listing, approving, rejecting, cancelling, and notifying are unchanged ([approvals](approvals.md)).

### Seeing it before requesting

The deploy sheet (`GET /v1/releases/{id}/changes?target_id=`) gains an `approval` field: whether a Deployment to that Target would wait, and if so the rule and reason. `exempt` says a rule matched but lets the Deployment start, since it rolls back to the previous Release. `secrets=latest` previews a request with `secrets: latest`, which no rule exempts; the deploy page asks again with it when its "Roll back with the latest secrets" box is ticked. Its authorizing wrapper asks the authorizer the same question the request would, which has no side effect. This is not a check: a Deployment that would wait can still be requested. The web app shows it beside the button, as "Needs approval: Production changes need a second person".

### Observed Deployments

[ADR 0006](../adr/0006-release-and-delivery-tracking.md) reserves the finding `would_require_approval` for an observed Deployment that bypassed an approval. When delivery records an observed Deployment, it asks policy's `policy.ApprovalRules` lookup whether a rule matches its Environment. If one does, it adds the finding. An observed Deployment has no requester, so the lookup matches on the Environment alone.

### Managing rules

The rules have their own API, under `policy.read` and `policy.manage` on the rule's level (the Organization, or the Workspace):

- `GET /v1/approval-rules?workspace_id=`: a Workspace's rules and its Organization's. Without `workspace_id`, the Organization's.
- `POST /v1/approval-rules`: creates a rule with `workspace_id` (omitted for an Organization rule), `action`, `environment_tiers`, `environment_ids`, `reason`, and `exempt_rollbacks`. Policy checks each Environment through `policy.Environments`, which delivery implements (`delivery.NewRuleEnvironments`): the Environment must exist, be active, and belong to the rule's Workspace or Organization. A change checks only the Environments it adds, so a rule whose Environment was archived since can still be changed.
- `GET`, `PATCH /v1/approval-rules/{id}`: reads or changes a rule's tiers, Environments, reason, and `exempt_rollbacks`. The action and level cannot change.
- `POST /v1/approval-rules/{id}/archive` and `/restore`.

Each change records an audit record (`approval_rule.created`, `.updated`, `.archived`, `.restored`) and an event (`policy.v1.approval_rule.*`) with the rule's snapshot.

### In the web app

- **Approval rules page**, under the Workspace's settings, with the Organization's rules shown read-only for people who cannot manage them. It lists, adds, edits, and archives rules.
- **Environment page**: says which rules apply. On a production Environment with none, people who can manage rules are offered "Require approval for Deployments here", which adds a Workspace rule for that Environment.
- **Deploy sheet**: the `approval` field above.

## Invariants

- **No executed Deployment to an Environment that an active rule matched when it was requested is applied without a human user's approval**, unless every matching rule exempted it as a rollback to the previous Release. The approval is recorded in its `policy_decision_id`, whose decision names the approver, or the exempting rule.
- **A requester never approves their own Deployment**, whether they asked directly or through a Session acting for them.
- **A Workspace rule never weakens an Organization rule.** Rules only require approval, and a Workspace cannot manage its Organization's rules.
- **No agent Session creates, changes, archives, or restores a rule.**
- **Changing rules never changes a decision already made.**
- **Every rule change is audited and emits an event.**

## Building it

1. **Rules in policy.** The `ApprovalRule` domain type and its events, the migration, the repository, and the service and HTTP API in `policy/approvalrules`. Also `policy.Environments` and delivery's implementation of it, the approval-rule actions in `builtin.agent_session_administration`, and `make openapi`.
2. **Evaluation.** `policy.DeploymentFacts`, which delivery's wrapper passes. `policy.NewAuthorizer` matching rules for `deployment.create`. Tests cover:
   - a user's Deployment to production waits;
   - another user approves it;
   - the requester cannot approve it;
   - a service account's Deployment waits;
   - an Organization rule applies in every Workspace;
   - a Workspace admin cannot archive an Organization rule.
3. **Preview and findings.** The deploy sheet's `approval` field, and `would_require_approval` on observed Deployments through `policy.ApprovalRules`.
4. **The web app.** The rules page, the Environment page's rules and offer, and the deploy sheet's notice.
5. **Rollback exemption.** `exempt_rollbacks` on rules, the `rollback` fact and the check that the facts still hold when the request commits, `exempt` on the deploy sheet, and the setting in the web app's rule form.

## Deferred

- **Two approvers.** As in [approvals](approvals.md#deferred): approvals would become child records of a request, and a rule would say how many it needs.
- **Exempting principals or Applications.** For example, a CI service account that deploys only commits reviewed elsewhere, or a low-risk Application. This needs care: an exemption is a way around the rule, and the requester of a Deployment is whoever triggered CI.
- **Other actions.** A refresh of a Release's variables that changes production is refused today with `delivery.ErrProductionChange` until approvals exist ([deployment variables](deployment-variables.md)). It can become a rule action, `variable.refresh`, whose subject waits as a pending revision. Publishing a Release is another candidate.
- **Deny rules**, such as deployment freezes. The same record could carry an `effect`. They are left out until someone needs them.
- **Expiry.** A Deployment waiting for approval holds its Target until it is decided ([approvals](approvals.md#deferred)).

## Open questions

- **Changing an Environment's tier.** Someone with `environment.manage` on a Workspace can change an Environment's tier, from `production` to `staging` say, and an Organization rule that matches by tier then no longer applies to it.
  - **Likelihood:** low. It is an obvious, audited change by someone already trusted to administer the Workspace.
  - **What closes it:** delivery would ask the authorizer before changing a tier, and policy would refuse when an active rule above the caller's level matches the old tier and not the new one. That is one more fact type and one check, not a large change.
  - **What works without it:** an Organization rule that names its Environments by ID is unaffected.
  - **Recommendation:** leave it out of the first version, and say so in the self-hosting guide. Close it if Organizations rely on tier rules to constrain Workspace admins.

## Appendix: planned schema

| Capability | Migration | Creates | Scope |
|---|---|---|---|
| policy | 000006 | `approval_rules`, with an index on `(organization_id, action)` where `archived_at IS NULL` for evaluation, and one on `(organization_id, workspace_id, created_at, id)` for listing | tenant |
| policy | 000007 | `approval_rules.exempt_rollbacks`, false by default | tenant |
