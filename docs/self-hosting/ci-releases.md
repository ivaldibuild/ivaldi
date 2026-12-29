# Creating Releases from CI

CI records each Release of an Application with `ivaldictl release create`, carrying the Builds it just produced. On a version tag, it can publish the Release in the same call.

## Authentication

`ivaldictl` authenticates in one of two ways.

- **People sign in through their browser.** `ivaldictl auth login` opens the control plane's sign-in page and listens on a loopback port for the redirect. That is the authorization code flow with PKCE, as the `ivaldictl` OAuth client every control plane registers. The session is kept in `credentials.json` in your configuration directory, readable only by you, and refreshed when it expires. Use `--org` to pick an Organization, and `--no-browser` to print the address instead of opening it. `ivaldictl auth logout` revokes the session.
- **CI uses a service account's API token.** Pass it with `--api-token`, or set `IVALDI_API_TOKEN`. In CI (`CI` set, or GitHub Actions or GitLab CI detected), `ivaldictl` never opens a browser. Without a token, it fails at once.

`ivaldictl auth status` shows who the CLI acts as. The control plane's address comes from `--server-url`, then `IVALDI_SERVER_URL`, then `http://localhost:8660`.

## Setting up a service account

An owner or admin, signed in with `ivaldictl auth login`, creates the service account, gives it a role, and issues it a token:

```sh
# Create the service account; note its ID (prn_...)
ivaldictl service-account create --name "GitHub Actions" --description "Releases from CI" -o text

# Give it a role. Creating and publishing Releases needs release.manage and
# release.publish, which admins hold; admin can be granted on a Workspace.
ivaldictl grant create --role admin --resource <workspace ID> --principal <service account ID> -o text

# Issue a token. Its secret is shown once.
ivaldictl api-token create --service-account <service account ID> --name github-actions --expires-in 180d -o text
```

Store the secret (it starts with `ivt_`) as a CI secret. Ivaldi keeps only its SHA-256 hash and the first 12 characters, to tell tokens apart. `--expires-at` takes an RFC 3339 time instead of `--expires-in`; with neither, the token never expires.

- **Listing tokens:** `ivaldictl api-token list --service-account <id>` shows each token's prefix and expiry, never its secret.
- **Revoking a token:** `ivaldictl api-token revoke <token ID>` ends it for good.
- **Checking its roles:** `ivaldictl grant list --resource <workspace ID> --inherited -o text` lists who holds which role there, including grants on the Organization. `ivaldictl grant remove <grant ID>` takes one away.
- **Suspending the account:** `ivaldictl service-account suspend <id>` stops all of its tokens until `ivaldictl service-account reactivate <id>`.
- **The API underneath:** `POST /v1/service-accounts`, `POST /v1/service-accounts/{id}/tokens`, `POST /v1/api-tokens/{id}/revoke`, `POST /v1/grants` (with `grant.manage` on the resource), and `POST /v1/service-accounts/{id}/suspend` or `/reactivate`, with `service_account.manage` on the Organization.

A token acts with its service account's grants. The authorizer checks it like any other caller.

## The command

```sh
ivaldictl release create --app <application ID or slug> --artifact api=sha256:<digest> [--artifact chart=sha256:<digest>] [--publish]
```

- **The Application** is named by its ID or its slug. A slug is unique only within a Project, so if two Projects have an Application with the same slug, the command fails and you must give the ID.
- **Builds** are named by digest: `--artifact <artifact name>=<digest>`, once per artifact. Tags cannot be resolved to digests yet. A chart packaged with `helm package` can be named by its path instead, as below.
- **Build versions.** Each Build records a version: `--artifact-version <artifact name>=<version>` for that artifact, a packaged chart's own version, `--build-version` for all of them, or else the Release's version.
- **Build commits.** Each Build records the commit it was built from: `--artifact-commit <artifact name>=<commit>` for that artifact, or else the Release's commit (`--commit`, or the one CI detects). A digest comes from one commit only, and Ivaldi refuses a report of a known digest from another commit, so a Build that outlives the commits around it gives its own. A chart several image Builds share is one: give the commit that last changed it, which every Release carrying it agrees on.
- **Build tags.** `--artifact-tag <artifact name>=<tag>`, repeatable for each tag, records the tags pushed with that artifact's digest. They are hints, shown with the Build as reported, and never resolved. A Build keeps everything else it was first reported with, but a later report from the commit it was built from adds the tags it lacks, such as a tag pipeline on a commit a `main` push already built. CI that reuses an image for a later commit must report the commit the image was built from, such as its `org.opencontainers.image.revision` label, not its own: a report from another commit is refused. A Build holds 50 tags; past that the oldest make room. Tags that move to newer digests, such as `latest` or a branch, stay on every Build they were reported with, so report only tags that do not move, such as `sha-<commit>` and version tags.
- **What CI knows.** In GitHub Actions and GitLab CI, `ivaldictl` reads the commit, the full Git ref, and the CI run's URL from the environment:

  | Pipeline | Ref |
  |---|---|
  | GitHub Actions | `GITHUB_REF`, such as `refs/tags/v1.4.0` or `refs/pull/42/merge` |
  | GitLab CI, tag | `refs/tags/<tag>` |
  | GitLab CI, merge request | `refs/merge-requests/<iid>/head` |
  | GitLab CI, branch | `refs/heads/<branch>` |

  `--commit`, `--ref`, `--ci-provider`, and `--ci-run` override them.
- **The version.** On a version tag such as `v1.4.0`, it defaults to `1.4.0`. Elsewhere, give `--version`.
- **The Channel.** Without `--channel`, the Release joins the one Channel whose rules it meets, such as a Channel for versions without a pre-release tag, or one for `refs/pull/**`. If no Channel's rules match, or more than one does, the command fails and says why.

  Set Channels up once, outside CI, with `ivaldictl channel` (or on the Application's page). A Channel without rules admits every Release, so it overlaps every other Channel: once an Application has two, give each rules that no Release meets both of, or name the Channel each time. For example, an Application with a stable mainline and a hotfix Channel:

  ```sh
  ivaldictl channel create --application payments --name Hotfix --lifecycle <lifecycle ID> \
    --git-ref 'refs/heads/hotfix/**'
  ivaldictl channel rule add <mainline Channel ID> --git-ref refs/heads/main --git-ref 'refs/tags/v*'
  ivaldictl channel list --application payments -o text
  ```

  `--channel` takes the Channel's ID or its slug, such as `--channel hotfix`; `ivaldictl channel list` shows both. A slug is looked up among the Application's active Channels first, so the API token also needs to read the Application, as the built-in roles that can create Releases do.
- **The Application.** `release create` never creates one: `--app` must name an existing Application. A pipeline that sets its Application up too can run `ivaldictl application create --project <project ID> --name Payments --if-not-exists` every time. When an active Application already has the slug in the Project, it prints that Application as a create would and exits 0, unless it differs from what was asked: its name, or `--team`, `--source`, or `--lifecycle` when given. Then it fails and names the differences, rather than releasing into an Application set up differently. `--release-channels stable-and-prerelease` and repeatable `--artifact` flags can set up starting Channels and artifacts in the same call; with `--if-not-exists`, missing ones are created and conflicting ones fail.

## Promoting a Release

`ivaldictl release promote` deploys a published Release to the next Environments of its Lifecycle, with the Builds it already has. Nothing is rebuilt, and each Target gets its own Environment's variable values.

```sh
ivaldictl release promote <release ID> --to production -o text
```

- **Where it goes.** Without `--to`, it goes to the next Environments: the first ones for a Release deployed nowhere yet, then those of the next phase once the Release has been healthy in the phases before it. `--to` takes an Environment's slug or ID and refuses to deploy anywhere else. Use it in CI, so a job that means production fails when staging has not succeeded rather than deploying to staging.
- **Which Targets.** Every Target there that the Application is placed on, except those that already run the Release or are getting it.
- **Problems in an earlier Environment.** A Release that was healthy in staging once can go to production, even if it later became degraded, failed to deploy again, or was rolled back there. The command warns about it on standard error and goes on.
- **Approvals.** A Deployment that an [approval rule](approval-rules.md) matches waits for a person, and the command prints that it is waiting.
- **When it returns.** It returns once the Deployments are requested, without waiting for them to become healthy. Promoting again while the Release is still being deployed fails and says so.
- **Permissions.** The service account needs `deployment.create` on each Environment it promotes to, and to read the Application's Project. The admin role on the Workspace holds both.

The web app does the same with **Promote to …** on the Application's and the Release's pages, and the Release's page shows its progress through its Lifecycle. The API underneath is `GET /v1/releases/{id}/progress`, which names the next Environments and the Targets to deploy to.

## GitHub Actions

```yaml
on:
  push:
    tags: ["v*"]

jobs:
  release:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - id: build
        uses: docker/build-push-action@v6
        with:
          push: true
          tags: ghcr.io/acme/api:${{ github.ref_name }}
      - run: ivaldictl release create --app "$APP" --artifact "api=${{ steps.build.outputs.digest }}" --publish
        env:
          IVALDI_SERVER_URL: https://ivaldi.example.com
          IVALDI_API_TOKEN: ${{ secrets.IVALDI_API_TOKEN }}
          APP: payments-api
```

On a pull request, give a version and leave out `--publish`, so the Release stays a draft:

```sh
ivaldictl release create --app "$APP" --version "1.5.0-pr.${PR_NUMBER}.${GITHUB_RUN_NUMBER}" --artifact "api=$DIGEST"
```

## GitLab CI

```yaml
release:
  rules:
    - if: $CI_COMMIT_TAG =~ /^v/
  script:
    - ivaldictl release create --app "$APP" --artifact "api=$IMAGE_DIGEST" --publish
  variables:
    IVALDI_SERVER_URL: https://ivaldi.example.com
```

Set `IVALDI_API_TOKEN` as a masked CI/CD variable.

## How the chart runs the Release's image

A Release names each image by digest, and every Deployment of it runs exactly that digest. A chart that changes rarely can stay the same Build across Releases while the image changes every time; the runtime agent passes the image to the chart on each Deployment, and Helm rolls the workload when it changes.

A chart you write can read it from the values Ivaldi generates, under the artifact's name in the Application:

```yaml
# templates/deployment.yaml
image: {{ .Values.global.ivaldi.artifacts.api.image | quote }}   # ghcr.io/acme/api@sha256:…
```

`global.ivaldi.artifacts.<artifact name>` also holds `repository`, `digest`, and `version`, the Build's version, when CI gave one.

A chart that reads its image from its own values, as most published charts do, gets it from variables instead. Add a text variable to the Application for each value, with the chart's values path, binding the image:

| Variable | Values path | Value |
|---|---|---|
| `Image.Repository` | `image.repository` | `#{Ivaldi.Artifacts.api.Repository}` |
| `Image.Digest` | `image.digest` | `#{Ivaldi.Artifacts.api.Digest}` |

`#{Ivaldi.Artifacts.api.Image}` is the whole `<repository>@<digest>`. For a chart that only takes a tag, `#{Ivaldi.Artifacts.api.Version}` is the version the Build was reported with (`--artifact-version`, or the Release's version), which works only if CI pushed the image with that tag. A tag can be moved after the Release is created, and the cluster then runs another image than the one the Release names, so prefer the digest wherever the chart takes one.

A binding of an image the Release does not carry, or of the version of a Build that has none, refuses the Deployment before it is requested, naming the binding.

## Charts in a Helm chart repository

A chart kept in a classic Helm chart repository, such as ChartMuseum, rather than in an OCI registry, is fetched by its version and checked by the SHA-256 of its archive, so its Build needs both. Its artifact names a `helm_http` Registry, and its published name is the repository's address without its scheme, then the chart's name, such as `charts.example.com/acme/api` ([design](../design/helm-http-repositories.md)).

Give the packaged chart's path, and `ivaldictl` hashes the archive and reads the chart's version from its `Chart.yaml`:

```sh
helm package ./charts/api -d dist
curl --fail --data-binary @dist/api-1.2.3.tgz -u "$CHARTMUSEUM_USER:$CHARTMUSEUM_PASSWORD" \
  https://charts.example.com/api/acme/charts
ivaldictl release create --app "$APP" --artifact chart=dist/api-1.2.3.tgz --artifact "api=$IMAGE_DIGEST" --publish
```

Push the chart before creating the Release: `ivaldictl` uploads nothing, and the runtime agent fetches the version from the repository when it deploys. If the chart is packaged in another job, give its digest and version instead: `--artifact chart=sha256:<digest> --artifact-version chart=1.2.3`, where the digest is `sha256sum` of the `.tgz`.

A chart usually changes less often than the image beside it, so most Releases carry a chart an earlier pipeline published. Give its digest as the repository serves it, and the commit that set its version, rather than the pipeline's. `git log` needs the history to find it, such as `fetch-depth: 0` on `actions/checkout`:

```sh
helm pull acme/api --version 1.2.3 -d dist
chart_commit=$(git log -1 --format=%H -- charts/api/Chart.yaml)
ivaldictl release create --app "$APP" --artifact chart=dist/api-1.2.3.tgz \
  --artifact-commit "chart=$chart_commit" --artifact "api=$IMAGE_DIGEST" --publish
```

Keep every version you may roll back to, and do not let the repository overwrite a version (`ALLOW_OVERWRITE` is off by default in ChartMuseum): a rollback to a version that is gone, or whose archive changed, fails before anything is applied. [Helm chart repositories](chart-repositories.md) covers securing the repository and giving clusters access to it.

## Recording which work produced a commit

The deploy sheet lists the commits a Release adds to a Target, and those it takes away, with the Work Item and Session behind each when Ivaldi knows them. CI tells it with a **Change**:

```sh
ivaldictl change record --source <source ID> --title "Add checkout" \
  --work-item <work item ID> --external-ref https://github.com/acme/api/pull/42
```

The commit defaults to the one the pipeline runs on; give `--commit` (repeatable) for others. Run it where that commit is the one that lands, such as a push to `main`, not on a pull request, whose `GITHUB_SHA` is a merge preview that never lands. A commit already recorded in the Source is refused, except one that Ivaldi recorded itself when a Session's pull request was merged: the command then prints that Change. The service account needs `change.record` on the Source, which admin holds. See [Recording Changes](version-control.md#recording-changes).
