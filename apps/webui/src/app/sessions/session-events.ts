import { inject, Service } from '@angular/core';
import { API_BASE_URL } from '../api-base-url';
import type { components } from '../api/schema.gen';
import { Session as SignIn } from '../auth/session';

/** One entry of a Session's log. `body` depends on `kind` (docs/design/sessions.md). */
export type SessionEvent = Omit<components['schemas']['SessionEvent'], 'body'> & {
  body: Record<string, unknown>;
};

/**
 * `connecting` until the first answer, `live` while events arrive as they happen, `reconnecting`
 * after a failure, `ended` once a Session that is over has sent everything, and `refused` when
 * trying again cannot help.
 */
export type FeedState = 'connecting' | 'live' | 'reconnecting' | 'ended' | 'refused';

export interface Feed {
  events(events: SessionEvent[]): void;
  state(state: FeedState): void;
}

/** The control plane closes each connection within 25 seconds; one open for longer is dead. */
const connectionMs = 40_000;
const firstRetryMs = 1000;
const lastRetryMs = 15_000;

/**
 * Follows a Session's log as it grows. It reads the event stream with `fetch`, because an
 * `EventSource` cannot send the access token, and reconnects after the last event it saw.
 */
@Service()
export class SessionEvents {
  private readonly signIn = inject(SignIn);
  private readonly base = inject(API_BASE_URL);

  /** Sends the whole log, then each new event, to `feed` until the Session ends or `signal` aborts. */
  async follow(sessionId: string, feed: Feed, signal: AbortSignal): Promise<void> {
    let after = 0;
    let retryMs = firstRetryMs;
    feed.state('connecting');
    while (!signal.aborted) {
      try {
        const response = await this.connect(sessionId, after, signal);
        if (response.status === 204) {
          feed.state('ended');
          return;
        }
        if (response.status >= 400 && response.status < 500 && response.status !== 429) {
          feed.state('refused');
          return;
        }
        if (!response.ok || !response.body) {
          throw new Error(`the event stream answered ${response.status}`);
        }
        feed.state('live');
        for await (const events of readEvents(response.body)) {
          const fresh = events.filter((event) => event.sequence > after);
          if (fresh.length > 0) {
            after = fresh[fresh.length - 1].sequence;
            feed.events(fresh);
          }
          retryMs = firstRetryMs;
        }
      } catch {
        if (signal.aborted) {
          return;
        }
        feed.state('reconnecting');
        await wait(retryMs, signal);
        retryMs = Math.min(retryMs * 2, lastRetryMs);
      }
    }
  }

  private async connect(sessionId: string, after: number, signal: AbortSignal): Promise<Response> {
    const token = await this.signIn.accessToken();
    const query = new URLSearchParams({ stream: 'true', after: String(after) });
    return fetch(`${this.base}/v1/sessions/${encodeURIComponent(sessionId)}/events?${query}`, {
      headers: { Accept: 'text/event-stream', ...(token && { Authorization: `Bearer ${token}` }) },
      signal: AbortSignal.any([signal, AbortSignal.timeout(connectionMs)]),
    });
  }
}

/** The events of a server-sent event stream, in the groups they arrive in. */
export async function* readEvents(
  body: ReadableStream<Uint8Array>,
): AsyncGenerator<SessionEvent[], void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let pending = '';
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) {
        return;
      }
      pending += decoder.decode(value, { stream: true });
      const blocks = pending.split('\n\n');
      pending = blocks.pop() ?? '';
      const events = blocks.flatMap(parseEvent);
      if (events.length > 0) {
        yield events;
      }
    }
  } finally {
    void reader.cancel().catch(() => undefined);
  }
}

function parseEvent(block: string): SessionEvent[] {
  const data = block
    .split('\n')
    .filter((line) => line.startsWith('data:'))
    .map((line) => line.slice('data:'.length).trimStart())
    .join('\n');
  return data ? [JSON.parse(data) as SessionEvent] : [];
}

function wait(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener('abort', done);
  });
}
