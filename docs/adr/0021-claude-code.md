# ADR 0021: Run Claude Code with worker-managed credentials

- Status: Proposed
- Date: 2026-12-30
- Related: [Sessions](../design/sessions.md), [Worker keys](../design/worker-keys.md), [ADR 0020](0020-runner-channel.md)

## Context

Claude models are available through several providers. An Agent can also use Claude Code itself to drive the conversation and tools. A pool can contain workers of different versions with different keys. Choosing an eligible pool alone cannot ensure a worker can run a particular Session.

## Decision

Keep one Claude Code adapter for both Anthropic and Amazon Bedrock. A worker reports the harness, provider and credential combinations it can serve. Check the combination on the same worker at Session start and again at claim. Treat older workers as OpenCode only. A Sandbox Profile still selects the image, so the adapter checks the installed version at startup.

Run the pinned CLI in bare mode using its stream-json protocol. Keep the process and its input and output in the sandbox across SSH connections. Let the worker answer tool permission requests and attach credentials at the proxy. For IAM, sign only inference on the Session's model at the configured regional endpoint. Model discovery uses independent worker-built requests.

## Consequences

The sandbox needs no AWS credentials, Anthropic key or interactive login. A worker identity can grant access to everyone allowed to use that worker's credential. Scope its permissions accordingly. The worker can enforce turn limits. The CLI enforces the dollar limit between model calls and reports cumulative estimated cost after a turn. The last call may exceed the limit.

## Alternatives considered

The OpenCode adapter can already call Anthropic models. It cannot provide Claude Code's own tool loop. Mounting a personal Claude login into a shared worker would expose a user's account to other Sessions, and bare mode skips OAuth.

## Open questions

Personal subscription access needs confirmation of provider support for this deployment and a user-bound authentication flow with consent, refresh, revocation and enforced ownership at dispatch. Until then, keep subscription credentials out of pool keys and workers.
