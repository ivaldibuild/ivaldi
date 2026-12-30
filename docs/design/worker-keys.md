# Worker keys

- Status: Built ([#213](https://github.com/ivaldibuild/ivaldi/issues/213))
- Date: 2026-12-27
- Related: [ADR 0004](../adr/0004-credentials-and-keys.md), [ADR 0017](../adr/0017-control-plane-grants-secret-store-access.md), [ADR 0020](../adr/0020-runner-channel.md), [sessions](sessions.md), [secret-store access](secret-store-access.md), [running workers](../self-hosting/workers.md#keys-from-a-secret-store)

A worker needs a key for its sandbox provider and one for each model. This document says how a Worker Pool keeps them in a Secret Store, so that no one copies a key to each worker's machine, and replacing one takes a change in one place. Ivaldi holds only where a key is, as it does for secret variables.

## Pool keys

A Worker Pool gets a list of keys:

| Field | Sandbox provider key | Model credential |
|---|---|---|
| purpose | `sandbox_provider` (at most one) | `model` |
| name | none | the name Agents use, such as `openrouter` (unique in the pool) |
| reference | Secret Store, path, field, version | the same |
| destination | none: the worker's configuration has it | `base_url`, `header` |

The reference has the same shape as a secret variable's. An empty version means the latest, which is what makes replacing a key simple.

## Which stores a pool can use

A Secret Store belongs to a Workspace, and a Worker Pool to the whole Organization. A pool may name a store in any Workspace of its Organization, but the person who sets the key needs both:

- `worker_pool.manage` on the Organization, and
- `secret_store.manage` on the store's Workspace.

Choosing the secret is therefore the permission for the pool to read it, and the store needs no second setting. Its Environment list covers Deployments only, so it doesn't apply to pools. The store's page lists the pools that use it.

Changing a model credential's `base_url` or `header` needs both permissions too. Otherwise someone who manages only pools could have the key sent to their own server. Removing a key needs only `worker_pool.manage`. Agent Sessions can do none of this, because `builtin.agent_session_administration` already denies them both permissions.

One consequence to document: anyone who can enrol a worker into a pool can get that pool's keys, as anyone with access to a worker's machine can today.

Alternative considered: Secret Stores that belong to the Organization. It adds a second scope to every store page, permission, and check, for one use.

## How a worker gets access

```
POST /v1/runner/pool-keys
```

The worker sends no body, so it can't ask for a store or a path. The control plane:

1. checks that the caller is an active worker, and takes the pool from its credential;
2. loads the pool's keys, and checks that each store is active and usable on this installation;
3. grants each store through the code that ADR 0017 already has (the federation issuer and the brokers), and records and audits each grant;
4. answers with the references, each store's settings, the grants, and a revision of the pool's keys.

A key whose store can't be granted comes back with a reason, and the others still work. The Deployment path is all or nothing because a chart needs every value. A pool with one broken model credential can still run the other models.

| Mode | What the worker gets | Difference from a Deployment's grant |
|---|---|---|
| `federated` | a JWT it exchanges at the store, for 5 minutes | the subject is `org:<id>:store:<id>:pool:<id>`, so the store's own rule must allow the pool |
| `brokered` | a credential the control plane minted, for 15 minutes | where the store can limit it to secrets, it is limited to the pool's |
| `runtime_agent` | not supported | this mode needs a credential on the reader's machine, which is what pool keys remove |

`kubernetes` stores open only in `runtime_agent` mode, so they aren't supported either. The form offers only stores that a worker can open, and says why the others can't be chosen.

A worker's grant is its own record (`worker_grants`: pool, worker, store, mode, provider ID, expiry), because `secret_store_grants` belongs to a Deployment. `MintRequest` names its reader neutrally, as ADR 0017 planned. If a call fails part way, what it minted is revoked. Otherwise a grant ends by expiring.

The control plane still never reads a key's value. A federated store works even when the control plane can't reach it ([ADR 0008](../adr/0008-reaching-customer-systems.md)).

## When a worker reads the keys

- After it enrols, before it claims a Session.
- When the pool's keys change. The heartbeat's answer carries the revision, so this takes one heartbeat.
- Every hour, to pick up a replaced key.
- When the sandbox provider or a model answers 401 or 403, at most every 15 seconds.

The egress proxy looks the key up for each model request instead of once when the Session starts, so a running Session gets a replaced key too. A harness does not retry a refused key, so the proxy does: it holds a model request answered 401 or 403 while the worker reads the keys again, and sends it once more if the key is another one. It does so for requests of up to 32 MiB that say their length, and otherwise passes the refusal on. Values are kept only in memory and are masked in logs and Session events, the old value included while a Session that saw it runs.

## When something fails

| What happens | Result |
|---|---|
| The store or the control plane can't be reached | The worker keeps the keys it has, and tries again after 15 seconds, then at growing intervals of up to two minutes. |
| A worker starts and can't read the sandbox key | It stays online, claims nothing, and reports why. |
| It can't read a model key | It doesn't report that model credential, and reports why. |
| A key is removed from the pool | Workers forget it at the next heartbeat. A removed sandbox key is kept until running Sessions end and their sandboxes are deleted, for at most an hour after the last one ends. |
| Someone archives a store that a pool uses | Refused, naming the pool, as for a store that a variable uses. |
| A worker is revoked | It gets no more grants. It may have kept a copy of a key, so replace the key at the provider. |

## Key files

- A key file on a worker wins over the pool's key for the same purpose or name. The pool's page then says that the worker "uses a key file on its machine instead", so a key replaced in the store never fails to apply without anyone knowing.
- `worker.sandbox.provider` (`exedev` or `boxd`) chooses the provider. A key file still chooses it without the setting, so existing configurations need no change.
- boxd's `api_url` and `org` stay in the worker's configuration, so the control plane can't choose where a sandbox key is sent.
- As in the runtime agent, a store at an address of the customer's own (Vault, self-hosted Infisical) is used only when the worker's configuration lists it in `worker.secret_store_addresses`.

## Versions

The heartbeat also reports `model_routes`, the combinations of harness, provider and credential the worker supports. A local Bedrock IAM credential reports `aws_iam` as its source. Its region and optional role come from worker configuration. See [ADR 0021](../adr/0021-claude-code.md). A [personal Claude subscription](../adr/0022-personal-claude-subscriptions.md) is a worker file bound to one principal. The worker refuses setup tokens from shared Secret Stores.

The heartbeat carries `pool_keys`: the revision it holds, where each key came from, and a reason for each it couldn't read. A worker that doesn't report `pool_keys` keeps using its files, and the pool's page says that it needs an update.

## Web app

- **Worker Pool page:** a Keys section with "Sandbox provider key" and "Model credentials". Each shows its store and path, and whether the workers could read it, with the reason if not.
- **Setting a key:** choose a store, then the path and field. For a model credential, OpenAI, Anthropic, and OpenRouter fill in the base URL and header.
- **Check the key:** saving shows "Waiting for a worker to read it", then the result, so a wrong path shows up here and not in a failed Session.
- **Add a worker:** when the pool has its keys, the guide leaves out the key files and their commands.
- **Without a usable store:** the section links to adding one, and explains key files as the other way.
- **Session set-up:** readiness names the missing key and links to this section.

## Models a key can use

A model's name has to match its provider's exactly, so the Agent's page suggests names. Only the worker can ask a provider, because only it has the key.

- **The worker** (`internal/worker/models`) asks for each credential's list and sends it with `POST /v1/runner/models` when it changes, at most 3000 names in all. It is not in the heartbeat, which would carry the same names every 30 seconds.
- **The control plane** keeps each worker's last report in `runner.inboxes.models`. `GET /v1/worker-pools/{id}/models` joins those of the pool's online workers, for anyone with `worker_pool.read`.
- **The Agent's page** suggests the models of the chosen credential. A name that isn't listed is still accepted, with a note, because a list can be incomplete.

No Session depends on a list. An older control plane answers the report with 404, and the worker tries again after an hour.

## Where the code is

- `pkg/secretstore`: opening a store from its settings and a grant, shared with the runtime agent; `pkg/workerapi`: the types a worker and the control plane share.
- `internal/runner` and `runner/poolkeys`: pool keys, their events, and their API.
- `internal/credentials/workergrants`: the grants, `worker_grants`, and whether a store can hold a pool's keys. `credentials/secretstores` refuses to archive a store that a pool uses.
- `internal/worker/keys`: reads, refreshes, holds, and reports the keys. `internal/worker/proxy` sends a refused model request again.

## Not included

- **Typing a key into Ivaldi, which would store it encrypted.** It would be the easiest set-up for someone without a secret manager, but Ivaldi would then hold customers' keys, which ADR 0004 avoids. It can be added later as another source for a pool key.
- A different key for each Project or Agent. Use a second model credential name, or a second pool.
- Minting a new model key for each Session.
- The worker's enrolment token and Git tokens, which already work differently.
