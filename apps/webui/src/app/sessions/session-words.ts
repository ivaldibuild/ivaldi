import type { PullRequestStatus } from './transcript';
import type { Outbound, Session, SessionStatus } from './sessions-api';

export const sessionStatuses: Record<SessionStatus, string> = {
  queued: 'Queued',
  provisioning: 'Preparing',
  running: 'Running',
  waiting: 'Waiting for an answer',
  succeeded: 'Finished',
  failed: 'Failed',
  cancelled: 'Stopped',
};

/** The status in words, which say what a waiting Session waits for. */
export function statusLabel(session: Pick<Session, 'status' | 'question'>): string {
  return session.status === 'waiting' && session.question?.kind === 'plan'
    ? 'Waiting for approval'
    : sessionStatuses[session.status];
}

/** A Session that has ended keeps its status for good. */
export function hasEnded(status: SessionStatus): boolean {
  return status === 'succeeded' || status === 'failed' || status === 'cancelled';
}

/** What happened, and what to do about it. */
interface Failure {
  what: string;
  next: string;
  /** Whether the Project's Session setup is where to put it right. */
  inSetup?: boolean;
}

const failures: Record<string, Failure> = {
  invalid_spec: {
    what: 'The Session could not be handed to a worker.',
    next: 'Check that its Sources are still connected, then try again.',
  },
  harness_failed: {
    what: 'The Agent’s harness stopped with an error, or the model did not answer.',
    next: 'The last error in the activity below says why.',
  },
  limit_reached: {
    what: 'The Agent reached its turn or cost limit.',
    next: 'Raise the Agent’s limit, or give it a smaller task, then try again.',
  },
  push_failed: {
    what: 'The Agent finished, but its commits could not be pushed.',
    next: 'Check that Ivaldi’s App may write to the repository, then try again.',
  },
  unsupported_mode: {
    what: 'The worker is too old to run a Session that waits for its plan to be approved.',
    next: 'Update the worker, or start a Session that works straight away.',
  },
  unsupported_harness: {
    what: 'The worker doesn’t have the Agent’s harness.',
    next: 'Upgrade the worker, or change the Agent’s harness.',
  },
  worker_stopped: {
    what: 'The worker running it was shut down.',
    next: 'Work it had committed was pushed to its branch. Try again to start over.',
  },
  credentials_failed: {
    what: 'The worker couldn’t get the Session’s credentials.',
    next: 'Check the Connection to the repository’s account, then try again.',
  },
  repository_permission_missing: {
    what: 'Ivaldi’s GitHub App lacks a permission it needs on the repository.',
    next: 'Give the App “Read and write” for both Contents and Pull requests in its settings on GitHub, accept the change where it is installed, then try again.',
  },
  clone_failed: {
    what: 'A repository couldn’t be cloned, or none has the branch it was told to start from.',
    next: 'The activity below shows which, and what Git answered.',
  },
  setup_failed: {
    what: 'One of the Sandbox Profile’s setup commands failed.',
    next: 'Its output is in the activity below. Fix the command in the Sandbox Profile.',
    inSetup: true,
  },
  model_credential_missing: {
    what: 'The worker doesn’t have the model credential the Agent names.',
    next: 'Add it to the worker’s configuration, or run on another Worker Pool.',
    inSetup: true,
  },
  sandbox_failed: {
    what: 'The sandbox couldn’t be created.',
    next: 'The worker’s log says why. If it couldn’t start the base image, change it in the Sandbox Profile.',
    inSetup: true,
  },
  sandbox_key_refused: {
    what: 'The sandbox provider refused the worker’s key.',
    next: 'It may have expired, or lack a permission that the worker needs. The worker’s log says which request was refused. Replace the key where the Worker Pool or the worker reads it, then try again.',
  },
  sandbox_lost: {
    what: 'The worker lost its connection to the sandbox.',
    next: 'Work that was not pushed is gone. Try again.',
  },
  runner_lost: {
    what: 'The worker running it stopped answering.',
    next: 'Work that was not pushed is gone. Check that the worker is running, then try again.',
  },
  timed_out: {
    what: 'It ran for as long as the Sandbox Profile allows.',
    next: 'Allow more time in the Sandbox Profile, or give the Agent a smaller task.',
    inSetup: true,
  },
  unanswered: {
    what: 'Nobody answered the Agent’s question in time.',
    next: 'Start again with the answer in the instructions.',
  },
  plan_not_approved: {
    what: 'Nobody approved the Agent’s plan in time.',
    next: 'Nothing was changed. The plan is in the activity below. Try again to get a new one.',
  },
};

/** Why a Session failed, in words. A reason this version doesn't know is shown as it is. */
export function explainFailure(session: Session): Failure {
  const reason = session.status_reason ?? '';
  return (
    failures[reason] ?? {
      what: reason ? `The worker reported “${reason}”.` : 'The worker gave no reason.',
      next: 'The activity below shows what happened before.',
    }
  );
}

/** Whether a sandbox can reach the internet other than through Ivaldi's proxy. */
export const outboundWords: Record<Outbound, { label: string; detail: string }> = {
  blocked: {
    label: 'Internet blocked',
    detail: 'Sandboxes reach only the hosts their Sandbox Profile allows.',
  },
  open: {
    label: 'Internet may be open',
    detail:
      'The provider can’t promise that sandboxes reach only the hosts their Sandbox Profile allows. Don’t give Sessions here anything that must not leave.',
  },
  unknown: {
    label: 'Internet access unknown',
    detail: 'No connected worker says whether sandboxes can reach the internet.',
  },
};

/** A Go duration, such as 4h0m0s, as people write it: 4h. */
export function shortDuration(duration: string): string {
  return duration.replace(/(?<=[hm])0m(?=0s|$)/, '').replace(/(?<=[hm])0s$/, '');
}

export const pullRequestStatuses: Record<PullRequestStatus, string> = {
  open: 'Waiting for review',
  merged: 'Merged',
  closed: 'Closed without being merged',
};

export const pullRequestIcons: Record<PullRequestStatus, string> = {
  open: 'lucideGitPullRequest',
  merged: 'lucideGitMerge',
  closed: 'lucideGitPullRequestClosed',
};
