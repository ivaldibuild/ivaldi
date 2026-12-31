# Running workers

A worker is the process that runs agent Sessions ([design](../design/sessions.md)). It belongs to a Worker Pool. It needs outbound HTTPS to the control plane, and nothing connects to it except your health probes.

A worker runs Sessions once it has a sandbox provider, [exe.dev](#sandboxes-on-exedev) or [boxd](#sandboxes-on-boxd). Without one it enrols and reports that it is alive, but takes no work.

A Session pushes its commits to a branch of its own. It can open a pull request from it when it has [Ivaldi's tools](#ivaldis-tools). Otherwise, open one from the branch yourself.

## In the web app

The web app does everything in the next two sections, and sets what an Agent runs with:

1. **Infrastructure > Worker Pools**: create a pool. Under **Keys**, choose the secrets that hold its sandbox provider key and model keys ([Keys from a Secret Store](#keys-from-a-secret-store)), or skip this to keep them in files on each worker. Then choose **Add a worker**. It gives you an enrolment token, the worker's configuration, and the commands that start it with Docker, and says when the worker has connected.
2. **A Project > Session setup**: choose the pool, create a Sandbox Profile, and give Agents a role. It says what each Agent still lacks.
3. **Settings > Agents**: on the Agent's page, under **How it runs**, set its model, the [credential](#model-credentials) for it, which of [Ivaldi's tools](#ivaldis-tools) it may call, and its limits. The page warns when no connected worker has the credential. A change affects only Sessions started afterwards.
4. **A Work Item > Start Session**: choose the Agent and follow it.

## Create a pool and a token

You need `worker_pool.manage` on the Organization. `$TOKEN` is an access token or an API token.

```sh
curl -sS -X POST https://ivaldi.example.com/v1/worker-pools \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"display_name": "Main", "sandbox_provider": "boxd"}'

# With the pool's ID from the response:
curl -sS -X POST https://ivaldi.example.com/v1/worker-pools/wpl_…/enrolments \
  -H "Authorization: Bearer $TOKEN"
```

The second response holds `data.token`. It works once, for one worker, and expires after an hour by default. Create one for each worker.

## Start a Session

Besides an enrolled worker, a Session needs:

1. **An Agent** with a `model` and a `model_credential` that the worker has (see [Model credentials](#model-credentials)). It must hold a role on the Project, such as `member`, directly or through a Team.
2. **A Sandbox Profile** in the Project, whose `base` is what the pool's provider starts from:

   ```sh
   curl -sS -X POST https://ivaldi.example.com/v1/projects/prj_…/sandbox-profiles \
     -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
     -d '{"name": "Default", "base": "ghcr.io/ivaldibuild/ivaldi-sandbox-opencode@sha256:…"}'
   ```

3. **Two settings** that name the profile and the pool, `orchestration.default_sandbox_profile` and `orchestration.worker_pool`. Set them on the Project as below. The pool can also be set for a whole Workspace or Organization, by leaving out `project_id` or both.

   ```sh
   curl -sS -X PUT "https://ivaldi.example.com/v1/settings/orchestration.worker_pool?workspace_id=wsp_…&project_id=prj_…" \
     -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
     -d '{"value": "wpl_…", "expected_version": 0}'
   ```

Then start it from a Work Item, and follow its events:

```sh
curl -sS -X POST https://ivaldi.example.com/v1/work-items/wki_…/sessions \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"agent_id": "prn_…", "sources": ["src_…"]}'

curl -sSN "https://ivaldi.example.com/v1/sessions/ses_…/events?stream=true" -H "Authorization: Bearer $TOKEN"
```

Starting a Session is refused with 409 when no worker in the pool has room. A worker reports its free slots with each heartbeat, so a slot that has just become free can take one interval, 30 seconds by default, to count.

### Ivaldi's tools

Ivaldi can give a Session tools of its own. They come from the gateway's MCP module, which is off by default:

| Tool | What it does |
|---|---|
| `get_work_item` | Reads the Session's Work Item and its acceptance criteria. |
| `update_plan` | Reports the Session's plan, which its events show. |
| `propose_criterion_met` | Proposes that an acceptance criterion is met, with evidence. It stays unmet until a person confirms it. |
| `open_pull_request` | Opens a pull request from the Session's branch, records its commits as a Change, and moves the Work Item to `in_review`. Merging it later moves the Work Item to `done` once its criteria are confirmed, and closing it moves it back to `ready` ([how](../design/sessions.md#after-the-pull-request)). |
| `ask_question` | Asks a person a question and pauses the Session until they answer on its page, for up to 24 hours in all. |

To use them:

1. Run the gateway with `gateway.mcp.enabled: true` and its own key ([Kubernetes](kubernetes.md#the-gateway), [PaaS](paas.md#gateway)).
2. List the tools in the Agent's configuration, on its page or through the API. An Agent with no `tools` gets none:

   ```sh
   curl -sS -X PATCH https://ivaldi.example.com/v1/agents/prn_… \
     -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
     -d '{"tools": ["get_work_item", "update_plan", "propose_criterion_met", "open_pull_request", "ask_question"]}'
   ```

3. Give the Agent the `member` role on the Project. The person who starts the Session needs it too, because a Session never has more access than that person.
4. For `open_pull_request`, give the GitHub App write access to pull requests ([Connecting GitHub](version-control.md#register-the-github-app)).

A Session that waits for an answer keeps its sandbox and its slot on the worker, so allow for that in `worker.max_sessions` and in what the sandbox provider charges. Its maximum duration stands still meanwhile. Stopping the worker ends it, after pushing its commits. When the 24 hours are up, it fails as `unanswered`. `ask_question` needs workers as new as this version of the control plane; with an older worker, the Agent is told to go on without an answer.

Sessions reach the gateway at `/mcp` under the control plane's URL. When it has an address of its own, such as `https://gateway.example.com/mcp`, set that address in three places: `gateway.mcp.resource` on the gateway, `auth.session_token_audiences` on the control plane, and `worker.mcp_url` on the worker.

### Approving a plan first

Whoever starts a Session can ask to see its plan first, with **Show me a plan first** in the web app or `"mode": "plan_first"` in the API. The Agent then reads the repository and proposes a plan, and the Session waits until a person approves it or asks for changes. Before that it cannot push, open a pull request, or propose that a criterion is met. It needs none of Ivaldi's tools.

Waiting for approval costs the same as waiting for an answer: the Session keeps its sandbox and its slot, for up to 24 hours together with its questions. When the time is up, it fails as `plan_not_approved`. Workers must be as new as this version of the control plane; with only older ones in the pool, the start is refused.

## Configure it

The worker reads a YAML file given with `--config`, and environment variables, which win.

```yaml
worker:
  control_plane_url: https://ivaldi.example.com
  enrolment_token_file: /etc/ivaldi/enrolment/token
```

| Key under `worker` | Environment variable | Meaning |
|---|---|---|
| `control_plane_url` | `IVALDI_WORKER_CONTROL_PLANE_URL` | The control plane's URL. Required. |
| `enrolment_token_file` | `IVALDI_WORKER_ENROLMENT_TOKEN_FILE` | File holding the enrolment token. `IVALDI_WORKER_ENROLMENT_TOKEN` sets the token directly instead. |
| `state_file` | `IVALDI_WORKER_STATE_FILE` | Where the worker keeps its credential. Default `/var/lib/ivaldi-worker/state.json`. |
| `ca_file` | `IVALDI_WORKER_CA_FILE` | PEM bundle trusted besides the system's CAs, for a control plane with a private certificate. |
| `allow_insecure_http` | `IVALDI_WORKER_ALLOW_INSECURE_HTTP` | Allow `http://` in `control_plane_url`, `mcp_url` and the model credentials' `base_url`. Credentials then travel in plaintext, so use it only for local development. |
| `mcp_url` | `IVALDI_WORKER_MCP_URL` | The gateway's MCP endpoint, which Sessions use through the worker. Default: `/mcp` under `control_plane_url`. |
| `model_credentials` | None | The model credentials Agents can name. See [Model credentials](#model-credentials). |
| `secret_store_addresses` | `IVALDI_WORKER_SECRET_STORE_ADDRESSES` | The Vaults and self-hosted Infisicals that the worker may log in to for its pool's keys. See [Keys from a Secret Store](#keys-from-a-secret-store). |
| `sandbox.provider` | `IVALDI_WORKER_SANDBOX_PROVIDER` | `exedev` or `boxd`: where sandboxes run, with the pool's key. Not needed with a key file. |
| `sandbox.boxd` | `IVALDI_WORKER_BOXD_API_KEY_FILE`, `IVALDI_WORKER_BOXD_API_URL`, `IVALDI_WORKER_BOXD_ORG` | The boxd account that sandboxes run in. See [Sandboxes on boxd](#sandboxes-on-boxd). |
| `sandbox.exedev` | `IVALDI_WORKER_EXEDEV_API_TOKEN_FILE` | The exe.dev account that sandboxes run in, instead of boxd. See [Sandboxes on exe.dev](#sandboxes-on-exedev). |
| `max_sessions` | `IVALDI_WORKER_MAX_SESSIONS` | How many Sessions the worker runs at once, each in a sandbox of its own. Default 4. |
| `health_host`, `health_port` | `IVALDI_WORKER_HEALTH_HOST`, `IVALDI_WORKER_HEALTH_PORT` | Where health probes are served. Default: port 8664 on every address. |
| `log_file_prefix` | `IVALDI_WORKER_LOG_FILE_PREFIX` | Name prefix for log files. Default `ivaldi-worker`. |
| `shutdown_timeout` | `IVALDI_WORKER_SHUTDOWN_TIMEOUT` | How long [stopping](#stopping-a-worker) may take. Default `2m`. |

The `logging` section has the same keys as the control plane's. The worker uses `HTTPS_PROXY` and `NO_PROXY` when they are set. A proxy or load balancer on the way must allow requests of at least 30 seconds, because the worker holds one open for 25 seconds while it waits for messages.

**Keep the state file.** The enrolment token is spent once the worker has used it, so a worker that loses its state needs a new one. The file holds the worker's credential: keep it private, and never share it between two workers.

### Keys from a Secret Store

A Worker Pool can keep its sandbox provider key and its model keys in a [Secret Store](secret-stores.md) ([design](../design/worker-keys.md)). Every worker in the pool then reads them itself, and nothing is copied to its machine. Ivaldi keeps only where each key is.

1. Add a Secret Store in `federated` or `brokered` mode, on Vault, AWS Secrets Manager, Doppler, or Infisical. Workers can't open a store in `runtime_agent` mode, or a `kubernetes` one. Use a store for workers alone, so that its role or identity can read their keys and nothing else. A Doppler or Infisical store still asks for an Environment. It doesn't limit workers, but Deployments to it can use the store.
2. On the pool's page, under **Keys**, choose the store and the path of each key. You need `worker_pool.manage` on the Organization and `secret_store.manage` on the store's Workspace. For a model credential, also give the name Agents use and where the key is sent.
3. For a `federated` store, let the store trust the pool. The form shows the issuer, the audience, and the subject, `org:<Organization ID>:store:<store ID>:pool:<Worker Pool ID>`. For Vault:

   ```sh
   vault write auth/jwt/role/ivaldi-workers \
     role_type=jwt user_claim=sub \
     bound_audiences="ivaldi:sst_…" \
     bound_subject="org:org_…:store:sst_…:pool:wpl_…" \
     token_policies=ivaldi-workers token_ttl=5m
   ```

4. Choose the provider in each worker's configuration, and list the store's address when you run the store yourself. **Add a worker** writes both:

   ```yaml
   worker:
     control_plane_url: https://ivaldi.example.com
     secret_store_addresses:
       - https://vault.example.com
     sandbox:
       provider: exedev
   ```

The pool's page then says whether its workers could read each key, or why not.

- **Replacing a key:** change it in the store. Workers read their keys again every hour, and when the provider refuses one, so running Sessions go on with the new key. To be sure of no interruption, revoke the old key an hour later. A key that names a version stays at that version.
- **Key files win.** A worker with a key file for the same provider or the same model credential name uses the file, and the pool's page says so. To move a worker to the pool's keys, set `sandbox.provider` and remove the files from its configuration.
- **Who gets the keys:** every worker in the pool, so anyone who can add one, with `worker_pool.manage`, can get them. If someone who ran a worker should no longer have a key, replace it at its provider.
- **When the store can't be reached,** workers keep the keys they have. One that has just started takes no Sessions until it has read the sandbox provider's key.
- **Certificates:** stores are checked with the system's CAs. `worker.ca_file` is only for Ivaldi.
- **Every access is audited** on the pool as `secret_store.access_granted`, for each worker about once an hour.

The same keys can be set through the API:

```sh
curl -sS -X POST https://ivaldi.example.com/v1/worker-pools/wpl_…/keys \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"purpose": "sandbox_provider", "secret_store_id": "sst_…", "path": "ivaldi/exe-dev", "field": "token"}'

curl -sS -X POST https://ivaldi.example.com/v1/worker-pools/wpl_…/keys \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"purpose": "model", "name": "openai", "base_url": "https://api.openai.com",
       "secret_store_id": "sst_…", "path": "ivaldi/openai", "field": "key"}'
```

### Model credentials

An Agent's configuration names a model credential, set on the pool ([Keys from a Secret Store](#keys-from-a-secret-store)) or in the worker's configuration. The key itself stays on the worker. A Session's sandbox never holds it: the worker's egress proxy adds it to requests on their way to the model.

```yaml
worker:
  model_credentials:
    anthropic:
      base_url: https://api.anthropic.com
      header: x-api-key
      key_file: /etc/ivaldi/models/anthropic
    openai:
      base_url: https://api.openai.com
      key_file: /etc/ivaldi/models/openai
```

| Key | Meaning |
|---|---|
| `base_url` | Where the sandbox's model requests go. The path the harness asks for is added to it. Required for API keys. |
| `header` | The header that carries the key. Default `Authorization`, as `Bearer <key>`. Any other header carries the key alone. |
| `key_file` | File holding the key. Required for API keys. The worker does not start if it cannot read it, and reads it again for each request, so a new key needs no restart. |

`base_url` and `header` mean the same for a credential set on the pool. The worker reports the credentials' names to the control plane, never the keys.

The Agent's configuration also names the model, as `provider/model`, such as `anthropic/claude-sonnet-5-5`:

- **`anthropic/…` and `openai/…`** use those providers' own APIs.
- **`bedrock/…`** uses Amazon Bedrock with Claude Code.
- **Any other provider**, such as `openrouter/…` or your own server, is called through the API that is compatible with OpenAI's.

Except for Bedrock, the harness asks for paths under `/v1`, such as `/v1/messages`, so `base_url` is the part before it: `https://openrouter.ai/api` for OpenRouter.

#### Claude Code

Choose **Claude Code** (`claude-code`) under **How it runs**. Use a Sandbox Profile with Claude Code 2.1.358. Build the image with `docker build --target claude-code -t ivaldi-sandbox-claude-code deploy/sandbox/opencode`. Use the resulting image in a location your sandbox provider can pull from and pin it by digest. CI tests the image and only publishes it when the repository variable `PUBLISH_CLAUDE_SANDBOX` is `true`. Check the [Claude Code terms](https://code.claude.com/docs/en/legal-and-compliance) before redistribution. The worker checks the version at startup. Apply migrations and update the control plane before rolling out workers. Older workers can still run OpenCode.

- For **Anthropic**, use the `anthropic` key above with `header: x-api-key` and a model such as `anthropic/claude-sonnet-4-6`.
- For **Bedrock**, use `bedrock/<model-or-inference-profile-id>` in the credential's region. Choose **Bedrock** and a region for a pool API key, or configure a bearer key file or IAM on the worker as shown below.
- Claude Code checks the dollar limit against estimated cost after each model call. The last call can exceed the limit. Steering takes effect at the next turn.
- For a personal account, see [Personal Claude subscriptions](#personal-claude-subscriptions).

```yaml
worker:
  model_credentials:
    bedrock-key:
      base_url: https://bedrock-runtime.us-east-1.amazonaws.com
      key_file: /etc/ivaldi/models/bedrock
    bedrock-role:
      auth: aws_iam
      region: us-east-1
      role_arn: arn:aws:iam::123456789012:role/ivaldi-inference
```

IAM uses the worker's AWS SDK credential chain. Omit `role_arn` to use that identity directly. Otherwise it needs `sts:AssumeRole` on the named role. Allow `bedrock:InvokeModel` and `bedrock:InvokeModelWithResponseStream` on the intended models and profiles. For suggestions also allow `bedrock:ListFoundationModels` and `bedrock:ListInferenceProfiles`. The worker signs requests itself. A worker's locally configured credential wins over a pool key of the same name.

#### Personal Claude subscriptions

Enable this option only on a worker you trust with your account and after confirming the [Claude Code terms](https://code.claude.com/docs/en/legal-and-compliance) for your deployment. Apply orchestration migration 000009 and upgrade the control plane and workers before enabling it. Existing Agents keep their current authentication method.

1. On your own machine, run `claude setup-token` and complete the browser flow with your subscription. Save just the resulting token as a single line in a file readable only by the worker. Use a private file transfer and a read-only mount for a container. Keep it out of shell history, pool keys, Agent settings, repository files and sandbox images.
2. Get your user principal ID from `data.principal.id` in `GET /v1/me` in the right Organization. Configure the worker, substituting your ID and file path. The operator who sets this ID controls who can spend the allowance.

   ```yaml
   worker:
     model_credentials:
       personal-claude:
         auth: claude_subscription
         owner_principal_id: prn_01ARZ3NDEKTSV4RRFFQ69G5FAV
         key_file: /etc/ivaldi/models/claude-token
   ```

3. Restart the worker. Each person can use the same credential name on a separate worker. Omit `base_url` and `header`. The worker sets the Anthropic destination, reads the file for each request and attaches the bearer token. Claude Code runs with `--restricted` and a placeholder in `CLAUDE_CODE_OAUTH_TOKEN`.
4. In **How it runs**, choose **Claude Code**, check **Require a personal Claude subscription**, select the credential and type a full model ID available on your plan, such as `anthropic/claude-sonnet-4-6`. For extended context on a supported model, append `[1m]` to the model ID. The worker skips subscription model discovery.
5. Choose **Start with my Claude subscription**. API clients set `claude_subscription: true` on the Agent and in the Session start request. The signed-in user must be the configured owner. Only that person can steer, answer or approve. Project managers can still stop the Session.

The CLI's dollar budget measures estimated model cost. Your plan's usage limits also apply. For a 401, check whether the token has expired. You can renew it with `claude setup-token` and replace the token file without restarting the worker. For a bind mount, mount the containing directory so replacement files are visible. To remove access, stop active Sessions, revoke the token with the provider and remove the credential from the worker configuration. A missing token or exhausted allowance never triggers a switch to API billing.

#### Suggested models

The Agent's page suggests the models that the workers' keys can use, and takes any other name that is typed. For Bedrock the worker lists on-demand Claude foundation models and inference profiles in the configured region. For other API keys each worker asks the provider for its list when it starts, when a key or its `base_url` changes, and every hour: `GET <base_url>/v1/models`, or `/v1/models/user` at OpenRouter, which leaves out what your account's settings don't allow. It sends the names to the control plane, never the key.

- A model that its provider says can't call tools is left out, and so are OpenAI's models for images, audio, and embeddings, by their names.
- At a server that Ivaldi doesn't know, the credential's name is used as the provider, as in `my-server/llama`. A credential there whose name has a slash or a space gets no suggestions.
- Without a list, for example because the key isn't allowed to read it, the page suggests nothing and Sessions run as before. The worker's log says why.

An Agent with a `max_cost` needs a model that OpenCode knows the price of. Its Sessions fail at the start otherwise.

### What Sessions can reach

A Session reaches the hosts in its Sandbox Profile's `egress` list through the worker, on port 443 only. The worker connects to them directly, even when `HTTPS_PROXY` is set, so its network must allow that.

### Sandboxes on boxd

**Update the sandbox image together with the worker.** Inside a boxd machine, a port runs commands as root for anyone who connects to it. The worker closes that port to the Session with a firewall rule before the Session starts, which needs `nft` in the image. It refuses a machine from an older image, or from a snapshot of one, so make those snapshots again.

Each Session gets a virtual machine of its own at [boxd](https://boxd.sh), which the worker creates, reaches over SSH, and deletes when the Session ends. The machine cannot reach the internet, only the worker's proxy.

1. Create an API key in the [boxd console](https://app.boxd.sh). The key can manage every machine in its account, so use an account or an organization that holds nothing else.
2. Set it as the pool's [key](#keys-from-a-secret-store), or save it in a file that only the worker can read, and name the file in the worker's configuration:

   ```yaml
   worker:
     sandbox:
       boxd:
         api_key_file: /etc/ivaldi/boxd/api-key
   ```

3. Let the worker connect out to `boxd.sh` on port 9443, and to the TCP ports that boxd forwards to the machines, whose numbers boxd chooses. The SSH connections do not use `HTTPS_PROXY`.

| Key under `worker.sandbox.boxd` | Meaning |
|---|---|
| `api_key_file` | File holding the API key. The worker reads it again for every request, so replacing the key needs no restart. |
| `api_url` | boxd's API in the region the machines run in. Default `https://boxd.sh:9443`. |
| `org` | The boxd organization that owns the machines. Default: the API key's own. |

A Sandbox Profile's `base` is one of:

- **An OCI image,** such as `ghcr.io/ivaldibuild/ivaldi-sandbox-opencode@sha256:…`. boxd must be able to pull it without credentials.
- **A boxd snapshot,** written `snapshot:<name>`, or `snapshot:<name>@<version>` to pin one. It starts faster, and with the internet already blocked. A machine started from an image can reach the internet for a moment, before anything of the Session is in it.

Either must have:

- a user named `sandbox`, `/usr/sbin/sshd`, `ssh-keygen`, `usermod`, and `nft`;
- no way for `sandbox` to become root, such as passwordless `sudo`, which the worker checks for. With root, a Session could reopen boxd's port;
- commands that run as root;
- a `CMD` that keeps running, such as `/usr/lib/systemd/systemd`. boxd otherwise stops the SSH server as soon as it has started, and the worker refuses the machine.

Images built from Ivaldi's have all of these, unless they set a `CMD` or `ENTRYPOINT` of their own.

To make a snapshot, create a machine from the image in your boxd account, install what your project needs, and save it. Give that machine no egress allow-list: boxd adds its hosts to a sandbox's, and Ivaldi refuses to use a sandbox that can reach any. A snapshot also fixes the machine's size, so the Sandbox Profile's `resources` must not ask for more.

boxd's machines have 1, 2, 4, or 8 vCPUs with 4 GiB of memory each, and always a 100 GiB disk. A Sandbox Profile that asks for a larger disk is refused. An image gets the smallest that covers the Sandbox Profile's `resources`. boxd keeps `/tmp` in memory, so large temporary files count against it.

If a worker dies, boxd deletes its machines itself, 30 minutes after the Session's `max_duration`.

### Sandboxes on exe.dev

**exe.dev may refuse the worker's SSH keys.** On 28 December 2026, `ssh-key add` with an API token failed on an account without a team: `Cannot grant command "team": the current key does not allow it`. Adding `team` to the token's commands did not help, and the same step had worked two days before. Sessions then fail with "The sandbox couldn't be created", and the worker's log has that message. Ask exe.dev's support, or use [boxd](#sandboxes-on-boxd) to try Sessions.

Each Session gets a virtual machine of its own at [exe.dev](https://exe.dev), which the worker creates, reaches through exe.dev's SSH proxy, and deletes when the Session ends. Creating one can take a few minutes the first time an image is used.

1. Use an exe.dev account that holds nothing but Ivaldi's machines.
2. Detach every integration except `reflection` from the account's machines. A machine can use an attached integration without a credential, so the worker refuses a machine that has any other. `reflection` cannot be detached. It tells the machine the account owner's email address.
3. Create an API token that is limited to machines tagged `ivaldi`, and to the commands the worker runs:

   ```sh
   ssh exe.dev 'ssh-key generate-api-key --label=ivaldi-worker --tag=ivaldi --exp=90d --cmds="new,ls,ssh,rm,share receive-email,ssh-key list,ssh-key add,ssh-key remove"'
   ```

   Keep the single quotes. Without them, your shell removes the quotes around the list, which then breaks at its first space.

4. Set it as the pool's [key](#keys-from-a-secret-store), or save it in a file that only the worker can read, and name the file in the worker's configuration:

   ```yaml
   worker:
     sandbox:
       exedev:
         api_token_file: /etc/ivaldi/exedev/api-token
   ```

5. Let the worker connect out to `exe.dev` on port 443 and to `vm.exe.xyz` on port 22. The SSH connections do not use `HTTPS_PROXY`.

The worker reads the token again for every request, so replacing it needs no restart. Replace it well before it expires: the SSH key of each machine expires with the token that added it, which would cut off a running Session.

A Sandbox Profile's `base` is an OCI image, such as `ghcr.io/ivaldibuild/ivaldi-sandbox-opencode@sha256:…`, that exe.dev can pull without credentials. It needs `curl`, and the label `exe.dev/login-user=sandbox`. Images built from Ivaldi's have both.

The worker blocks a machine's internet access and turns off its email before anything of the Session is in it. It still reports the pool's outbound access as `open`, because exe.dev puts a control socket in each machine that has not been shown to be no way out.

exe.dev does not delete machines by itself. If a worker dies, [another in its pool](#sandboxes-left-behind) deletes its machines and their SSH keys.

### Sandboxes left behind

A worker that dies cannot delete its sandboxes. When it starts, and every five minutes after, each worker looks for sandboxes of Sessions in its Worker Pool that have ended, and deletes them. It logs each one as `deleted the sandbox of an ended Session`.

This needs a running worker in the same pool, set up with the same provider account. Before you retire a pool, wait until its Sessions have ended and their sandboxes are gone. Otherwise delete them yourself: on exe.dev, the machines tagged `ivaldi` and the SSH keys named after them. boxd deletes its machines in any case.

Workers never delete a sandbox whose Session they don't find in their own pool, so pools can share a provider account.

## With Docker

```sh
docker run -d --name ivaldi-worker --restart unless-stopped --stop-timeout 130 \
  -v ivaldi-worker:/var/lib/ivaldi-worker \
  -e IVALDI_WORKER_CONTROL_PLANE_URL=https://ivaldi.example.com \
  -e IVALDI_WORKER_ENROLMENT_TOKEN \
  ghcr.io/ivaldibuild/ivaldi:X.Y.Z worker
```

`-e IVALDI_WORKER_ENROLMENT_TOKEN` without a value passes the variable on from your shell.

## On Kubernetes

Use a StatefulSet with one replica. It stops the old pod before it starts the new one, so two processes never use one credential.

```sh
kubectl -n ivaldi-worker create secret generic ivaldi-worker-enrolment --from-literal=token="$ENROLMENT_TOKEN"
```

```yaml
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: ivaldi-worker
  namespace: ivaldi-worker
spec:
  serviceName: ivaldi-worker
  replicas: 1
  selector:
    matchLabels: { app: ivaldi-worker }
  template:
    metadata:
      labels: { app: ivaldi-worker }
    spec:
      automountServiceAccountToken: false
      terminationGracePeriodSeconds: 130 # more than worker.shutdown_timeout
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        fsGroup: 65532
      containers:
        - name: worker
          image: ghcr.io/ivaldibuild/ivaldi:X.Y.Z
          args: [worker]
          env:
            - { name: IVALDI_WORKER_CONTROL_PLANE_URL, value: "https://ivaldi.example.com" }
            - { name: IVALDI_WORKER_ENROLMENT_TOKEN_FILE, value: /etc/ivaldi/enrolment/token }
          ports:
            - { name: health, containerPort: 8664 }
          livenessProbe:
            httpGet: { path: /healthz, port: health }
          readinessProbe:
            httpGet: { path: /readyz, port: health }
          volumeMounts:
            - { name: state, mountPath: /var/lib/ivaldi-worker }
            - { name: enrolment, mountPath: /etc/ivaldi/enrolment, readOnly: true }
      volumes:
        - name: enrolment
          secret: { secretName: ivaldi-worker-enrolment, optional: true }
  volumeClaimTemplates:
    - metadata: { name: state }
      spec:
        accessModes: [ReadWriteOnce]
        resources: { requests: { storage: 1Gi } }
```

For more workers, add another StatefulSet with its own token.

## Health

- `/healthz` answers 204 while the process runs.
- `/readyz` answers 204 when the worker is working, and otherwise 503 with what is missing, such as `{"unmet":["heartbeat"]}`:
  - `enrolled`: it has no credential and waits for an enrolment token;
  - `heartbeat`: no heartbeat has succeeded for three intervals, so check that it can reach the control plane;
  - `inbox`: it is not polling, or its last poll failed. When only this one is unmet, check for a proxy that cuts requests off before 30 seconds.

A worker that is not ready keeps trying, so do not restart it on `/readyz`.

## Stopping a worker

A worker that is stopped ends the Sessions it runs. It interrupts each one, pushes what was committed, reports the Session as failed with the reason `worker_stopped`, and deletes the sandbox. Work that was not committed is lost, and the Session does not move to another worker. Give the process more time than `shutdown_timeout` before you kill it, as the examples above do. A second `SIGTERM` or `Ctrl-C` ends it at once.

A worker that dies instead leaves its Sessions to fail as `runner_lost`, three heartbeat intervals later.

## Upgrading

Upgrading a worker [stops](#stopping-a-worker) its Sessions, so do it when it runs none. A running Session outlives a restart of the control plane that takes less than three heartbeat intervals, 90 seconds by default.

Upgrade the control plane before its workers. An older control plane refuses heartbeats that hold fields it does not know, so a newer worker would show as not ready until the control plane catches up.

## Enrolling again

The worker renews its credential by itself. It needs a new enrolment token when the control plane refuses the credential, for example after its Worker Pool was archived or after it was offline until the credential expired (24 hours by default). It logs the reason and waits.

Create a token and write it to `enrolment_token_file`. The worker reads the file every 30 seconds, so it needs no restart. With `IVALDI_WORKER_ENROLMENT_TOKEN`, restart it with the new value. To move a running worker to another pool, give it a token from that pool and restart it.
