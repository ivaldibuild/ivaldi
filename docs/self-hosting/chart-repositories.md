# Helm chart repositories

An Application's chart can live in a classic Helm chart repository, a server that publishes an `index.yaml` and serves chart archives, rather than in an OCI registry. This page sets one up securely, using ChartMuseum as the example; Artifactory, Nexus, and Harbor's chart repositories work the same way as long as they take basic auth ([design](../design/helm-http-repositories.md)).

Two things talk to the repository, and the control plane is neither:

- **CI writes.** It packages the chart, uploads it, and tells Ivaldi the archive's digest and version ([CI releases](ci-releases.md#charts-in-a-helm-chart-repository)).
- **Each Cluster's runtime agent reads.** When it applies a Deployment, it fetches `index.yaml` and the chart's archive with its own credentials, from inside your cluster.

Ivaldi never holds the repository's credentials and never moves or copies charts.

## What Ivaldi checks whatever the repository allows

These hold even if someone can write to the repository or tamper with its index:

- **The archive must be the one released.** A Release pins each chart by the SHA-256 of its archive. The runtime agent finds the archive through `index.yaml` by the chart's name and exact version, downloads it, and refuses it unless its digest matches. A version republished with other contents fails the Deployment, naming both digests, and the cluster keeps running what it had.
- **Credentials go only to the repository's host.** They are sent only to the host and port in the Registry's address. An archive URL in the index that points elsewhere, such as a CDN, is fetched without them, and a redirect to another host drops them.
- **No plain HTTP.** The runtime agent fetches over HTTPS only, unless a host is listed in the runtime agent chart's `registry.plainHTTPHosts`, which is for local development. A redirect cannot downgrade to plain HTTP either.
- **Bounded downloads.** The index and each archive are capped at 32 MiB.

What they do not cover is who can read your charts and who can publish new versions. The rest of this page is about those.

## Set up ChartMuseum

Serve HTTPS, require a login, and refuse overwrites and deletes:

```sh
docker run -d -p 443:8443 \
  -e PORT=8443 \
  -e STORAGE=local -e STORAGE_LOCAL_ROOTDIR=/charts \
  -e TLS_CERT=/tls/tls.crt -e TLS_KEY=/tls/tls.key \
  -e BASIC_AUTH_USER=ivaldi -e BASIC_AUTH_PASS="$CHARTMUSEUM_PASSWORD" \
  -e DISABLE_FORCE_OVERWRITE=true \
  -e DISABLE_DELETE=true \
  -v /srv/charts:/charts -v /srv/tls:/tls:ro \
  ghcr.io/helm/chartmuseum:v0.16.3
```

- **TLS.** `TLS_CERT` and `TLS_KEY` make ChartMuseum serve HTTPS itself. TLS terminated at a load balancer or ingress in front of it works as well. If a private CA signed the certificate, the runtime agent needs that CA ([below](#give-clusters-access)).
- **Basic auth.** With `BASIC_AUTH_USER` and `BASIC_AUTH_PASS` set, every route needs the login, reads included. Keep it that way unless the charts are meant to be public. `AUTH_ANONYMOUS_GET=true` lets anyone read while still requiring the login to upload, and the runtime agent then needs no credentials.
- **Overwrites and deletes.** ChartMuseum refuses to replace an existing version unless asked with `?force`; `DISABLE_FORCE_OVERWRITE=true` refuses that too, and `DISABLE_DELETE=true` turns off `DELETE /api/charts/<name>/<version>`. A Deployment, including a rollback, fails when its chart version is gone or was changed, so keep every version you may roll back to.

ChartMuseum has one basic-auth login, so CI and the runtime agents share it, and a cluster that can read charts could also upload them. If that matters, give the runtime agents a login that can only read through something in front of ChartMuseum, such as a reverse proxy that accepts a separate read-only login and allows only `GET`. ChartMuseum's bearer tokens can separate pull from push, but the runtime agent does not send bearer tokens ([not supported yet](#not-supported-yet)).

With `DEPTH=0`, the default, the repository's address is the server's root: the index is `https://charts.example.com/index.yaml` and uploads go to `https://charts.example.com/api/charts`. With multitenancy (`DEPTH` 1 or more), each repository has its own path, such as `https://charts.example.com/acme`, and uploads go to `/api/acme/charts`.

## Add the Registry

Under **Registries** in the web app, choose **Add registry**, the kind **Helm chart repository**, and the repository's address: the one you would give `helm repo add`, without credentials, such as `https://charts.example.com` or `https://charts.example.com/acme`. The runtime agent reads `<address>/index.yaml`. Adding and changing Registries needs `registry.manage` on the Workspace.

A `helm_chart` artifact that comes from it names this Registry, and its published name is the address without its scheme followed by the chart's name, such as `charts.example.com/api`. The Registries page lists, under each chart repository, the Clusters serving the Workspace whose runtime agents cannot fetch from one yet; a Deployment to them is refused until they can.

Changing the address later changes where every Release's chart is fetched from, the older ones too. The digest check still applies, so the new address must serve the same archives.

## Give clusters access

The runtime agent reads basic-auth credentials from one docker-config pull Secret in its namespace, named in the runtime agent chart's `registry.pullSecret`, by the repository's host. A private CA goes in a ConfigMap named in `registry.caBundle.configMap`.

**A new cluster.** In the cluster guide's second step, tick **Some need a login** and list the repository's host, and tick **Their certificates are signed by a private CA** if one did. The install commands prompt for the username and password, so they never reach your shell's history, create the `ivaldi-registry` Secret and the `ivaldi-registry-ca` ConfigMap, and name them in `values.yaml`.

**A cluster already running.** Create the Secret, using the host exactly as it appears in the Registry's address, with its port if it has one:

```sh
kubectl -n ivaldi-system create secret docker-registry ivaldi-registry \
  --docker-server=charts.example.com \
  --docker-username=ivaldi --docker-password="$CHARTMUSEUM_PASSWORD"
```

For a private CA, put its PEM bundle in a ConfigMap:

```sh
kubectl -n ivaldi-system create configmap ivaldi-registry-ca --from-file=ca.crt=./ca.pem
```

Then add them to the values the runtime agent was installed with, keeping everything else, and upgrade it:

```yaml
registry:
  pullSecret: ivaldi-registry
  caBundle:
    configMap: ivaldi-registry-ca
```

```sh
helm upgrade ivaldi-k8s-agent <chart> -n ivaldi-system -f values.yaml
```

The runtime agent can hold only one pull Secret. If it also fetches charts from a private OCI registry, both hosts' entries go in the same Secret; the cluster guide builds one with an entry per host. Container images are not affected: nodes pull them with their own credentials. See [the Kubernetes runtime agent](kubernetes-agent.md) for the chart's other settings.

## Upload from CI

Store the login as a masked CI secret and push the chart before creating the Release:

```sh
helm package ./charts/api -d dist
curl --fail -u "$CHARTMUSEUM_USER:$CHARTMUSEUM_PASSWORD" \
  --data-binary @dist/api-1.2.3.tgz https://charts.example.com/api/charts
ivaldictl release create --app "$APP" --artifact chart=dist/api-1.2.3.tgz --publish
```

`ivaldictl` uploads nothing. It hashes the archive and reads the chart's version, which is how the Release pins exactly what CI uploaded. See [CI releases](ci-releases.md#charts-in-a-helm-chart-repository).

## Change the password

1. Set the new password in ChartMuseum and in CI.
2. Replace each cluster's pull Secret, recreating it with every host's entry if it holds more than one:

   ```sh
   kubectl -n ivaldi-system create secret docker-registry ivaldi-registry \
     --docker-server=charts.example.com \
     --docker-username=ivaldi --docker-password="$NEW_PASSWORD" \
     --dry-run=client -o yaml | kubectl apply -f -
   ```

The runtime agent reads the Secret on every fetch, so it needs no restart. Deployments applied between the two steps fail with the repository's `401` and can be requested again.

Re-enrolling a runtime agent does not touch its pull Secret or CA. Reinstalling it through **Change its settings** writes new values, so tick the same chart source options again.

## When a Deployment fails

The reason is on the Deployment.

| Reason | What to do |
|---|---|
| `… answered 401 Unauthorized: check the credentials for charts.example.com in the registry pull Secret` | The Secret has no entry for that host, the wrong login, or `registry.pullSecret` is not set. The host must match the Registry's address exactly, port included. |
| `… uses plain HTTP; add … to registry.plainHTTPHosts` | Serve the repository over HTTPS. |
| `could not fetch …` with a certificate error | The repository's certificate is signed by a CA the runtime agent does not trust. Set `registry.caBundle.configMap`, and restart the runtime agent after changing the ConfigMap, since it reads the CA when it starts. |
| `chart api 1.2.3 is not in …` | The version was never uploaded, or was deleted. |
| `… has digest sha256:…, but the Release pins sha256:…` | The version was republished with other contents. Release the new archive as a new version. |

## Not supported yet

- **Bearer tokens.** The runtime agent sends only basic auth, so repositories that need `Authorization: Bearer`, such as ChartMuseum's token auth or Artifactory access tokens, cannot be read yet.
- **Client certificates.** ChartMuseum can require them (`TLS_CA_CERT`), but the runtime agent does not present one.
- **Chart signatures.** Helm's `.prov` provenance files are not verified. The digest pinned in each Release is what guarantees the chart.
