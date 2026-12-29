# Deploying Ivaldi on a PaaS

Ivaldi's release image runs on a platform-as-a-service as it does on Kubernetes: one image, different subcommands. A PaaS deployment is configured entirely with environment variables, because platforms inject configuration and secrets that way rather than mounting files.

This page describes the platform-neutral deployment. For Railway, see [Deploying Ivaldi on Railway](railway.md).

## What you bring

- **PostgreSQL**, with a database and a user that owns it. Platforms usually provide this as a managed service. Each control-plane replica uses one extra connection for the runner inbox. Use a direct PostgreSQL connection or session pooling. PgBouncer in transaction-pooling mode cannot keep the `LISTEN` subscription.
- **Redis or Valkey**, for the event streams, usually as a managed service with a `redis://` or `rediss://` connection URL.
- **A public host name and TLS**, terminated by the platform. The control plane listens on plain HTTP and trusts the platform's proxy. Allow at least 30 seconds per request through proxies and load balancers. A worker can hold a request to `GET /v1/runner/inbox` open for 25 seconds.
- **Secrets**, stored in the platform's secret manager and injected as environment variables.

The image needs no writable filesystem, no volumes, and no sidecar. All state is in PostgreSQL and Redis; the web app is embedded in the image.

## Services

A complete deployment has two services when GitHub webhooks are needed:

| Service | Command | Listens on | Public | Purpose |
| --- | --- | --- | --- | --- |
| Control plane | `ivaldi serve` | 8660, `/healthz` | Yes | API, web app, sign-in, migrations, and the relay and consumers |
| Gateway | `ivaldi gateway` | 8663, `/healthz` | Yes, for GitHub webhooks and workers | Receives GitHub webhooks and publishes them to Redis. Serves Ivaldi's tools to agent Sessions |

The gateway is optional if you do not connect GitHub or run agent Sessions. It reaches the control plane over the platform's private network; the control plane does not need to call the gateway.

## Configuration

Everything can be set with environment variables. No config file is required.

### Control plane

Required:

| Variable | Value |
| --- | --- |
| `IVALDI_EXTERNAL_URL` | The control plane's public HTTPS origin, such as `https://ivaldi.example.com`, with no path |
| `IVALDI_AUTH_LOGIN_URL` | `<external URL>/login` |
| `IVALDI_AUTH_WEB_CLIENT_REDIRECT_URIS` | `<external URL>/auth/callback` |
| `IVALDI_DATABASE_URL` | PostgreSQL URL, such as a managed database's connection string |
| `IVALDI_REDIS_URL` | `redis://` or `rediss://` connection URL. A `rediss://` URL turns TLS on |
| `IVALDI_AUTH_SIGNING_KEYS` | One or more PEM private keys in one bundle; the first signs and all verify |

For a first install with built-in accounts:

| Variable | Value |
| --- | --- |
| `IVALDI_AUTH_BUILTIN_ACCOUNTS` | `true` |
| `IVALDI_BOOTSTRAP_ORGANIZATION_NAME` | The first Organization's name |
| `IVALDI_BOOTSTRAP_ORGANIZATION_SLUG` | Its address, optional; derived from the name when unset |
| `IVALDI_BOOTSTRAP_ADMIN_EMAIL` | The first administrator's email |
| `IVALDI_BOOTSTRAP_ADMIN_PASSWORD` | The password for that administrator's built-in account, used once |

Other settings use the same environment variables as the Kubernetes deployment. See [sign-in](sign-in.md), [version control](version-control.md), [notifications](notifications.md), and [Secret Stores](secret-stores.md).

A platform that sets `PORT` should have its service target port set to `8660`, or a plain `PORT=8660` service variable set so health checks and routing use it. Alternatively set `IVALDI_PORT` to the platform's port.

### Gateway

| Variable | Value |
| --- | --- |
| `IVALDI_GATEWAY_CONTROL_PLANE_URL` | The control plane's private address, such as `http://ivaldi.internal:8660` |
| `IVALDI_REDIS_URL` | The same Redis connection URL as the control plane |
| `IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY` | The gateway's PEM Ed25519 or ECDSA P-256 private key |
| `IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET` | The GitHub App's webhook secret, the same value configured in the GitHub App |

Set `PORT=8663` or point the platform's target port at 8663.

The control plane must trust the gateway's public key:

```sh
IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS="$(cat gateway-public-key.pem)"
```

The gateway has its own public domain. GitHub sends webhooks to `https://<gateway-domain>/webhooks/github`; the GitHub App's callback and sign-in URLs stay on the control plane domain.

To serve [Ivaldi's tools](workers.md#ivaldis-tools) to agent Sessions, set these. The gateway's domain differs from the control plane's, so all three processes must name the same address:

| Process | Variable | Value |
| --- | --- | --- |
| Gateway | `IVALDI_GATEWAY_MCP_ENABLED` | `true` |
| Gateway | `IVALDI_EXTERNAL_URL` | The control plane's public URL, the same value as on the control plane |
| Gateway | `IVALDI_GATEWAY_MCP_RESOURCE` | `https://<gateway-domain>/mcp` |
| Control plane | `IVALDI_AUTH_SESSION_TOKEN_AUDIENCES` | `https://<gateway-domain>/mcp` |
| Worker | `IVALDI_WORKER_MCP_URL` | `https://<gateway-domain>/mcp` |

## Secrets

Every secret can be given either as an environment variable value or as a file path with a `_FILE` suffix. Setting both is an error.

| Secret | Value variable | File variable |
| --- | --- | --- |
| Database URL | `IVALDI_DATABASE_URL` | — |
| API signing keys | `IVALDI_AUTH_SIGNING_KEYS` (PEM bundle) | `IVALDI_AUTH_SIGNING_KEY_FILES` |
| Federation signing keys | `IVALDI_SECRET_STORES_FEDERATION_SIGNING_KEYS` | `IVALDI_SECRET_STORES_FEDERATION_SIGNING_KEY_FILES` |
| Redis password | `IVALDI_REDIS_PASSWORD` | `IVALDI_REDIS_PASSWORD_FILE` |
| Redis CA | `IVALDI_REDIS_CA` | `IVALDI_REDIS_CA_FILE` |
| Bootstrap admin password | `IVALDI_BOOTSTRAP_ADMIN_PASSWORD` | `IVALDI_BOOTSTRAP_ADMIN_PASSWORD_FILE` |
| Key-encryption key | `IVALDI_ENCRYPTION_LOCAL_KEY` | `IVALDI_ENCRYPTION_LOCAL_KEY_FILE` |
| Vault token | `IVALDI_ENCRYPTION_VAULT_TOKEN` | `IVALDI_ENCRYPTION_VAULT_TOKEN_FILE` |
| GitHub App private key | `IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY` | `IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY_FILE` |
| GitHub App client secret | `IVALDI_VERSION_CONTROL_GITHUB_CLIENT_SECRET` | `IVALDI_VERSION_CONTROL_GITHUB_CLIENT_SECRET_FILE` |
| SMTP password | `IVALDI_NOTIFICATIONS_EMAIL_PASSWORD` | `IVALDI_NOTIFICATIONS_EMAIL_PASSWORD_FILE` |
| Email API key (Resend) | `IVALDI_NOTIFICATIONS_EMAIL_API_KEY` | `IVALDI_NOTIFICATIONS_EMAIL_API_KEY_FILE` |
| Gateway private key | `IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY` | `IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY_FILE` |
| GitHub webhook secret | `IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET` | `IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET_FILE` |

Secrets are never read from a YAML file, and the binary redacts them in logs. Keep backups of the API signing keys and key-encryption key with the database: without them tokens stop verifying and brokered Secret Stores' credentials cannot be read.

To rotate signing keys, put a new PEM block first in `IVALDI_AUTH_SIGNING_KEYS` (or a new file first in the file list), restart, then remove the old key once the tokens it signed have expired.

## Migrations

Run migrations before the new release receives traffic. On platforms with a release or pre-deploy phase, run:

```sh
ivaldi migrate up
```

Use the same image and `IVALDI_DATABASE_URL` as the control plane. The gateway does not access the database.

On a single-replica installation without a pre-deploy phase, `IVALDI_DATABASE_MIGRATE_ON_START=true` applies pending migrations before the server starts. Leave it off where several replicas start together, and run the migrations as a separate step instead.

Migrations follow expand/contract, so old pods keep working against the new schema during a rolling upgrade. See [Releasing Ivaldi](../releases/README.md#upgrading-a-deployment).

## Upgrades and operations

- Deploy a new image tag and let the platform roll it. The version in the chart, image tag, and release notes should match.
- A changed environment variable usually restarts or redeploys the service on a PaaS. Changing a secret stored outside the platform, such as a file, requires a restart to take effect.
- Set the platform health check to `/healthz` on the service's listening port.
- Back up PostgreSQL and Redis, and keep the signing and key-encryption keys in a secret manager with the ability to restore them.
- The control plane starts in self-hosted mode by default. Do not set `IVALDI_DEPLOYMENT_MODE=cloud` unless you are running Ivaldi's managed cloud.
