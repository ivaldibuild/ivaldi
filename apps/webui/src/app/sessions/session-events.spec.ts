import { TestBed } from '@angular/core/testing';
import { API_BASE_URL } from '../api-base-url';
import { Session as SignIn } from '../auth/session';
import { FeedState, SessionEvent, SessionEvents } from './session-events';

const encoder = new TextEncoder();
/** An event stream sent in the given pieces, however they cut the events. */
const stream = (...pieces: string[]) =>
  new Response(
    new ReadableStream({
      start(controller) {
        pieces.forEach((piece) => controller.enqueue(encoder.encode(piece)));
        controller.close();
      },
    }),
  );
const sse = (sequence: number) => `id: ${sequence}\ndata: {"sequence":${sequence}}\n\n`;

describe('SessionEvents', () => {
  const answers = vi.fn<(url: string, init: RequestInit) => Promise<Response>>();
  let states: FeedState[];
  let sequences: number[];

  async function follow() {
    states = [];
    sequences = [];
    TestBed.configureTestingModule({
      providers: [
        { provide: API_BASE_URL, useValue: 'https://cp.test' },
        { provide: SignIn, useValue: { accessToken: async () => 'token' } },
      ],
    });
    await TestBed.inject(SessionEvents).follow(
      'ses_1',
      {
        state: (state) => states.push(state),
        events: (events: SessionEvent[]) => sequences.push(...events.map((e) => e.sequence)),
      },
      new AbortController().signal,
    );
  }
  const asked = () => answers.mock.calls.map(([url]) => new URL(url).searchParams.get('after'));

  beforeEach(() => {
    answers.mockReset();
    vi.stubGlobal('fetch', answers);
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('reads events cut anywhere, and goes on after the last one until the Session ends', async () => {
    const cut = sse(2);
    answers
      .mockResolvedValueOnce(stream(sse(1) + cut.slice(0, 12), cut.slice(12)))
      .mockResolvedValueOnce(stream(sse(2) + sse(3)))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    await follow();
    expect(sequences).toEqual([1, 2, 3]);
    expect(asked()).toEqual(['0', '2', '3']);
    expect(states.at(-1)).toBe('ended');
    expect(answers.mock.calls[0][1].headers).toMatchObject({ Authorization: 'Bearer token' });
  });

  it('reconnects after a failure, and gives up when it is refused', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    answers
      .mockRejectedValueOnce(new TypeError('offline'))
      .mockResolvedValueOnce(new Response(null, { status: 403 }));
    const following = follow();
    await vi.advanceTimersByTimeAsync(1000);
    await following;
    expect(states).toEqual(['connecting', 'reconnecting', 'refused']);
  });
});
