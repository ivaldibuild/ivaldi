# Approval rules

An approval rule makes Deployments to some Environments wait until a person approves them, typically production ([design](../design/approval-rules.md), [ADR 0019](../adr/0019-approval-rules-before-a-policy-engine.md)). A new Organization has none, so nothing waits until someone adds one.

## What a rule does

- It matches Environments by tier (`development`, `staging`, `production`, or `other`), by ID, or both. A tier also covers Environments added later.
- An Organization's rule applies in every Workspace. A Workspace's rule applies only to its own Environments.
- Every Deployment it matches waits, whoever requests it: people, service accounts, and agent Sessions. That includes rollouts, redeploys, and rollbacks, unless the rule exempts rollbacks (below).
- A rule never lets anyone deploy who couldn't otherwise. Who may deploy at all is up to their grants.
- The waiting Deployment needs one approval from a human user. That user must hold the access the Deployment needs, and must not be its requester or the person whose agent Session asked. The people who could approve it are notified ([notifications](notifications.md)).
- Changing or archiving a rule affects only Deployments requested afterwards. One already waiting keeps waiting until it is decided or cancelled.

## Adding one

**In the web app:**
- **Approval rules** in the sidebar lists the Organization's rules and the current Workspace's, and adds, changes, archives, and restores them.
- On a production Environment no rule covers, the Environment page offers **Require approval for Deployments here**.
- The deploy page says, for each Target, whether its Deployment would wait and why.

**Through the API:** use `/v1/approval-rules`. For example:

```sh
curl -X POST "$IVALDI_URL/v1/approval-rules" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"action":"deployment.create","environment_tiers":["production"],"reason":"Production changes need a second person"}'
```

Add `"workspace_id"` to make it a Workspace's rule.

Managing a rule needs `policy.manage` at its level: on the Organization for an Organization rule, and on the Workspace for a Workspace rule. Owners and admins hold it, so a Workspace admin can't change or archive an Organization's rules. Agent Sessions can't manage rules at all.

## Letting rollbacks to the previous Release start at once

During an incident, waiting for a second person can cost more than the rollback risks. A rule with **Let rollbacks to the previous Release start without approval** on (`"exempt_rollbacks": true` in the API) lets a rollback start at once when all of these hold:

- it goes to the Release the current one replaced when it was rolled out;
- that Release was healthy there;
- it brings back the variables and secret versions it last ran with there. A rollback that asks for the latest secrets (`"secrets": "latest"`) waits.

Everything else the rule matches still waits, including a rollback to an older Release. So does going forward again: after rolling back from 2.0 to 1.0, deploying 2.0 again waits, and so does rolling back further from 1.0, until a new Release has been rolled out. So does every rollback an agent Session asks for: an autonomous Agent can prepare a rollback, but a person approves it ([ADR 0007](../adr/0007-teams-and-agent-identity.md)). If several rules match, the Deployment waits unless every one of them exempts rollbacks.

The deploy page says when a rollback will start without approval, and says again when **Roll back with the latest secrets** is ticked (`?secrets=latest` on `GET /v1/releases/{id}/changes`). Its decision names the rule that exempted it, so the audit trail shows the rule applied.

## Deployments made outside Ivaldi

The runtime agent sometimes reports a Deployment that nobody requested through Ivaldi, such as one made by a GitOps tool. If a rule matches its Environment, it is recorded with the finding `would_require_approval`.

## Known limitation: changing an Environment's tier

Someone with `environment.manage` on a Workspace can change an Environment's tier, for example from `production` to `staging`. An Organization rule that matches by tier then no longer applies to that Environment. The change is audited.

To keep a Workspace admin from stepping outside an Organization rule this way, name the Environments by ID in the Organization's rule.
