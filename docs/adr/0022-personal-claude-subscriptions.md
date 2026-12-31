# ADR 0022: Personal Claude subscriptions on workers

- Status: Proposed
- Date: 2026-12-30
- Related: [ADR 0021](0021-claude-code.md), [worker configuration](../self-hosting/workers.md#personal-claude-subscriptions)

## Context

A Claude Code setup token represents one person's account. Workers can share credential names across a pool and a Project manager can normally steer any Session. Both features could allow one person to consume another's allowance.

## Decision

Keep setup tokens in local files on trusted workers. The operator binds each credential to one Ivaldi user principal. The worker advertises that ID with the route and the control plane filters Session setup for the caller. The Agent selects personal billing explicitly and the person confirms it at Session start. The Session freezes that choice, even if the Agent changes.

Match the starter's principal at dispatch, claim and every proxied request. Only the starter can steer, answer or approve. Managers retain cancellation. A shared API key with the same name cannot serve a personal Session, or vice versa.

Claude Code's restricted mode supports OAuth and explicit MCP tools while ignoring project settings. The CLI receives a placeholder. Only the proxy reads the actual token and adds it to model requests for the selected model on the fixed Anthropic endpoint. Skip model discovery for this credential.

## Consequences

Operators must trust the worker and the control plane that identifies the delegator. The binding is an operator assertion. Ivaldi cannot prove that an Anthropic account belongs to a particular Ivaldi user. The owner must rotate or revoke their token. Anyone who can run code inside the sandbox can make requests against that Session's model while the Session is active.

## Alternatives considered

A Worker Pool key would distribute a personal credential to enrolled workers. Passing the token directly to Claude Code would make it accessible to sandbox processes. Bare mode ignores OAuth, and safe mode disables Ivaldi's MCP tools.

## Open questions

Anthropic documents setup tokens for its [Claude Code GitHub Action](https://github.com/anthropics/claude-code-action/blob/main/docs/setup.md). Confirm the terms and live provider behavior for the intended deployment before enabling this option.
