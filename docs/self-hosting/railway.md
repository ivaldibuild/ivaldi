# Deploying Ivaldi on Railway

Railway is a supported PaaS target for self-hosted Ivaldi. This guide deploys the control plane, the optional gateway, and Railway's managed PostgreSQL and Redis as separate services in one project. The same environment-only configuration works on other PaaS providers; see [Deploying Ivaldi on a PaaS](paas.md).

The published Railway template creates this project with the variables and services described below. The template is maintained in Railway's dashboard from a working project; `deploy/railway/README.md` is the source checklist used to build and update it.

## Deploy from the template

Use the template button in the project README or Railway's Templates page. You will be asked for:

- a signing key bundle for the control plane
- the bootstrap administrator's password
- the gateway's Ed25519 private key and public key
- the control plane's public URL, or the template's own generated domain

The template generates the GitHub webhook secret. You supply the same value in the GitHub App's webhook settings.

## Deploy by hand

### 1. Create the project and data services

1. Create a Railway project.
2. Add **PostgreSQL** and **Redis** services from Railway's database templates. Keep them private: remove any public TCP proxy.
3. Note the service names (for example `Postgres` and `Redis`). The variable references below use `${{Postgres.DATABASE_URL}}` and `${{Redis.REDIS_URL}}`; check the exact variable names on the database services' Variables tabs.

### 2. Create the control plane service

Add a service named `ivaldi` from the published image:

```text
ghcr.io/ivaldibuild/ivaldi:<version>
```

Use a specific release version rather than a moving tag. The image's default command is `ivaldi serve`.

Settings:

| Setting | Value |
| --- | --- |
| Public networking | On, target port 8660 |
| Health check | `/healthz` |
| Pre-deploy command | `/usr/local/bin/ivaldi migrate up` |
| Start command | Leave empty: the image runs `ivaldi serve` |
| Replicas | 1 to start; more are safe once bootstrap has run |

Service variables:

```sh
PORT=8660
IVALDI_EXTERNAL_URL=https://<control-plane-domain>
IVALDI_AUTH_LOGIN_URL=${{IVALDI_EXTERNAL_URL}}/login
IVALDI_AUTH_WEB_CLIENT_REDIRECT_URIS=${{IVALDI_EXTERNAL_URL}}/auth/callback
IVALDI_DATABASE_URL=${{Postgres.DATABASE_URL}}
IVALDI_REDIS_URL=${{Redis.REDIS_URL}}
IVALDI_AUTH_SIGNING_KEYS=<PEM private key, one or more blocks>
IVALDI_AUTH_BUILTIN_ACCOUNTS=true
IVALDI_BOOTSTRAP_ORGANIZATION_NAME=Example
IVALDI_BOOTSTRAP_ORGANIZATION_SLUG=example
IVALDI_BOOTSTRAP_ADMIN_EMAIL=admin@example.com
IVALDI_BOOTSTRAP_ADMIN_PASSWORD=<long random password>
```

Generate the signing key with:

```sh
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out signing.pem
```

Paste the whole PEM file, including its BEGIN and END lines, into `IVALDI_AUTH_SIGNING_KEYS`. If Railway's UI mangles multiple keys or you need to rotate, put the new key first in the PEM bundle and redeploy.

The Railway-generated domain can be replaced with a custom domain. If you do, update `IVALDI_EXTERNAL_URL`; the login URL and redirect URI reference it.

The first deploy runs `ivaldi migrate up` before switching traffic to the new deployment. If the pre-deploy command fails, the deployment does not proceed; inspect its logs and fix the database URL or connectivity before retrying.

Sign in at `https://<control-plane-domain>` with the bootstrap administrator's email and password. Set up sign-in providers, GitHub, notifications, and Secret Stores as described in the self-hosting pages; put their secrets in Railway service variables using the names in [Deploying Ivaldi on a PaaS](paas.md#secrets).

Railway blocks SMTP [below its Pro plan](https://docs.railway.com/networking/outbound-networking#email-delivery), so on other plans email notifications through [Resend's API](notifications.md#resend) instead.

### 3. Create the gateway service

The gateway is optional if you do not need GitHub webhooks. Add a second service named `gateway` from the same image, with a start command:

```sh
/usr/local/bin/ivaldi gateway
```

Settings:

| Setting | Value |
| --- | --- |
| Public networking | On, target port 8663; this is the GitHub webhook domain |
| Health check | `/healthz` |
| Pre-deploy command | None |
| Replicas | 1 to start; replicas publish webhooks to the same Redis stream |
| Database | None; the gateway never connects to PostgreSQL |

Generate the gateway key pair:

```sh
openssl genpkey -algorithm ed25519 -out gateway-private.pem
openssl pkey -in gateway-private.pem -pubout -out gateway-public.pem
```

Gateway variables:

```sh
PORT=8663
IVALDI_GATEWAY_CONTROL_PLANE_URL=http://ivaldi.railway.internal:8660
IVALDI_REDIS_URL=${{Redis.REDIS_URL}}
IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY=<contents of gateway-private.pem>
IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET=<long random secret>
```

The service name `ivaldi` is the private hostname `ivaldi.railway.internal`. If you name the control plane service differently, change `IVALDI_GATEWAY_CONTROL_PLANE_URL` to match.

To serve Ivaldi's tools to agent Sessions as well, add the variables in [Deploying Ivaldi on a PaaS](paas.md#gateway).

Add the gateway's public key to the control plane service:

```sh
IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS=<contents of gateway-public.pem>
```

Redeploy the control plane after adding or rotating the key. To rotate the gateway key pair:

1. Put the new public key first in `IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS` (or add a second PEM block beside the old key) and redeploy the control plane.
2. Replace `IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY` on the gateway with the new private key and redeploy the gateway.
3. Remove the old public key from the control plane and redeploy it.

### 4. Configure GitHub

In the GitHub App settings:

- **Callback URL**: `https://<control-plane-domain>/settings/connections/github/callback`
- **Webhook URL**: `https://<gateway-domain>/webhooks/github`
- **Webhook secret**: the value in `IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET`

The callback URL and the webhook URL are on different domains because they are served by different services. The control plane serves the web app and API; the gateway receives GitHub's webhook delivery. Set the control plane's `IVALDI_VERSION_CONTROL_GITHUB_*` variables and secrets as described in [Connecting GitHub](version-control.md); `IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY` takes the App's PEM private key directly.

After saving the App settings, open **Advanced → Recent Deliveries** in GitHub and confirm the ping was answered with `202`. A delivery for an installation no Organization has connected gets `404`.

## Operations

- **Upgrade**: change both services' image tag to the new release version and redeploy. The control plane's pre-deploy command applies the new image's migrations before traffic moves. The gateway has no migrations.
- **Backups**: Railway's PostgreSQL and Redis backups are your data backup. Also back up `IVALDI_AUTH_SIGNING_KEYS` and any key-encryption key; without them the database cannot be verified or decrypted.
- **Secret rotation**: after replacing a value in Railway, redeploy the service that reads it if Railway does not do so automatically. See the rotation guidance in the PaaS page.
- **Custom domains**: add the domain to the control plane or gateway service and update `IVALDI_EXTERNAL_URL` for the control plane. The gateway's domain only appears in the GitHub webhook URL.

## Building and publishing the Railway template

Railway templates are created and published in Railway's dashboard from a working project; Railway does not read a checked-in `template.json`, and `railway.toml` / `railway.json` Config as Code is deprecated. `deploy/railway/README.md` records the exact service settings, variables, and verification steps for the template. After changing the template, deploy it into a fresh Railway project and verify the checks there before publishing the new template version.
