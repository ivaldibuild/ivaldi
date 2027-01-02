# Connecting GitHub

Ivaldi reads repositories and commit history from GitHub through a GitHub App that you register. Organizations connect their GitHub accounts by installing the App. Before Ivaldi records an installation, GitHub confirms that the person connecting it owns the account: it is their own user account, or an organization they are an owner of. So one Organization cannot connect another's account by guessing its installation ID, and someone who can reach only some of an account's repositories cannot connect all of them.

Without this configuration the control plane still starts, but connecting GitHub and creating Sources fail with a clear error.

## Register the GitHub App

On github.com, or on your GitHub Enterprise Server, create a GitHub App with:

- **Callback URL**, which GitHub's settings may label **Redirect URI**: `<web app URL>/settings/connections/github/callback`, such as `https://ivaldi.example.com/settings/connections/github/callback`. This is the web app's address, not the control plane's. If the same App also signs people in (`auth.providers.github`), keep its sign-in callback too, in any order. GitHub returns from an install to the first callback URL in the list, and its settings sort the list themselves; when that is the sign-in callback, the control plane sends the install on to the web app's page. Leave **Setup URL** empty: GitHub disables it and ignores it while user authorization during installation is on.
- **Redirect on update** (optional): on, so someone who changes an installation's repositories on GitHub's install page comes back to Ivaldi. It isn't needed to connect an account where the App is already installed; see [below](#connect-an-account-where-the-app-is-already-installed).
- **Request user authorization (OAuth) during installation**: on. GitHub then sends the person back to the callback URL with an authorization code, which Ivaldi uses to check they can access the installation.
- **Repository permissions**: Metadata (read), Contents (read and write), Pull requests (read and write), and Issues (read). Sessions push their branches, open pull requests, and answer comments with the write permissions. GitHub counts a pull request's conversation as an issue's, so reading it, and receiving its comments, needs Issues. If you add a permission to an App that is already installed, GitHub asks the owner of each installation to accept it, and until then it does not apply. A Session that needs a missing permission fails at once and names it. Without Sessions, Contents (read) is enough, and Pull requests and Issues are not needed.
- **Organization permissions**: Members (read). Ivaldi uses it only to check that the person connecting an organization is one of its owners. Without it, nobody can connect an organization; user accounts don't need it. If your App was registered without it, add it, and an owner of each organization must accept it on GitHub before connecting. Connections made earlier keep working either way.

Generate a private key and a client secret for the App, and note its App ID, client ID, and slug (the name in its URL, as in `https://github.com/apps/<slug>`).

## Configure the control plane

| Setting | Environment variable | |
|---|---|---|
| `version_control.github.app_id` | `IVALDI_VERSION_CONTROL_GITHUB_APP_ID` | The App ID. |
| `version_control.github.slug` | `IVALDI_VERSION_CONTROL_GITHUB_SLUG` | The App's slug. |
| `version_control.github.client_id` | `IVALDI_VERSION_CONTROL_GITHUB_CLIENT_ID` | The App's client ID. |
| `version_control.github.client_secret_file` | `IVALDI_VERSION_CONTROL_GITHUB_CLIENT_SECRET_FILE` | A file holding the client secret. `IVALDI_VERSION_CONTROL_GITHUB_CLIENT_SECRET` sets it directly; setting both is an error. |
| `version_control.github.private_key_file` | `IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY_FILE` | A file holding the App's PEM private key. `IVALDI_VERSION_CONTROL_GITHUB_PRIVATE_KEY` sets it directly; setting both is an error. |
| `version_control.github.web_url` | `IVALDI_VERSION_CONTROL_GITHUB_WEB_URL` | GitHub Enterprise Server only, such as `https://ghe.example.com`. Leave it empty for github.com. |
| `version_control.github.install_callback_url` | `IVALDI_VERSION_CONTROL_GITHUB_INSTALL_CALLBACK_URL` | The web app's page that finishes an install. Leave it empty to use `/settings/connections/github/callback` on `auth.login_url`'s host. |
| `version_control.github.api_url` | `IVALDI_VERSION_CONTROL_GITHUB_API_URL` | Overrides the API address, which is otherwise `https://api.github.com`, or `<web_url>/api/v3`. |
| `version_control.github.mention` | `IVALDI_VERSION_CONTROL_GITHUB_MENTION` | The name, without the `@`, that people tag in a comment to reach Ivaldi. Leave it empty to use the App's slug. |

If any of these is set, the control plane refuses to start until the required ones are all set. Secrets are never read from the YAML file. Ivaldi contacts only this one GitHub host: a Connection that names any other host cannot be used.

Install state is sealed with keys derived from `auth.signing_key_files`, so every replica must have the same signing keys.

## Connect an account where the App is already installed

GitHub's install page has nothing to save for such an account, so it never sends the person back to Ivaldi. On **Settings → Connections**, choose **App already installed** instead of **Connect GitHub**. GitHub asks the person to authorize the App, then Ivaldi lists the App's installations that GitHub says they can access, and they choose one they own. Ivaldi uses the authorization once, to read that list, and does not keep it. The choice must be made within 10 minutes.

GitHub returns the person to `version_control.github.install_callback_url`, or its default, so that address must be one of the App's callback URLs exactly. Otherwise GitHub shows a "redirect_uri" error.

## Receiving webhooks

GitHub tells Ivaldi when a repository is renamed, transferred, edited, archived, or unarchived, when a pull request is merged, closed, or reopened, when someone comments on a pull request, and when an installation is suspended, unsuspended, or uninstalled. The gateway (`ivaldi gateway`) receives these webhooks, checks their signature, resolves the installation to its Connection by asking the control plane as a platform workload ([ADR 0015](../adr/0015-platform-workloads.md)), and publishes them for the control plane to apply. Without webhooks, Sources change only when someone refreshes them, and Ivaldi learns up to 15 minutes late that a Session's pull request was merged or closed. Comments reach Ivaldi only through webhooks. Of those, the gateway passes on only people's new comments on pull requests that contain an `@`.

In the App's settings on GitHub:

- **Webhook → Active**: on.
- **Webhook URL**: the gateway's public address and path, such as `https://ivaldi.example.com/webhooks/github`. GitHub must be able to reach it over HTTPS; terminate TLS in front of the gateway.
- **Webhook secret**: a long random value, such as `openssl rand -hex 32`. The gateway reads the same value from `gateway.webhooks.github.secret_file`.
- **Subscribe to events**: **Repository**, **Pull request**, **Issue comment**, **Pull request review**, and **Pull request review comment**. GitHub offers the comment events once the App has the Issues and Pull requests permissions. An App registered for an earlier version of Ivaldi needs the missing ones added. Installation events are sent to every App without subscribing.

Then give the gateway its identity and the control plane its public key:

1. Generate the gateway's key pair: `openssl genpkey -algorithm ed25519 -out gateway-key.pem` and `openssl pkey -in gateway-key.pem -pubout -out gateway-key.pub`.
2. On the control plane, list it as a platform workload:

   ```yaml
   platform:
     workloads:
       - name: gateway
         component: gateway
         public_key_files: [/etc/ivaldi/gateway-key.pub]
   ```

3. On the gateway, set `gateway.identity.private_key_file` to the private key (or `IVALDI_GATEWAY_IDENTITY_PRIVATE_KEY` to its contents), `gateway.control_plane_url` to an address where it reaches the control plane, and `gateway.webhooks.github.secret_file` to the webhook secret (or `IVALDI_GATEWAY_WEBHOOKS_GITHUB_SECRET` to its value). Both read the same `redis` and `events.stream` settings. On a PaaS, put the control plane's gateway public key in `IVALDI_PLATFORM_GATEWAY_PUBLIC_KEYS` instead of the YAML workload entry.

To rotate the key, list the new public key beside the old one, restart the control plane, switch the gateway to the new private key, then remove the old public key.

After saving the App's webhook settings, GitHub sends a `ping`; **Advanced → Recent Deliveries** on the App's page should show it answered with `202`. A delivery for an installation no Organization has connected is answered with `404`.

### Locally

`make local_stack` runs the gateway on `http://localhost:8663`, with the key pair and webhook secret that `make local_secrets` generates in `.local/`. To let GitHub reach it, expose it with [Tailscale Funnel](https://tailscale.com/kb/1223/funnel):

```sh
tailscale funnel --bg 8663     # serves https://<machine>.<tailnet>.ts.net
tailscale funnel status        # shows the URL
tailscale funnel reset         # stops it
```

Funnel must be allowed for the machine in the tailnet's policy, and changing it needs root unless you once run `sudo tailscale set --operator=$USER`. Use `https://<machine>.<tailnet>.ts.net/webhooks/github` as the App's webhook URL and the contents of `.local/github-webhook-secret` as its secret.

## Talking to Ivaldi on a pull request

Someone who tags Ivaldi in a comment on a pull request that a Session opened gets an Agent to work on it. The name to tag is the App's slug, such as `@acme-ivaldi`, unless `version_control.github.mention` sets another:

> @acme-ivaldi please cover the empty list with a test

- **While a Session works on the pull request**, the comment becomes a message to it. When the Session waits for an answer, the comment is the answer.
- **Otherwise**, the comment starts a new Session with the same Agent, on the same branch, so its commits join the same pull request.

Ivaldi replies on the pull request with a link to the Session, and again when the Session has a question, a plan to approve, or has ended. A comment on a line of code is answered in its thread. A review works too: tag Ivaldi in the review's text, and the Agent gets the review's comments on lines with it. A quote or a piece of code that contains the name does nothing, and neither does editing a comment.

The person who comments acts with their own access in Ivaldi, so they need to connect their GitHub account on their profile first, and to be allowed to run Sessions in the Project. Ivaldi tells someone who belongs to the repository how to connect, once. It does not answer anyone else, so strangers can't make it write on a public repository. Only the person who started a running Session, and people who manage Sessions in the Project, can send it messages.

The name is plain text that Ivaldi looks for. GitHub doesn't suggest it while typing, and a name that belongs to someone's GitHub account notifies them, so pick one that doesn't.

Workers must be at least the version that introduced this to continue a pull request. While none of the pool's workers is, Ivaldi replies that no worker can take the work.

## The install flow

Owners and admins start it from **Organisation settings → Connections → Connect GitHub**. Under the hood:

1. The web app calls `POST /v1/connections/installations` with `{"provider": "github"}`. The caller needs `connection.manage` on the Organization. The response gives a `url` and an `expires_at` 30 minutes away.
2. The web app sends the person to `url`, where they install the App and authorize it.
3. GitHub sends them to the callback URL with `code`, `installation_id`, and `state`.
4. The callback page (signing the person in again first if their session lapsed) calls `POST /v1/connections/installations/complete` with `provider`, `state`, `code`, and `installation_id`, as the same signed-in person. Ivaldi checks the state was issued to them for their Organization, exchanges the code for their GitHub user token, and creates the Connection only if the installation is one of the App's installations they can access. It does not keep the user token. The page then returns to Connections and removes the code from the address bar and history.

An installation can be connected to one Organization at a time. Archive its Connection to connect it elsewhere.

## People's own GitHub accounts

Anyone can tell Ivaldi which GitHub account is theirs, so it recognizes them there. They open **Your profile** from their menu at the foot of the sidebar and choose **Connect GitHub**, which has them authorize the App on GitHub. It doesn't change how they sign in and gives them no access. People who sign in to Ivaldi with GitHub are recognized already.

This uses the same App and the same callback URL as connecting an installation, so there is nothing more to set up. One thing to check is who can use the App: GitHub lets only members of the organization that owns a **private** App authorize it. If people outside that organization need to connect their accounts, make the App public in its settings. That also lets anyone on GitHub install it, but an installation does nothing in Ivaldi until an owner or admin connects it.

Ivaldi reads the account's ID and username once and does not keep the GitHub token.

## Recording Changes

Release notes map commits to work through **Changes**. A Session, a CI job, or an automation records one with `POST /v1/sources/{source_id}/changes`:

```json
{
  "commit_shas": ["1a2b3c4d", "5e6f7a8b"],
  "session_id": "ses_...",
  "work_item_id": "wki_...",
  "title": "Add checkout",
  "external_ref": "https://github.com/acme/checkout/pull/42"
}
```

`commit_shas` must be the full SHAs as the provider reports them. `session_id`, `work_item_id`, and `external_ref` are optional. Recording needs `change.record` on the Source, and reading needs `change.read`. A commit belongs to one Change in its Source; recording it again returns `409`, except for commits that Ivaldi recorded itself, whose Change is returned. The deploy sheet then shows the Change, Session, and Work Item next to the commit.

A Session's commits need none of this: Ivaldi records them when the Session opens its pull request, and those that land when it is merged. For other work, this endpoint is how CI or an automation supplies the link. From CI, `ivaldictl change record` calls it, taking the commit from the pipeline ([Creating Releases from CI](ci-releases.md#recording-which-work-produced-a-commit)).
