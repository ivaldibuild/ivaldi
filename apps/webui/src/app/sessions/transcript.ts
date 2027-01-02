import type { SessionEvent } from './session-events';
import type { ContinuedPullRequest, SessionStatus } from './sessions-api';

/** A step is `unfinished` when the Session ended before the step did. */
export type StepState = 'running' | 'done' | 'failed' | 'unfinished';

/** Something the worker or the Agent did, shown as one line that opens onto its details. */
export interface Step {
  kind: 'step';
  key: string;
  at: string;
  endedAt: string | null;
  /** What it did, such as "Ran". */
  action: string;
  /** What it did it to, such as a command or a path. */
  subject: string;
  /** The Source or acceptance criterion it was about; the page shows its name. */
  subjectId: string | null;
  note: string;
  /** The tool the Agent called; empty for the worker's own steps. */
  tool: string;
  state: StepState;
  input: string;
  output: string;
}

export type Entry =
  | Step
  | { kind: 'message'; key: string; at: string; text: string }
  | {
      kind: 'steer';
      key: string;
      at: string;
      text: string;
      principalId: string;
      /** The comment it was written in, when it was not sent from Ivaldi. */
      commentUrl: string | null;
    }
  | Asked
  | Proposed
  | { kind: 'approval'; key: string; at: string; principalId: string }
  | { kind: 'error'; key: string; at: string; text: string }
  | { kind: 'status'; key: string; at: string; status: SessionStatus }
  | { kind: 'note'; key: string; at: string; text: string }
  | { kind: 'continued'; key: string; at: string; sessionId: string }
  | {
      kind: 'pull_request';
      key: string;
      at: string;
      pullRequest: PullRequest;
      change: PullRequestChange;
    };

/** `closed` means without being merged. */
export type PullRequestStatus = 'open' | 'merged' | 'closed';
/** What happened to a pull request, as an entry says it. */
export type PullRequestChange = 'Opened' | 'Added commits to' | 'Merged' | 'Closed' | 'Reopened';

/** A question the Agent stopped for. Its answer is the `steer` entry that follows. */
export interface Asked {
  kind: 'question';
  key: string;
  at: string;
  text: string;
  choices: string[];
  answered: boolean;
}

/** `replaced` means that a newer plan came before anyone decided on this one. */
export type PlanState = 'waiting' | 'approved' | 'changes' | 'replaced';

/** A plan the Agent stopped with, for a person to decide on. */
export interface Proposed {
  kind: 'plan';
  key: string;
  at: string;
  id: string;
  text: string;
  state: PlanState;
}

export interface PullRequest {
  url: string;
  number: number;
  base: string;
  sourceId: string;
  changeId: string | null;
  commits: string[];
  status: PullRequestStatus;
}

export interface Usage {
  tokens: number;
  costUsd: number;
}

/** What a Session's log adds up to. */
export interface Transcript {
  entries: Entry[];
  /** The plan that was approved, or the steps the Agent has reported since. */
  plan: string;
  pullRequests: PullRequest[];
  usage: Usage | null;
}

/** Tools whose own event says the same thing better, unless the call failed. */
const reportedByEvent = new Set(['update_plan', 'open_pull_request', 'ask_question']);

/**
 * Turns a Session's events into what a person reads. A step's start and end are separate events
 * and become one entry, and usage, plans and pull requests also become totals. The pull requests
 * it `continues` were opened by an earlier Session.
 */
export function transcript(
  events: SessionEvent[],
  continues: ContinuedPullRequest[] = [],
): Transcript {
  const out: Transcript = {
    entries: [],
    plan: '',
    pullRequests: continues.map((pr) => readPullRequest({ ...pr })),
    usage: null,
  };
  const untouched = new Set(continues.map((pr) => pr.url));
  const calls = new Map<string, Step>();
  let setup: Step | null = null;
  const questions = new Map<string, Asked>();
  let proposed: Proposed | null = null;
  let started = false;
  let ended = false;

  for (const event of events) {
    const { body, occurred_at: at } = event;
    const key = String(event.sequence);
    switch (event.kind) {
      case 'message':
        if (text(body['text']).trim()) {
          out.entries.push({ kind: 'message', key, at, text: text(body['text']) });
        }
        break;
      case 'question': {
        const choices = Array.isArray(body['choices']) ? body['choices'].map(text) : [];
        const asked: Asked = {
          kind: 'question',
          key,
          at,
          text: text(body['text']),
          choices,
          answered: false,
        };
        questions.set(text(body['id']), asked);
        out.entries.push(asked);
        break;
      }
      case 'steer': {
        const asked = questions.get(text(body['question_id']));
        if (asked) {
          asked.answered = true;
        }
        if (proposed && proposed.id === body['question_id']) {
          proposed.state = 'changes';
        }
        out.entries.push({
          kind: 'steer',
          key,
          at,
          text: text(body['message']),
          principalId: text(body['principal_id']),
          commentUrl: webAddress(body['comment_url']),
        });
        break;
      }
      case 'plan_proposed': {
        const plan = text(body['text']);
        // The plan is what the Agent said last.
        const said = out.entries.filter((e) => e.kind === 'message').at(-1);
        if (said?.text.trim() === plan.trim()) {
          out.entries.splice(out.entries.indexOf(said), 1);
        }
        if (proposed?.state === 'waiting') {
          proposed.state = 'replaced';
        }
        proposed = { kind: 'plan', key, at, id: text(body['id']), text: plan, state: 'waiting' };
        out.entries.push(proposed);
        break;
      }
      case 'plan_approved':
        if (proposed) {
          proposed.state = 'approved';
          out.plan = proposed.text;
        }
        out.entries.push({ kind: 'approval', key, at, principalId: text(body['principal_id']) });
        break;
      case 'error':
        out.entries.push({ kind: 'error', key, at, text: text(body['error']) });
        break;
      case 'status_changed': {
        const status = text(body['status']) as SessionStatus;
        // The question or plan and its answer already say that it waited and went on.
        if (status !== 'waiting' && !(status === 'running' && started)) {
          out.entries.push({ kind: 'status', key, at, status });
        }
        started ||= status === 'running';
        ended = ['succeeded', 'failed', 'cancelled'].includes(status);
        break;
      }
      case 'setup':
        if (setup && setup.input === text(body['command']) && setup.state === 'running') {
          finishSetup(setup, body, at);
          setup = null;
        } else {
          setup = setupStep(key, body, at);
          out.entries.push(setup);
          if ('error' in body) {
            finishSetup(setup, body, at);
            setup = null;
          }
        }
        break;
      case 'tool_call': {
        const step = toolStep(key, body, at);
        calls.set(text(body['id']), step);
        out.entries.push(step);
        break;
      }
      case 'tool_result': {
        const step = calls.get(text(body['id'])) ?? toolStep(key, body, at);
        if (!calls.has(text(body['id']))) {
          out.entries.push(step);
        }
        finishTool(step, body, at);
        break;
      }
      case 'usage':
        out.usage = addUsage(out.usage, body);
        break;
      case 'plan_updated':
        out.entries.push({
          kind: 'note',
          key,
          at,
          text: proposed ? 'Updated its steps' : out.plan ? 'Updated its plan' : 'Made a plan',
        });
        out.plan = text(body['plan']);
        break;
      case 'pull_request': {
        const pullRequest = readPullRequest(body);
        const known = out.pullRequests.findIndex((p) => p.url === pullRequest.url);
        if (known < 0) {
          out.pullRequests.push(pullRequest);
          out.entries.push({ kind: 'pull_request', key, at, pullRequest, change: 'Opened' });
        } else {
          out.pullRequests[known] = { ...pullRequest, status: out.pullRequests[known].status };
          if (untouched.delete(pullRequest.url)) {
            const change = 'Added commits to';
            out.entries.push({ kind: 'pull_request', key, at, pullRequest, change });
          }
        }
        break;
      }
      // This can come long after the Session has ended.
      case 'pull_request_changed': {
        const status = text(body['status']) as PullRequestStatus;
        const known = out.pullRequests.findIndex((p) => p.url === text(body['url']));
        if (known >= 0) {
          const pullRequest = { ...out.pullRequests[known], status };
          out.pullRequests[known] = pullRequest;
          const change = pullRequestChanges[status];
          out.entries.push({ kind: 'pull_request', key, at, pullRequest, change });
        }
        break;
      }
      case 'continued':
        out.entries.push({ kind: 'continued', key, at, sessionId: text(body['session_id']) });
        break;
      default:
        out.entries.push({ kind: 'note', key, at, text: sentence(event.kind) });
    }
  }

  out.entries = out.entries.filter((entry) => entry.kind !== 'step' || !isRepeated(entry));
  if (ended) {
    for (const entry of out.entries) {
      if (entry.kind === 'step' && entry.state === 'running') {
        entry.state = 'unfinished';
      }
    }
  }
  return out;
}

const pullRequestChanges: Record<PullRequestStatus, PullRequestChange> = {
  open: 'Reopened',
  merged: 'Merged',
  closed: 'Closed',
};

function isRepeated(step: Step): boolean {
  return reportedByEvent.has(step.tool) && step.state !== 'failed';
}

const setupActions: Record<string, [doing: string, did: string, couldNot: string]> = {
  clone: ['Cloning', 'Cloned', 'Couldn’t clone'],
  checkout: ['Making the branch in', 'Made the branch in', 'Couldn’t make the branch in'],
  setup: ['Setting up:', 'Set up:', 'Setup failed:'],
};

function setupStep(key: string, body: SessionEvent['body'], at: string): Step {
  const step = text(body['step']);
  const command = text(body['command']);
  // Only a checkout that no Source can do names none.
  const base = step === 'checkout' && !body['source'] ? text(body['base_ref']) : '';
  return {
    kind: 'step',
    key,
    at,
    endedAt: null,
    action: base ? 'Looking for' : (setupActions[step]?.[0] ?? sentence(step)),
    subject: step === 'setup' ? command : base,
    subjectId: text(body['source']) || null,
    note: body['base_ref_missing'] ? 'from its default branch, as it lacks the one asked for' : '',
    tool: '',
    state: 'running',
    input: command,
    output: '',
  };
}

function finishSetup(step: Step, body: SessionEvent['body'], at: string): void {
  const failed = 'error' in body || body['exit_code'] !== 0;
  step.state = failed ? 'failed' : 'done';
  step.endedAt = at;
  step.output = text(body['error']) || text(body['output']);
  if (body['truncated']) {
    step.output = `… earlier output left out\n${step.output}`;
  }
  const [, did, couldNot] = setupActions[text(body['step'])] ?? [];
  if (failed && text(body['step']) === 'checkout' && !body['source']) {
    step.action = 'No repository has the branch';
    return;
  }
  step.action = (failed ? couldNot : did) ?? step.action;
}

/** How a tool reads while it runs, once it has, and when it could not. */
interface ToolWords {
  doing: string;
  did: string;
  couldNot?: string;
  /** The part of its input that says what it worked on. */
  subject: string[];
}

const running: ToolWords = { doing: 'Running', did: 'Ran', subject: ['command'] };
const editingFiles: ToolWords = { doing: 'Editing files', did: 'Edited files', subject: [] };
const delegating: ToolWords = {
  doing: 'Giving a subagent',
  did: 'Gave a subagent',
  subject: ['description'],
};

const tools: Record<string, ToolWords> = {
  shell: running,
  bash: running,
  read: { doing: 'Reading', did: 'Read', subject: ['filePath', 'path'] },
  write: { doing: 'Writing', did: 'Wrote', subject: ['filePath', 'path'] },
  edit: { doing: 'Editing', did: 'Edited', subject: ['filePath', 'path'] },
  patch: editingFiles,
  apply_patch: editingFiles,
  grep: { doing: 'Searching for', did: 'Searched for', subject: ['pattern'] },
  glob: { doing: 'Looking for files', did: 'Looked for files', subject: ['pattern'] },
  list: { doing: 'Listing', did: 'Listed', subject: ['path'] },
  webfetch: { doing: 'Fetching', did: 'Fetched', subject: ['url'] },
  task: delegating,
  subagent: delegating,
  get_work_item: { doing: 'Reading the Work Item', did: 'Read the Work Item', subject: [] },
  update_plan: {
    doing: 'Reporting its plan',
    did: 'Reported its plan',
    couldNot: 'Couldn’t report its plan',
    subject: [],
  },
  propose_criterion_met: {
    doing: 'Saying this is met:',
    did: 'Says this is met:',
    couldNot: 'Couldn’t say a criterion is met',
    subject: [],
  },
  open_pull_request: {
    doing: 'Opening a pull request',
    did: 'Opened a pull request',
    couldNot: 'Couldn’t open a pull request',
    subject: ['title'],
  },
  ask_question: {
    doing: 'Asking a question',
    did: 'Asked a question',
    couldNot: 'Couldn’t ask a question',
    subject: [],
  },
};

/** The harness reports a command that ran and failed as a success that ends with its exit code. */
const exitCode = /\nExit code: (\d+)\s*$/;

function finishTool(step: Step, body: SessionEvent['body'], at: string): void {
  const code = step.tool === 'shell' ? (exitCode.exec(text(body['output']))?.[1] ?? '0') : '0';
  const words = tools[step.tool];
  step.state = body['failed'] || code !== '0' ? 'failed' : 'done';
  step.note = code === '0' ? '' : `exit code ${code}`;
  step.output = text(body['output']);
  step.endedAt = at;
  if (words) {
    step.action = body['failed'] ? (words.couldNot ?? words.did) : words.did;
  }
}

function toolStep(key: string, body: SessionEvent['body'], at: string): Step {
  // Ivaldi's own tools reach the harness under its MCP server's name.
  const name = text(body['tool']).replace(/^ivaldi_/, '');
  const input = body['input'];
  const known = tools[name];
  const fields = isRecord(input) ? input : {};
  const subject = known?.subject.map((field) => text(fields[field])).find(Boolean) ?? '';
  return {
    kind: 'step',
    key,
    at,
    endedAt: null,
    action: known?.doing ?? `Used ${name}`,
    subject,
    subjectId: text(fields['criterion_id']) || null,
    note: '',
    tool: name,
    state: 'running',
    input: showInput(name, fields, input),
    output: '',
  };
}

/** A command as it was typed; any other input as its fields. */
function showInput(name: string, fields: Record<string, unknown>, input: unknown): string {
  if (name === 'shell' || name === 'bash') {
    return text(fields['command']);
  }
  if (isRecord(input)) {
    return Object.entries(input)
      .map(([field, value]) => `${field}: ${typeof value === 'string' ? value : show(value)}`)
      .join('\n');
  }
  return input === undefined || input === null ? '' : show(input);
}

function readPullRequest(body: SessionEvent['body']): PullRequest {
  return {
    url: text(body['url']),
    number: Number(body['number']) || 0,
    base: text(body['base']),
    sourceId: text(body['source_id']),
    changeId: text(body['change_id']) || null,
    commits: Array.isArray(body['commits']) ? body['commits'].map(String) : [],
    status: 'open',
  };
}

function addUsage(total: Usage | null, body: SessionEvent['body']): Usage {
  const count = (field: string) => Number(body[field]) || 0;
  return {
    tokens:
      (total?.tokens ?? 0) +
      count('input_tokens') +
      count('output_tokens') +
      count('cache_read_tokens') +
      count('cache_write_tokens'),
    costUsd: (total?.costUsd ?? 0) + count('cost_usd'),
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function text(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

/** An address that is safe to link to. */
function webAddress(value: unknown): string | null {
  return /^https?:\/\//.test(text(value)) ? text(value) : null;
}

function show(value: unknown): string {
  return JSON.stringify(value, null, 2);
}

function sentence(kind: string): string {
  const words = kind.replaceAll('_', ' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}
