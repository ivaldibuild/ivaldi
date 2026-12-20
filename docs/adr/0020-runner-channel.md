# ADR 0020: The runner channel: HTTPS requests and a long-polled inbox

- Status: Proposed
- Date: 2026-12-20
- Settles: [ADR 0001](0001-deployment-topology.md)'s open question on the runner channel's transport
- Related: [ADR 0003](0003-identity-access-and-policy.md), [ADR 0008](0008-reaching-customer-systems.md), [ADR 0011](0011-transactional-outbox.md), [ADR 0013](0013-one-agent-per-runtime.md), [ADR 0015](0015-platform-workloads.md), [workload enrolment](../design/workload-enrolment.md), [Kubernetes agent](../design/k8s-agent.md), [Sessions](../design/sessions.md)

## Context

[ADR 0001](0001-deployment-topology.md) has data-plane runners open the connection to the control plane and receive work over it, and leaves open which transport carries that channel.

The runtime agent answered it for itself: it calls the control plane's `/v1` API over HTTPS. It sends a heartbeat every 30 seconds, polls `GET /v1/runtime-agent/assignments` every 5 seconds, and posts reports with deterministic IDs. This works through any proxy, needs no extra infrastructure, and lets any control-plane replica serve any request. A Deployment waits up to one poll interval to start, which nobody notices.

Sessions ([Sessions](../design/sessions.md)) need more from the channel. The worker that runs them gets work the runtime agent never gets:

- **Low-latency messages to a running Session.** A person steering a Session, answering its question, approving its plan, or stopping it expects the Session to react within a second or two, not at the next poll.
- **A steady stream of events from a Session.** A running harness emits messages, tool calls, and results continuously. People watch them live.
- **Many short commands.** Starting, steering, and stopping Sessions, refreshing their credentials, and [ADR 0008](0008-reaching-customer-systems.md)'s data-plane lookups are each small. Polling fast enough for them would multiply idle requests across every worker.

The channel must also keep what already holds:

- **Connections go outward.** The control plane never calls in ([ADR 0001](0001-deployment-topology.md)).
- **Customer networks are hostile to unusual traffic.** Workers under bring-your-own-compute often sit behind corporate HTTP proxies, some of which inspect TLS or do not pass HTTP/2 or WebSocket upgrades.
- **Contracts are versioned**, because the customer may run a different data-plane version than the managed control plane.
- **Any replica serves any request.** The control plane runs several replicas behind a load balancer, and nothing pins a runner to one.
- **Workload identity as built.** Runners authenticate with a bearer workload token, mTLS, or a projected Kubernetes token ([workload enrolment](../design/workload-enrolment.md)).
- **One API description.** Operations are described once, in `api/openapi.json`, from huma, and clients are generated from it.

## Decision

**A runner talks to the control plane over plain HTTPS requests to the `/v1` API, as the runtime agent does today. Everything the control plane sends a runner goes into that runner's durable inbox, which the runner reads with a long poll.**

### Requests up

Everything a runner tells the control plane is an ordinary request: heartbeats, claims, reports, Session events, and lookup results. Each request is idempotent through an ID the runner chooses, such as `<deployment ID>:<step>` for reports or `<session ID>:<sequence>` for Session events, so a retry is stored once. Requests are described in the OpenAPI document like any other operation and authenticated by the existing workload verifiers.

### The inbox down

- **Each runner has an inbox.** It is a table of messages addressed to one workload principal, `runner_messages`, owned by a new `runner` package in the control plane. Each message has an ID, a per-runner sequence number, a type, a contract version, a body, and an expiry.
- **Messages are written in the transaction that causes them.** Steering a Session writes the Session's event and the worker's message together, as delivery writes its events to the outbox ([ADR 0011](0011-transactional-outbox.md)). A message is never sent for a change that rolled back, and a committed change always has its message.
- **The runner reads with a long poll.** `GET /v1/runner/inbox?after=<sequence>&wait=25s` returns at once with every message after `after` that has not expired. When there are none, it holds the request until one arrives or `wait` ends, then returns what it has, possibly nothing. The runner polls again straight away.
- **Reading acknowledges.** Asking for messages after sequence *n* acknowledges every message up to *n*. Acknowledged messages are deleted, and expired ones are deleted unread. Delivery is at least once: a runner that crashes after reading a message but before acting on it reads it again. Every message is therefore safe to apply twice, and its ID tells the runner when it already has.
- **Any replica serves any poll.** Each replica holds one PostgreSQL connection that `LISTEN`s on `runner_inbox`. Writing a message sends `NOTIFY runner_inbox, '<principal ID>'` in the same transaction, which PostgreSQL delivers only when the transaction commits. The replica wakes the poll it holds for that principal and reads the table. The table is the record, and `NOTIFY` is only a wake-up: a lost notification delays a message by at most one `wait`, because every poll reads the table before it waits.
- **The runtime agent may move to the inbox later.** Its assignment polling keeps working unchanged. When it moves, a Deployment entering `applying` becomes an `assignment` message, and the five-second poll goes away.

### Streams people watch

Session events go up as batches of requests. People watching a Session read them from the control plane over server-sent events, `GET /v1/sessions/{id}/events?stream=true`. That stream runs between the browser and the control plane, not over the runner channel, and is described in the Sessions design.

### Versions

- **Every message and request body has a contract version.** Message types and versions are listed in `schemas/`.
- **Runners say what they speak.** A runner reports in its heartbeat the message types it understands and the versions of each.
- **The control plane sends only what a runner understands.** It refuses work that needs a newer contract than the runner reported, saying so, rather than sending a message the runner would drop. This is the same rule as the runtime agent's capabilities: a Deployment is refused when its runtime agent cannot execute in the namespace.

### Where it is served

The channel is part of the `/v1` API and served on the API listener, as the runtime agent's operations are now. The separate runner listener configured under `runners.host`, `runners.port`, and `runners.cert_file`, which nothing serves, is removed. mTLS workloads already use the API listener's `tls.client_ca_file`.

## Consequences

- Runners need nothing beyond HTTPS/1.1 to a single host. Every proxy that passes the runtime agent's traffic today passes this.
- Messages reach a runner within milliseconds of the change that causes them, not at the next poll. Steering a Session feels immediate.
- A runner holds one open request most of the time instead of making one every few seconds. Each replica holds one request per connected runner, which Go handles cheaply, and one extra database connection for `LISTEN`.
- The control plane's load balancer and any reverse proxy in front of it must allow requests of at least 30 seconds. The self-hosting guide says so, and the Helm chart sets it for the ingress controllers it documents.
- Messages are durable. A runner that was offline reads what it missed when it returns, unless the messages expired. Each message type chooses its expiry: a steering message for a Session that has ended is useless, but a lookup job may wait a minute.
- Session events cost one request per batch. Batching every few hundred milliseconds, or every 64 events, keeps the request rate low while the stream stays live. This is a different pattern from the inbox and is sized separately.
- Writing a message is part of each capability's transaction, so the `runner` package's repository joins the context's transaction like any other ([`pkg/database`](../../pkg/database)).
- The inbox adds a table that is written and deleted constantly. It stays small: rows live from write to acknowledgement, usually under a second, and expired rows are deleted on read and by a periodic sweep.

## Alternatives considered

- **Keep polling, faster.** Rejected for Sessions. A one-second poll would make five times the runtime agent's request rate on every worker, idle or not, and still add up to a second to every steering message.
- **WebSocket.** It carries both directions on one connection with low latency. Rejected as the transport because:
  - some corporate proxies drop upgrades or idle connections;
  - a connection is pinned to one replica, so every message must be routed to whichever replica holds the runner's socket, which needs a pub/sub layer and a registry of who holds what;
  - it has no request-level retries or status codes, so idempotency and errors need a second protocol inside it;
  - huma and the OpenAPI document cannot describe it, so its contracts would live outside the API's description.

  A long poll gets latency in the same range with ordinary requests.
- **gRPC bidirectional streams.** Rejected. They need HTTP/2 from end to end, which many corporate proxies and some load balancers break, and they need a second interface description beside OpenAPI. Pinning to a replica is the same problem as WebSocket's.
- **Server-sent events for the inbox.** One long-lived response carrying every message as it comes. Rejected for runners because acknowledging needs a separate request anyway, and a TLS-inspecting proxy may buffer a response that does not end. A long poll ends after every batch, so buffering only delays one batch. Server-sent events are still used where the reader is a browser.
- **A message broker that runners connect to** (NATS, MQTT, or Redis Streams). Rejected. It exposes a second service, protocol, and credential system to customer networks, and a broker's own authentication cannot ask the single authorizer ([ADR 0003](0003-identity-access-and-policy.md)) about every message.
- **Wake through Redis pub/sub instead of `LISTEN`/`NOTIFY`.** Rejected. A Redis publish cannot join the PostgreSQL transaction that writes the message, so a runner could be woken before the message is visible or the change could roll back after the wake. `NOTIFY` is sent only on commit. [ADR 0011](0011-transactional-outbox.md) rejected `LISTEN`/`NOTIFY` as an event log because it keeps nothing, which does not matter when the table keeps everything and the notification only wakes a reader.

## Open questions

- Whether a runner should keep two polls open, so a message is never stuck behind a response in flight. With `wait` of 25 seconds and an immediate re-poll, the gap is one round trip. Measure first.
- Whether Session events above some size, such as a large tool output, should be uploaded to object storage and referred to, rather than sent in the batch. This depends on where Session content is stored, which the Sessions design leaves open.
