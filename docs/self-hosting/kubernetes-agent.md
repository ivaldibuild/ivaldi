# The Kubernetes runtime agent

Each Kubernetes cluster Ivaldi deploys to runs one runtime agent, `ivaldi-k8s-agent`, installed with the `ivaldi-k8s-agent` Helm chart. The web app's cluster onboarding guide writes the chart's values and install commands for you; this page covers where the chart and image come from and what a self-hosted installation can change.

## Where they are published

The **Release** workflow publishes both from one tag, `ivaldi-k8s-agent/vX.Y.Z` (see [Releasing Ivaldi](../releases/README.md)):

| What | Where |
| --- | --- |
| Runtime agent image | `ghcr.io/ivaldibuild/ivaldi-k8s-agent:X.Y.Z` |
| Runtime agent chart | `oci://ghcr.io/ivaldibuild/charts/ivaldi-k8s-agent --version X.Y.Z` |

The chart's `version` and `appVersion` are the image's tag, and an image tag is the version with any `+` (SemVer build metadata) written as `_`, since an image tag cannot contain `+`. Commits on `main` also publish `:sha-<full>` images, which are what a release promotes; they are not installation targets.

The runtime agent is released on its own schedule, so its version is not the control plane's. The control plane's onboarding guide offers the chart version pinned in `deploy/helm/ivaldi-k8s-agent/version.txt`, the runtime agent release the control plane was tested against, unless `runners.agent_chart_version` says otherwise. A chart version is never overwritten, and the chart is published only after its image.

## Mirrors and air gaps

A cluster that cannot pull from ghcr.io needs both copied to a registry it can reach:

```sh
helm pull oci://ghcr.io/ivaldibuild/charts/ivaldi-k8s-agent --version <version>
helm push ivaldi-k8s-agent-<version>.tgz oci://registry.example.com/charts
crane copy ghcr.io/ivaldibuild/ivaldi-k8s-agent:<version> registry.example.com/ivaldi-k8s-agent:<version>
```

Then point the control plane at the chart, so the guide's commands use it:

```yaml
runners:
  agent_chart: oci://registry.example.com/charts/ivaldi-k8s-agent
```

and install with `--set image.repository=registry.example.com/ivaldi-k8s-agent`.

The runtime agent pulls charts over HTTPS. For local development against a registry without TLS, such as `registry:2` beside a kind cluster, name its host in `registry.plainHTTPHosts` (for example `--set 'registry.plainHTTPHosts={registry:5000}'`). Nothing else uses plain HTTP, and the nodes pull images through their own container runtime's registry configuration.

Setting up a Helm chart repository securely, from ChartMuseum to the runtime agent's access, is in [Helm chart repositories](chart-repositories.md). A registry or Helm chart repository with a private CA, such as a self-hosted ChartMuseum, needs that CA. Put the PEM bundle in a ConfigMap in the runtime agent's namespace and name it in `registry.caBundle`:

```sh
kubectl -n ivaldi-system create configmap chart-repository-ca --from-file=ca.crt=./ca.pem
helm upgrade ivaldi-k8s-agent … --set registry.caBundle.configMap=chart-repository-ca
```

`registry.caBundle.key` names another key when the bundle is not under `ca.crt`. The runtime agent trusts these CAs as well as the system's, for OCI registries and chart repositories alike, and reads them when it starts, so restart it (`kubectl -n ivaldi-system rollout restart deployment/ivaldi-k8s-agent`) after changing the ConfigMap. Credentials for a chart repository go in the pull Secret (`registry.pullSecret`) under its host, as for an OCI registry: `kubectl create secret docker-registry … --docker-server=charts.example.com --docker-username=… --docker-password=…`.

The onboarding guide asks for both in its second step. When charts come from hosts that need a login, such as a ChartMuseum with basic auth, it lists the hosts, and its install commands prompt for each username and password and create one pull Secret, `ivaldi-registry`, with an entry per host. When their certificates are signed by a private CA, it creates the `ivaldi-registry-ca` ConfigMap from `ca.pem`. Its `values.yaml` names whichever it created. The runtime agent holds one pull Secret, so to add a host later, recreate that Secret with every host's entry.

Re-enrolling a Cluster's runtime agent from its page only swaps the token: it mints one for the method the runtime agent authenticates with, and its commands put the token in the enrolment Secret and restart the Deployment, since a running runtime agent reads the token only when it starts. The chart's values stay as installed. To change them, choose **Change its settings**, which writes a new `values.yaml` and a `helm upgrade` that replaces the installed values, so add back anything you set by hand.

## For a fork: package settings

A new ghcr.io package is private and unlinked. After the first publish, once, by hand, in the organization's package settings:

- make `ivaldi-k8s-agent` and `charts/ivaldi-k8s-agent` public, so clusters can pull them without credentials;
- link `charts/ivaldi-k8s-agent` to the repository. The image links itself through its `org.opencontainers.image.source` label.
