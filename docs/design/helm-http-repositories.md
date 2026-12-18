# Helm HTTP chart repositories

- Status: Accepted and built: the runtime agent (with the CA bundle), the control plane, the CLI, the web app (with the runtime agent warning), and the end-to-end test
- Date: 2026-12-18
- Related: [delivery data model](delivery-data-model.md), [Kubernetes runtime agent](k8s-agent.md), [ADR 0001](../adr/0001-deployment-topology.md), [ADR 0004](../adr/0004-credentials-and-keys.md), [ADR 0006](../adr/0006-release-and-delivery-tracking.md), [ADR 0008](../adr/0008-reaching-customer-systems.md)

This document designs support for Helm charts kept in a classic HTTP chart repository: a server that publishes an `index.yaml` and serves chart archives (`.tgz`) over HTTP, such as ChartMuseum, Artifactory or Nexus Helm repositories, Harbor's legacy chart repositories, or a static site on GitHub Pages or S3. Today an Application's `helm_chart` artifact must live in an OCI registry. That is the only kind `delivery.Registry` accepts (`RegistryOCI`), and the only way the runtime agent fetches a chart (`internal/deploy/helm/fetch.go`). The [delivery data model](delivery-data-model.md#open-questions) leaves "classic Helm HTTP repositories" as an open question. This document answers it.

What does not change: a Release still pins every artifact by digest, the runtime agent still fetches the chart itself and refuses one whose bytes differ from the pin, Ivaldi still never moves or mirrors artifacts, and container images stay OCI-only.

## Decisions this design is built on

- **The digest is the archive's SHA-256.** An HTTP repository has no content-addressed manifest, but the chart archive is a fixed sequence of bytes. A Build of a chart from an HTTP repository is identified by `sha256:<hex>` of its `.tgz`. Helm already writes this value to `index.yaml` as each entry's `digest`. So a Release pins the chart's exact bytes, as it does for OCI, and a chart version republished with different contents fails the Deployment instead of being applied.
- **The version locates the archive and the digest proves it.** The runtime agent finds the archive through the `index.yaml` entry for the Build's chart name and version, downloads it, and checks its digest. The index is only a way to find the file. If someone rewrites the index, a Deployment can fail but can never apply a different chart.
- **The Registry says which protocol to use.** A `helm_chart` artifact in an HTTP repository must name its Registry. The artifact's name alone cannot tell `charts.example.com/api` (an HTTP repository) from `ghcr.io/acme/charts/api` (OCI). OCI artifacts may still leave out their Registry, as they can today.
- **The runtime agent reports what it can fetch, and the deploy plan checks it.** Runtime agents built before this change ignore fields they do not know. Such an agent would try to pull an HTTP chart over OCI and fail with a confusing error. The runtime agent therefore reports `chart_sources` in its heartbeat, as it reports `secret_store_modes`, and the control plane refuses the Deployment at request time when the Cluster's runtime agent cannot fetch from that kind of repository.
- **Credentials keep today's shape.** Most HTTP repositories use basic auth. The runtime agent already reads basic-auth credentials by host from its docker-config pull Secret. It reuses that Secret rather than adding a second credential mechanism before anyone needs one.

## Registries

`RegistryKind` gains `helm_http`:

```go
const (
	RegistryOCI      RegistryKind = "oci"
	RegistryHelmHTTP RegistryKind = "helm_http"
)
```

- `url` is the repository's base address, the one you would pass to `helm repo add`. The index is at `<url>/index.yaml`. The existing URL rules apply: `https` or `http`, no credentials, no query or fragment. A trailing `/` is removed before the URL is stored.
- `kind` cannot change after the Registry is created, as today.
- `credential_ref`, `lookup_from`, and `lookup_pool` mean the same as for OCI. Only the control plane uses them, for lookups (below). The runtime agent never reads a Registry's credential.
- The `kind` column has no CHECK constraint, so no migration is needed. The column comment changes to list both kinds.

`NewRegistry` accepts both kinds. The API's `kind` enum and its `enums_test.go`, the web app's Registry form, and the CLI pick up the new value.

## Artifacts

A `helm_chart` artifact whose Registry is a `helm_http` Registry has these rules, checked when the artifact is declared and whenever its Registry or name changes (`SetArtifactRegistry`):

- `registry_id` is required, because it is the only way to know the protocol.
- `artifact_name` is the repository URL without its scheme, then `/`, then the chart's name. For example, the chart `api` in `https://charts.example.com/acme` is `charts.example.com/acme/api`. This fits `validatePublishedName` (no scheme, no `@`), keeps Build names meaningful across the Organization, and lets the runtime agent split the name into repository and chart without guessing.
- The chart name, the last path segment, must be usable as a key in the index: a letter or digit, then letters, digits, `.`, `_`, or `-`, at most 250 characters. Helm itself does not restrict chart names further, so neither does Ivaldi.
- Only `helm_chart` artifacts may name a `helm_http` Registry. A `container_image` or `archive` artifact that names one is refused.

`delivery.CheckArtifactRegistry` holds these rules. The applications service applies it when an artifact is declared, when its Registry is set, and when its published name changes. The releases and deployments services read an artifact's Registry through a one-method `Registries` interface (`GetRegistry`), not the whole repository.

Changing an existing artifact's Registry from `oci` to `helm_http`, or the reverse, is allowed. Published Releases keep their Builds, and their assignments are built from the Registry the artifact names when the assignment is built (see [Rollbacks](#rollbacks-and-deleted-versions)). An older Build without a version cannot be fetched from a chart repository, and the deploy plan says so.

## Builds and Releases

A Build of a chart from an HTTP repository is recorded like any other:

- `digest` is `sha256:<64 lowercase hex>` of the `.tgz`, and passes `ValidateDigest` unchanged. `sha512` is refused for this kind, because `index.yaml` and Helm both use SHA-256.
- `version` is **required** for these Builds, and must be the chart's version (`Chart.yaml`'s `version`), because the runtime agent needs it to find the archive. A Build without one is refused with a message saying why. OCI Builds keep `version` optional.
- `(artifact_name, digest)` stays unique within the Organization, as today.

### Reporting from CI

`ivaldictl release create --artifact chart=sha256:…` works unchanged, with `--artifact-version chart=1.2.3` added to report a Build's version. That flag is useful for OCI charts too.

For convenience, `--artifact chart=./dist/api-1.2.3.tgz` accepts a path to a packaged chart. `ivaldictl` hashes the file and reads `Chart.yaml` from the archive for the version, so CI can run:

```sh
helm package ./charts/api -d dist
curl --data-binary @dist/api-1.2.3.tgz https://charts.example.com/api/acme/charts   # ChartMuseum's upload API, for the repository https://charts.example.com/acme
ivaldictl release create --app api --artifact chart=./dist/api-1.2.3.tgz --publish
```

The CLI never uploads anything. Publishing the chart stays the CI pipeline's job.

### Resolving versions

`delivery.TagResolver` is still `NoTagResolver` for every kind. When a registry client is added, its `helm_http` implementation resolves a "tag" (a chart version) as follows: read `<url>/index.yaml`, find the entry for the chart name and version, and return its `digest`. If the entry has no `digest`, which is optional in the index format, it downloads the archive and hashes it. This runs where `lookup_from` says: in the control plane with the Registry's credential, or not at all until data-plane lookups exist, in which case CI must report the digest, as it must for OCI today. It is a follow-up, not part of the first change.

## Assignments

`delivery.AssignmentArtifact` gains an optional `chart_repository` object, set only when the definition artifact comes from a `helm_http` Registry:

```json
"definition": {
  "artifact_id": "art_…",
  "artifact_name": "chart",
  "kind": "helm_chart",
  "build_id": "bld_…",
  "published_as": "charts.example.com/acme/api",
  "digest": "sha256:4f2a…",
  "chart_repository": {
    "kind": "helm_http",
    "url": "https://charts.example.com/acme",
    "chart": "api",
    "version": "1.2.3"
  }
}
```

When `chart_repository` is missing, the chart is OCI, so existing assignments and existing runtime agents are unaffected. `kind` is there so another protocol can be added later without changing the object's shape. `make openapi` regenerates the runtime agent's filtered client and the web app's types.

`delivery.ChartRepositoryFor` builds it from the artifact, its Registry, and the Build: the Registry's current URL, the last segment of the artifact's name as the chart, and the Build's version. The deployments service uses it both for the plan check below and where it builds `apply.Definition`, so the two cannot disagree.

### The deploy plan

The deploy plan gains a check, `chart_source_supported`, added only when the definition artifact is in a chart repository, so an OCI plan looks as it did. It fails when the chart's Build cannot be fetched from a repository (no version, or not a sha256 digest), or when the Target's Cluster does not report `helm_http` in `runtime_agent_capabilities.chart_sources` (`Cluster.ChartSources()`). A runtime agent that reports no `chart_sources` is treated as OCI-only, as one reporting no `secret_store_modes` is treated as `runtime_agent`-only. The check runs again when a Deployment awaiting approval is approved (`recheck`), like the other plan checks. The deploy sheet shows its reason. The Registries page warns about it before a Deployment is refused, as the Secret Stores page does for stores: `GET /v1/workspaces/{id}/registries/runtime-agents` (`RegistryService.ListRuntimeAgents`, under `registry.read` on the Workspace) lists the Clusters serving the Workspace's Environments (`ListServingClusters`) with their `ChartSources()` and when they last reported, and the page lists, under each chart repository and in the form adding one, the Clusters whose runtime agents have not reported or do not report `helm_http`, with the Environments whose Deployments of its charts would be refused (`chartSourceWarnings` in `registry-kinds.ts`).

## The runtime agent

### Fetching

`internal/deploy` gains a field for where the chart is published:

```go
// Artifact is a chart pinned by digest, and where to fetch it from.
type Artifact struct {
	Repository string
	Digest     string
	// HTTP is set when the chart is in a classic Helm repository; nil
	// means OCI.
	HTTP *HTTPChart
}

type HTTPChart struct {
	URL     string // the repository's base URL
	Chart   string
	Version string
}
```

`helm.deployer.fetch` chooses a fetcher based on `Artifact.HTTP`. The current OCI code moves into `fetchOCI` unchanged. A new `fetchHTTP`:

1. **Reads the index.** It fetches `<url>/index.yaml` with the request's context (the bound transport, so a stalled server gives up when the apply does). The index is capped at a configurable size, 32 MiB by default, because public indexes grow without bound. It is decoded into Helm's `repo.IndexFile` type (`helm.sh/helm/v4/pkg/repo/v1`) from memory, since that package's `LoadIndexFile` reads only from a path.
2. **Finds the entry** named `Chart` with exactly the version `Version`. A missing entry fails the Deployment with "chart api 1.2.3 is not in https://charts.example.com/acme". If the entry's `digest` is set and differs from the pin, the fetch fails before downloading.
3. **Downloads the archive** from the entry's first URL, resolved against the repository URL when it is relative (`repo.ResolveReferenceURL`). The download is capped at the same size as the index. Helm's own `archive.MaxDecompressedChartSize` (100 MiB) still limits the chart when it is loaded.
4. **Checks the digest.** It computes the SHA-256 of the downloaded bytes and fails the Deployment, naming both digests, when it differs from `Artifact.Digest`. This check, not the index, is what makes the fetch safe.
5. **Loads the chart** with `loader.LoadArchive`, as today, and checks that the chart's `name` and `version` match what was asked for. The digest already guarantees this; the check only gives a clearer error.

It never writes to disk, and it never uses Helm's repository cache or `repositories.yaml`: the root filesystem is read-only, and each apply fetches exactly what it needs.

Each `progress` report for the fetch step names the repository URL, chart, and version, never credentials.

### Credentials and transport

- **Basic auth** comes from the existing pull Secret (`registry.pullSecret`, `--registry-pull-secret`): the `auths` entry whose host matches the repository URL's host, read by `credentialsFor` as today. The chart's docs gain an example entry for a chart repository.
- **Credentials go only to the repository's host.** An archive URL in the index may point to another host, such as a CDN or GitHub Releases. Credentials are sent only when the archive's host matches the repository's host, which is Helm's default (`--pass-credentials` off). Redirects to another host lose the `Authorization` header (Go's client already does this).
- **Plain HTTP** is refused unless the repository's host is in `--plain-http-registries` (`registry.plainHTTPHosts`). That flag already means "hosts I allow without TLS" for OCI, so a `http://` Registry URL does not quietly downgrade a cluster's transport.
- **Private CAs.** Self-hosted ChartMuseum often uses a private CA. The chart gains `registry.caBundle` (a ConfigMap name and key, mounted read-only, passed as `--registry-ca-file`), added to the system pool for both OCI and HTTP fetches. It is read once at start, like `--client-ca-file`, so a changed ConfigMap takes a restart. This is the only new runtime agent setting.

### Capabilities

The heartbeat adds `chart_sources: ["oci", "helm_http"]` to the cluster-wide capabilities. The control plane stores it with the rest of `runtime_agent_capabilities` and exposes it through `Cluster` as `ChartSources()`, next to `SecretSupport()`.

## Rollbacks and deleted versions

A rollback replays an earlier Release, so its chart must still be in the repository. This is a real difference from OCI: HTTP repositories are often cleaned up by deleting old versions (ChartMuseum's `DELETE /api/charts/<name>/<version>`, or a pruned static index). Content-addressed OCI registries tend to keep pinned digests.

- A rollback whose chart version is gone fails while fetching, saying the version is not in the repository. Nothing is applied, and the Target keeps running what it had.
- A rollback whose version was republished with different bytes also fails, on the digest check. It does not apply the new contents.
- The Registry used is the one the artifact names when the assignment is built, not the one when the Release was created. The chart's name is the last segment of the artifact's name, and the address is the Registry's current URL. If a repository moves, the operator updates the Registry's URL and rollbacks to older Releases still work, as long as the new server has the same archives. The digest makes this safe.

Ivaldi does not keep copies of charts. That would make it an artifact store, which the delivery model rules out. The self-hosting docs will advise keeping every version that might be rolled back to, and turning off overwrites (`ALLOW_OVERWRITE=false`, ChartMuseum's default).

## What else changes

| Area | Change |
|---|---|
| `delivery` | `RegistryHelmHTTP`; the artifact rules above; `version` required for these Builds; `AssignmentArtifact.ChartRepository`; the `chart_source_supported` plan check; `Cluster.ChartSources()` |
| `delivery/registries`, `delivery/applications`, `delivery/releases` | The kind enum; refusal messages (the Release request already carries each Build's version) |
| `apps/cli` | `--artifact-version`; `--artifact name=./chart.tgz` hashing and reading `Chart.yaml` |
| `apps/k8s-agent` | `fetchHTTP`; `Artifact.HTTP`; `chart_sources` in the heartbeat; `--registry-ca-file` |
| `deploy/helm/ivaldi-k8s-agent` | `registry.caBundle`; `values.schema.json`; docs for a chart repository in the pull Secret |
| Web app | A Registries page (`delivery/registries`: list, add with either kind, rename or move, archive, restore; warnings about serving Clusters whose runtime agents can't fetch from a chart repository); the add-artifact form's Registry choice, checking a chart repository's naming rule as the control plane does (`registry-kinds.ts`); the plan check's label on the deploy sheet |
| Docs | [delivery data model](delivery-data-model.md) (Registries, Builds, and the open question closed); [Kubernetes runtime agent](k8s-agent.md) (fetch step 1, flags); a self-hosting page on chart repositories |
| `apps/k8s-agent/e2e` | A ChartMuseum container on the kind network, over HTTPS from a CA made for the run and with basic auth on reads, so `registry.caBundle` and the pull Secret are both exercised. A second Application on the same Target deploys the test chart from it, then a later Release that pinned the same archive is deployed after the version is republished with other bytes, expecting `failed` with the digest reason and the first image still running (`chartmuseum_test.go`) |

## Testing

- `delivery`: table tests for the artifact rules (Registry required, name prefix, chart name, kind mismatch) and for Builds without a version.
- `deployments`: the assignment carries `chart_repository` for an HTTP chart and leaves it out for OCI; the plan check refuses a Cluster whose runtime agent reports no `helm_http`.
- `internal/deploy/helm`: `fetchHTTP` against `httptest`, covering a relative and an absolute archive URL, a missing version, a mismatched index digest, a mismatched archive digest, credentials sent only to the repository's host, refused plain HTTP, and an oversized index.
- The end-to-end run above, which is the only test that proves an actual ChartMuseum works.

## Order of work

1. Runtime agent: `fetchHTTP`, `chart_sources`, and the CA bundle. This can ship first, because nothing sends it `chart_repository` yet.
2. Control plane: the Registry kind, the artifact and Build rules, the assignment field, and the plan check, then `make openapi`.
3. CLI: `--artifact-version` and the `.tgz` path form.
4. Web app and docs.
5. End-to-end test with ChartMuseum.
6. Later: `helm_http` in the `TagResolver`, when tag resolution is built for OCI.

## Open questions

- **Bearer tokens.** Some repositories, such as Artifactory with access tokens or ChartMuseum behind a bearer-auth proxy, take `Authorization: Bearer`. A docker-config entry can carry a `registrytoken`, but that field is meant for something else. Is a bearer token needed in the first version, or can it wait for the first user who asks?
- **Mutual TLS.** ChartMuseum supports client certificates. Is that needed, or is a CA bundle enough?
- **Provenance files.** Helm can verify a `.prov` signature beside the archive. Should the runtime agent verify chart signatures, for OCI and HTTP alike, as a policy a Workspace can require? That is a separate design, but it would extend `chart_repository` and the fetch step.
- **Charts from other places.** Some teams keep charts in Git rather than in a repository. That is a different artifact source (a Source and a path at a commit) and is out of scope here.
