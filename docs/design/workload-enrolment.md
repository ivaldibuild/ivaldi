# Workload enrolment and credentials

- Status: Implemented (control plane)
- Date: 2026-11-07
- Related: [ADR 0001](../adr/0001-deployment-topology.md), [ADR 0003](../adr/0003-identity-access-and-policy.md), [ADR 0006](../adr/0006-release-and-delivery-tracking.md), [ADR 0008](../adr/0008-reaching-customer-systems.md), [IAM data model](iam-data-model.md)

> [ADR 0014](../adr/0014-agents-serve-clusters.md) moved runtime-agent enrolment from Targets to Clusters. Workers enrol into Worker Pools on the same API listener ([ADR 0020](../adr/0020-runner-channel.md)).

## Decision

An enrolled workload authenticates as a `workload` principal. A worker serves
one Worker Pool and uses a bearer token. A runtime agent serves every Target
in one Cluster and can use any of the three credential methods below.

| Method | Enrolment evidence | Long-term credential | Renewal |
|---|---|---|---|
| `bearer` | Enrolment token | Ivaldi workload token `iwt_…` | New token; the old one keeps a short grace period |
| `mtls` | Enrolment token + client certificate | Customer-issued X.509 certificate | Credential record is extended; certificate renewal stays with the customer PKI |
| `kubernetes` | Enrolment token + projected service-account token | Kubernetes projected token | Credential record is extended after verifying a fresh projected token |

Every credential has a fixed expiry. A workload renews before expiry. If a
credential expires or is revoked, a new single-use enrolment token is required.

## Tokens

- Enrolment token: `iwe_` prefix, 32 random bytes, SHA-256 hash at rest,
  single-use, short-lived (`runners.enrollment_token_ttl`, default 1 hour).
- Bearer workload token: `iwt_` prefix, 32 random bytes, SHA-256 hash at rest,
  expires after `runners.workload_credential_ttl` (default 24 hours).

Neither raw token is stored by the control plane.

## Worker Pools and enrolment

A Worker Pool belongs to an Organization. Reading pools requires
`worker_pool.read` on the Organization. Managing pools and issuing enrolment
tokens require `worker_pool.manage` there.

1. Create a pool with `POST /v1/worker-pools` and a body such as
   `{"display_name":"West Coast","sandbox_provider":"exe.dev"}`.
   The slug defaults to `west-coast`. List pools with `GET /v1/worker-pools`
   or read one with `GET /v1/worker-pools/{worker_pool_id}`. A `PATCH` to
   the same URL changes the display name. The slug and provider stay fixed.
2. Set `orchestration.worker_pool` to the pool's `wpl_…` ID as a JSON string.
   For a Project, use
   `PUT /v1/settings/orchestration.worker_pool?workspace_id=…&project_id=…`
   with `{"value":"wpl_…","expected_version":0}` for the first value.
   A Workspace or Organization can supply the inherited default. The change
   requires `worker_pool.manage` at that level and an active pool in the
   same Organization.
3. Issue one token per worker with
   `POST /v1/worker-pools/{worker_pool_id}/enrolments` (no body).
   Give the returned `token` to that worker once.
4. The worker posts `{"token":"iwe_…"}` to `/v1/worker/enrolments/redeem`.
   The token identifies the Organization and pool. Redemption creates a
   distinct `worker` workload and returns its `worker_pool_id`, principal,
   credential, expiry, and bearer `workload_token`. IAM stores the pool ID in
   `pool` on both the token and the workload. Other workers keep their credentials.
5. The worker sends its current bearer token to
   `POST /v1/worker/credentials/renew` (no body). Rotation and the five-minute
   grace period follow the same rules as for runtime agents. Each component
   can redeem and renew only through its own endpoints.

`POST /v1/worker-pools/{worker_pool_id}/archive` suspends the pool's workers
and revokes their credentials in the same transaction. Archived pools appear
in lists with `?include_archived=true` and cannot issue or redeem tokens.
`POST /v1/worker-pools/{worker_pool_id}/restore` makes the pool available
again. Workers must enrol again.

`ivaldi worker` does steps 4 and 5 itself. See [running workers](../self-hosting/workers.md).

### Worker heartbeat and inbox

After enrolment, send the workload credential on both [runner channel](../adr/0020-runner-channel.md)
requests. The principal on the credential selects the inbox.

- `POST /v1/runner/heartbeat` takes `worker_version` and `contracts`, a map from
  message type to the positive integer versions the worker can handle.
  Each heartbeat replaces the previous map. An empty map advertises no handlers.
  Use `data.heartbeat_interval_seconds` and `data.inbox_wait_seconds` from
  the response to schedule heartbeats and polls.
- `GET /v1/runner/inbox?after=0&wait=25s` returns up to 100 messages in
  sequence order. The wait defaults to 25 seconds and is capped there.
  Use `wait=0s` for an immediate read. Poll again after an empty response.

Start at zero and keep the last handled sequence for this principal. Sending
it as `after` acknowledges supported messages through that sequence.
`ivaldi worker` keeps it in memory. After a restart it polls from zero, which
returns only what it had not acknowledged. It also acknowledges a message whose
handler failed, so one bad message cannot block the rest; a handler retries
what is worth retrying. A cursor beyond the last issued sequence returns 422. Handle
redelivery by message ID.

A write requires an advertised type and version, a JSON body of at most
64 KiB and a future expiry. If a downgrade removes support, polls and
acknowledgements skip the affected messages so other commands can proceed.
When support returns, each unexpired held message gets a new sequence at the
tail of the inbox. Its ID and expiry stay the same.

## Runtime agent enrolment

`POST /v1/clusters/{cluster_id}/enrolments` asks for an enrolment token with a
chosen method and requires `cluster.manage` on the Organization. Its response
also carries `install`: the control plane's URL, the runtime agent chart and its
version, and the credential methods this control plane accepts. The web
onboarding guide uses it so its commands cannot drift from the release.

`POST /v1/runtime-agent/enrolments/redeem` is public; the enrolment token is the
credential. Redeem:

1. locks and validates the enrolment token;
2. locks the Cluster;
3. creates a `runtime_agent` workload principal;
4. refuses an identity that already serves another active Cluster
   (`409 identity_in_use`), recording the refusal on the Cluster being
   enrolled and auditing it; otherwise revokes the Organization's previous
   credential for the same certificate or service-account identity;
5. redeems the token;
6. suspends the Cluster's previous workload and revokes its credentials;
7. sets `clusters.runtime_agent_principal_id`;
8. records events and audit in one transaction.

The response names the Cluster and the Organization, and returns the credential,
its expiry, and a bearer token when the method is `bearer`.

A certificate or service-account identity names one live workload, so enrolling
it for a second active Cluster is refused rather than silently moving the runtime agent
and leaving the first Cluster naming a credential that no longer works. The
operator either archives the other Cluster or installs this runtime agent with another
identity.

## Runtime agent renewal

`POST /v1/runtime-agent/credentials/renew` is authenticated by the current workload
credential. The workload must still be the Cluster's assigned runtime agent.

- **Bearer:** issues a new token and credential. The old credential gets a
  5-minute grace period and records `replaced_by`.
- **mTLS:** extends the existing credential's `not_after`, bounded by the
  certificate expiry. Ivaldi does not issue certificates.
- **Kubernetes:** verifies a fresh projected token and extends the existing
  credential's `not_after`. Ivaldi does not rotate Kubernetes tokens.

A client should start renewal at 50% of the TTL with ±5% jitter, and retry
while the current credential remains valid.

## Archiving a Cluster

Archiving a Cluster is refused while it has active Targets. Without them, it
suspends the runtime agent workload and revokes its credentials in the archive's
transaction, so no credential outlives the Cluster that named it. Restoring the
Cluster leaves it agentless until a new enrolment token is redeemed.

## Verification

`internal/iam/workloadauth` wraps the API-token verifier:

- `mtls:<certificate fingerprint>|<expiry>` from a verified TLS peer
  certificate → `mtls_certificate` credential.
- `iwt_…` → bearer credential by SHA-256 hash.
- `k8s:<token>` → Kubernetes OIDC verification, then
  `kubernetes_service_account` credential.
- `wkey:<assertion>` → a JWT a platform workload signed with its key
  ([ADR 0015](../adr/0015-platform-workloads.md)): its `kid` names an active
  `public_key` credential, whose stored public key verifies it. The workload
  sends it as a bearer token with `X-Ivaldi-Credential: workload-key`.
- anything else → existing API-token/access-token verifier.

Kubernetes tokens are verified through the issuer's OIDC discovery/JWKS. The
issuer must be in `runners.kubernetes_issuers`; the audience must match
`runners.kubernetes_audience`. A workload presents its projected token as a
bearer token with `X-Ivaldi-Credential: kubernetes`, so the verifier tells it
apart from an Ivaldi access token.

Configure the client CA on the API listener with `tls.client_ca_file` or
`IVALDI_TLS_CLIENT_CA_FILE`. The removed `runners.client_ca_file` and
`IVALDI_RUNNER_CLIENT_CA_FILE` settings never configured this listener.

When a proxy terminates TLS, mTLS requires the proxy to forward a verified
client certificate. Otherwise use bearer or Kubernetes identity.

## ADR 0008

Every workload step is outbound: redeem, renewal, heartbeat, assignment
polling, and reports. The control plane never reaches into a customer cluster.
Kubernetes OIDC verification is the only control-plane outbound request, and
only to an explicitly allowed issuer.
