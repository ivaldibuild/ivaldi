# Installing Ivaldi on Kubernetes

The `ivaldi` Helm chart installs the control plane, which serves the API and the web app on one origin ([ADR 0016](../adr/0016-control-plane-serves-the-web-app.md)), and optionally the integration gateway, which receives GitHub's webhooks and serves Ivaldi's tools to agent Sessions. Clusters Ivaldi deploys *to* run the runtime agent, which has its own chart ([The Kubernetes runtime agent](kubernetes-agent.md)).

For a PaaS such as Railway, where configuration and secrets come from environment variables instead of mounted files, see [Deploying Ivaldi on a PaaS](paas.md).

| What | Where |
| --- | --- |
| Chart | `oci://ghcr.io/ivaldibuild/charts/ivaldi --version X.Y.Z` |
| Image | `ghcr.io/ivaldibuild/ivaldi:X.Y.Z` |

Both come from one release, `ivaldi/vX.Y.Z` (see [Releasing Ivaldi](../releases/README.md)): the chart's `version` and `appVersion` are the image's tag, and the chart is published only after its image.

## What you bring

- **PostgreSQL**, with a database and a user that owns it. The chart never runs one. Each control-plane replica uses one extra connection for the runner inbox. Use a direct PostgreSQL connection or session pooling. PgBouncer in transaction-pooling mode cannot keep the `LISTEN` subscription.
- **Redis or Valkey**, for the event streams. The chart never runs one either.
- **A host name**, such as `ivaldi.example.com`, and TLS for it, terminated by your ingress controller, Gateway, or load balancer. Allow at least 30 seconds per request through proxies and load balancers. A worker can hold a request to `GET /v1/runner/inbox` open for 25 seconds.
- **Secrets**, created by you or by External Secrets or Sealed Secrets. The chart mounts them and never creates them, so it works the same with `helm template` and Argo CD.

## 1. Create the Secrets

The chart mounts each secret as a file, and the configuration names the file. None of them is ever a Helm value. The names below are examples; the values in step 2 refer to them.

```sh
kubectl create namespace ivaldi

# The database URL, the only secret passed as an environment variable.
kubectl -n ivaldi create secret generic ivaldi-database \
  --from-literal=url='postgres://ivaldi:<password>@postgres.example.com:5432/ivaldi?sslmode=require'

# The key that signs access tokens. Keep it: replacing it signs everyone out.
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out signing.pem
kubectl -n ivaldi create secret generic ivaldi-signing-keys --from-file=signing.pem

# The first administrator's password, for a built-in account.
kubectl -n ivaldi create secret generic ivaldi-bootstrap \
  --from-literal=password="$(openssl rand -base64 18)"

# The Redis password, when Redis has one.
kubectl -n ivaldi create secret generic ivaldi-redis --from-literal=password='<password>'
```

Optional, for the features that need them:

```sh
# Secret Stores in federated mode: a separate key, never signing.pem.
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out federation.pem
kubectl -n ivaldi create secret generic ivaldi-federation --from-file=federation.pem

# Secret Stores in brokered mode: the key-encryption key.
head -c 32 /dev/urandom | base64 > kek
kubectl -n ivaldi create secret generic ivaldi-kek --from-file=kek
```

Back up the signing key and the key-encryption key with the database. Without the key-encryption key, brokered stores' minting credentials cannot be read.

## 2. Write the values

Settings go in two places. `config` is the control plane's configuration file, with its own keys ([`config.local.example.yml`](../../config.local.example.yml) and the other pages here describe them). `secrets` names the Secrets from step 1. The chart mounts them and sets the matching `*_file` keys in `config`.

```yaml
# values.yaml
externalURL: https://ivaldi.example.com

config:
  redis:
    address: valkey.example.com:6379
  bootstrap:
    organization_name: Example
    admin_email: admin@example.com

secrets:
  databaseURL: { secretName: ivaldi-database, key: url }
  signingKeys:
    - { secretName: ivaldi-signing-keys, key: signing.pem }
  adminPassword: { secretName: ivaldi-bootstrap, key: password }
  redisPassword: { secretName: ivaldi-redis, key: password }

ingress:
  enabled: true
  className: nginx
  tlsSecretName: ivaldi-tls
```

From `externalURL`, the chart sets `external_url`, `auth.login_url` (`/login`), `auth.web_client.redirect_uris` (`/auth/callback`), and the Ingress or HTTPRoute host. It also sets the listen address and port. `values.schema.json` checks every value, and the chart refuses to render without `externalURL`, `config.redis.address`, `secrets.databaseURL`, or a signing key.

Each component has its own `replicaCount`, `autoscaling`, `resources`, `extraEnv`, `service`, and scheduling settings, under `controlPlane` and `gateway`. Any number of control plane replicas may run: bootstrap takes a database lock, and each replica reads the event streams in a shared consumer group.

To expose it through Gateway API instead of an Ingress:

```yaml
httpRoute:
  enabled: true
  parentRefs:
    - name: public
      namespace: gateway-system
      sectionName: https
```

Everything goes to the control plane on port 8660, so nothing needs splitting by path ([The web app](web-app.md)).

## 3. Install

```sh
helm install ivaldi oci://ghcr.io/ivaldibuild/charts/ivaldi --version X.Y.Z \
  --namespace ivaldi -f values.yaml
```

Before the control plane starts, a pre-install Job runs `ivaldi migrate up` with the same image. The control plane then creates the Organization and its administrator from `bootstrap`, once, while the database is empty. Sign in at `externalURL` with `admin_email` and the password in `ivaldi-bootstrap`, then set up [sign-in providers](sign-in.md), [GitHub](version-control.md), [notifications](notifications.md), and [Secret Stores](secret-stores.md). Each of those pages names its configuration keys: put them under `config` and their secrets under `secrets` (`secrets.githubApp`, `secrets.signIn`, `secrets.smtpPassword`, `secrets.emailAPIKey`).

## The gateway

GitHub sends webhooks to the gateway, which calls the control plane as a platform workload ([ADR 0015](../adr/0015-platform-workloads.md)) with its own key pair:

```sh
openssl genpkey -algorithm ed25519 -out private.pem
openssl pkey -in private.pem -pubout -out public.pem
kubectl -n ivaldi create secret generic ivaldi-gateway-key --from-file=private.pem --from-file=public.pem
kubectl -n ivaldi create secret generic ivaldi-github-webhook --from-literal=secret="$(openssl rand -hex 32)"
```

```yaml
gateway:
  enabled: true
  key: { secretName: ivaldi-gateway-key }
  githubWebhookSecret: { secretName: ivaldi-github-webhook }
```

The chart gives the gateway the private key and lists the public key in the control plane's `platform.workloads`, so the two always agree. The Ingress and HTTPRoute send `/webhooks` on the same host to the gateway, so the GitHub App's webhook URL is `https://ivaldi.example.com/webhooks/github`, and its webhook secret is the value in `ivaldi-github-webhook`.

The gateway also serves [Ivaldi's tools](workers.md#ivaldis-tools) to agent Sessions, once you turn that on:

```yaml
config:
  gateway:
    mcp: { enabled: true }
```

The Ingress and HTTPRoute then send `/mcp` to the gateway too. A gateway that serves only the tools needs no webhook secret: set `config.gateway.webhooks.enabled: false`.

## Runtime agents in the same cluster

A runtime agent that authenticates with a projected service-account token needs the control plane to trust the cluster's OIDC issuer:

```yaml
config:
  runners:
    kubernetes_issuers: [https://oidc.eks.eu-west-2.amazonaws.com/id/EXAMPLE]
```

`kubectl get --raw /.well-known/openid-configuration` prints a cluster's issuer. Install the runtime agent with the commands the web app's cluster guide writes.

## Workers

Workers run agent Sessions, and usually run outside this cluster. The chart does not install them. See [Running workers](workers.md).

## Upgrading

```sh
helm upgrade ivaldi oci://ghcr.io/ivaldibuild/charts/ivaldi --version X.Y.Z \
  --namespace ivaldi -f values.yaml
```

The pre-upgrade Job applies the new image's migrations before any pod rolls. Migrations follow expand/contract, so the pods still running the previous release keep working against the new schema ([Releasing Ivaldi](../releases/README.md#upgrading-a-deployment)). A failed Job stays for its logs (`kubectl -n ivaldi logs job/ivaldi-migrate`), and the upgrade stops before the Deployment changes.

To run migrations yourself, such as from a pipeline that gates on them, set `migrations.enabled: false` and run `ivaldi migrate up` with the new image first. Under Argo CD, the Job runs as a `PreSync` hook.

A changed `config` rolls the pods. A changed Secret does not, so after rotating one, restart the pods that read it:

```sh
kubectl -n ivaldi rollout restart deployment/ivaldi deployment/ivaldi-gateway
```

To rotate the signing key without signing anyone out, add the new key first in `secrets.signingKeys`, then remove the old one once its tokens have expired (`auth.refresh_token_ttl`, 30 days by default).

## Mirrors and air gaps

```sh
helm pull oci://ghcr.io/ivaldibuild/charts/ivaldi --version X.Y.Z
helm push ivaldi-X.Y.Z.tgz oci://registry.example.com/charts
crane copy ghcr.io/ivaldibuild/ivaldi:X.Y.Z registry.example.com/ivaldi:X.Y.Z
```

Then install with `--set image.repository=registry.example.com/ivaldi`.
