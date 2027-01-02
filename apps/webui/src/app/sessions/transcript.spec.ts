import type { SessionEvent } from './session-events';
import { Step, transcript } from './transcript';

let sequence = 0;
const event = (kind: string, body: Record<string, unknown>, second = 0) =>
  ({
    sequence: ++sequence,
    kind,
    occurred_at: `2026-12-01T10:00:${String(second).padStart(2, '0')}Z`,
    body,
  }) as SessionEvent;
const steps = (events: SessionEvent[]) =>
  transcript(events).entries.filter((e): e is Step => e.kind === 'step');

describe('transcript', () => {
  it('joins the start and end of a setup command, and keeps why it failed', () => {
    const [clone, setup] = steps([
      event('setup', { step: 'clone', source: 'src_1', command: 'git clone' }),
      event('setup', { step: 'clone', source: 'src_1', command: 'git clone', exit_code: 0 }, 3),
      event('setup', { step: 'setup', command: 'make deps' }, 4),
      event('setup', { step: 'setup', command: 'make deps', exit_code: 2, output: 'no rule' }, 5),
    ]);
    expect(clone).toMatchObject({ action: 'Cloned', subjectId: 'src_1', state: 'done' });
    expect(setup).toMatchObject({
      action: 'Setup failed:',
      subject: 'make deps',
      state: 'failed',
      output: 'no rule',
    });
  });

  it('says no repository has the branch when none does', () => {
    const [step] = steps([
      event('setup', { step: 'checkout', base_ref: 'nowhere', error: 'no Source has it' }),
    ]);
    expect(step).toMatchObject({ action: 'No repository has the branch', subject: 'nowhere' });
  });

  it('matches tool results to their calls, and reads a failed command from its exit code', () => {
    const [test, read] = steps([
      event('tool_call', { id: 'a', tool: 'shell', input: { command: 'npm test' } }),
      event('tool_call', { id: 'b', tool: 'read', input: { filePath: 'a.ts' } }),
      event('tool_result', { id: 'b', output: 'text' }),
      event('tool_result', { id: 'a', output: 'not found\n\nExit code: 127' }),
    ]);
    expect(test).toMatchObject({
      action: 'Ran',
      subject: 'npm test',
      state: 'failed',
      note: 'exit code 127',
    });
    expect(read).toMatchObject({ action: 'Read', subject: 'a.ts', state: 'done' });
  });

  it('marks a step the Session never finished', () => {
    const [step] = steps([
      event('tool_call', { id: 'a', tool: 'shell', input: { command: 'sleep 99' } }),
      event('status_changed', { status: 'cancelled' }),
    ]);
    expect(step.state).toBe('unfinished');
  });

  it('shows the latest plan, one entry for each pull request, and the usage in total', () => {
    const pullRequest = {
      url: 'https://github.com/acme/app/pull/1',
      number: 1,
      source_id: 'src_1',
    };
    const result = transcript([
      event('tool_call', { id: 'a', tool: 'ivaldi_update_plan', input: { plan: 'First' } }),
      event('plan_updated', { plan: 'First' }),
      event('tool_result', { id: 'a', output: 'ok' }),
      event('plan_updated', { plan: 'Second' }),
      event('pull_request', pullRequest),
      event('pull_request', { ...pullRequest, commits: ['abc'], change_id: 'chg_1' }),
      event('usage', { input_tokens: 10, output_tokens: 5, cost_usd: 0.1 }),
      event('usage', { input_tokens: 1, cache_read_tokens: 4, cost_usd: 0.2 }),
    ]);
    expect(result.entries.map((e) => e.kind)).toEqual(['note', 'note', 'pull_request']);
    expect(result.plan).toBe('Second');
    expect(result.pullRequests).toMatchObject([{ number: 1, changeId: 'chg_1', commits: ['abc'] }]);
    expect(result.usage?.tokens).toBe(20);
    expect(result.usage?.costUsd).toBeCloseTo(0.3);
  });

  it('says what became of a pull request after the Session ended', () => {
    const url = 'https://github.com/acme/api/pull/1';
    const result = transcript([
      event('pull_request', { url, number: 1, commits: ['abc'] }),
      event('status_changed', { status: 'succeeded' }),
      event('pull_request_changed', { url, number: 1, status: 'closed' }),
      event('pull_request_changed', { url, number: 1, status: 'open' }),
      event('pull_request_changed', { url, number: 1, status: 'merged' }),
    ]);
    const changes = result.entries.flatMap((e) => (e.kind === 'pull_request' ? e.change : []));
    expect(changes).toEqual(['Opened', 'Closed', 'Reopened', 'Merged']);
    expect(result.pullRequests).toMatchObject([{ status: 'merged', commits: ['abc'] }]);
  });

  it('tells a pull request it continues from one it opened', () => {
    const url = 'https://github.com/acme/api/pull/1';
    const pr = { url, number: 1, source_id: 'src_1', base: 'main', branch: 'ivaldi/ses_0/fix' };
    const before = transcript([], [pr]);
    expect(before.pullRequests).toMatchObject([{ number: 1, status: 'open', commits: [] }]);
    const result = transcript(
      [
        event('pull_request', { url, number: 1, commits: ['abc'] }),
        event('pull_request', { url, number: 1, commits: ['abc', 'def'] }),
        event('pull_request_changed', { url, number: 1, status: 'merged' }),
        event('continued', { url, session_id: 'ses_2' }),
      ],
      [pr],
    );
    expect(result.entries).toMatchObject([
      { kind: 'pull_request', change: 'Added commits to' },
      { kind: 'pull_request', change: 'Merged' },
      { kind: 'continued', sessionId: 'ses_2' },
    ]);
  });

  it('links a message to the comment it came from', () => {
    const { entries } = transcript([
      event('steer', { message: 'Hi', principal_id: 'prn_1', comment_url: 'https://github.com/c' }),
      event('steer', { message: 'Hi', principal_id: 'prn_1' }),
    ]);
    expect(entries).toMatchObject([{ commentUrl: 'https://github.com/c' }, { commentUrl: null }]);
  });

  it('shows a question and its answer in place of the wait between them', () => {
    const { entries } = transcript([
      event('status_changed', { status: 'running' }),
      event('tool_call', { id: 'a', tool: 'ivaldi_ask_question', input: {} }),
      event('question', { id: 'qst_1', text: 'Which colour?', choices: ['Red', 'Blue'] }),
      event('status_changed', { status: 'waiting' }),
      event('tool_result', { id: 'a', output: 'ok' }),
      event('steer', { message: 'Blue', principal_id: 'prn_1', question_id: 'qst_1' }),
      event('status_changed', { status: 'running' }),
      event('question', { id: 'qst_2', text: 'How light?', choices: [] }),
      event('status_changed', { status: 'waiting' }),
    ]);
    expect(entries).toMatchObject([
      { kind: 'status', status: 'running' },
      { kind: 'question', text: 'Which colour?', choices: ['Red', 'Blue'], answered: true },
      { kind: 'steer', text: 'Blue' },
      { kind: 'question', text: 'How light?', answered: false },
    ]);
  });

  it('shows each plan once, with what became of it', () => {
    const plan = (id: string, text: string) => [
      event('message', { text: `${text}\n` }),
      event('usage', {}),
      event('plan_proposed', { id, kind: 'plan', text }),
      event('status_changed', { status: 'waiting' }),
    ];
    const { entries, plan: approved } = transcript([
      event('status_changed', { status: 'running' }),
      event('message', { text: 'Let me look.' }),
      ...plan('qst_1', 'Rewrite it'),
      event('steer', { message: 'Fix it instead', principal_id: 'prn_1', question_id: 'qst_1' }),
      ...plan('qst_2', 'Fix it'),
      ...plan('qst_3', 'Fix it well'),
      event('plan_approved', { question_id: 'qst_3', principal_id: 'prn_1' }),
      event('status_changed', { status: 'running' }),
    ]);
    expect(entries).toMatchObject([
      { kind: 'status', status: 'running' },
      { kind: 'message', text: 'Let me look.' },
      { kind: 'plan', text: 'Rewrite it', state: 'changes' },
      { kind: 'steer', text: 'Fix it instead' },
      { kind: 'plan', text: 'Fix it', state: 'replaced' },
      { kind: 'plan', text: 'Fix it well', state: 'approved' },
      { kind: 'approval', principalId: 'prn_1' },
    ]);
    expect(approved).toBe('Fix it well');
  });
});
