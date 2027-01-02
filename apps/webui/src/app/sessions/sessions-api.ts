import { inject, Service } from '@angular/core';
import { ApiClient, Page } from '../api/api-client';
import type { components } from '../api/schema.gen';

type Schemas = components['schemas'];

/** One run of an Agent on a Work Item. */
export type Session = Schemas['Session'];
export type SessionStatus = Session['status'];
export type ContinuedPullRequest = Schemas['ContinuedPullRequest'];
export type Question = NonNullable<Session['question']>;
export type StartSession = Omit<Schemas['StartSessionInput'], '$schema'>;
export type SandboxProfile = Schemas['SandboxProfile'];
export type SandboxProfileInput = Omit<Schemas['ProfileInput'], '$schema'>;
export type Outbound = Schemas['PoolSummary']['outbound'];

/** The pool that runs a Session, described by the workers that could take one now. */
export type PoolSummary = Omit<Schemas['PoolSummary'], 'model_credentials'> & {
  /** Null when a worker does not say which credentials it has. */
  model_credentials: string[] | null;
};

/** The Agent that works in a Project when nobody picked one. */
export type DefaultAgent = Schemas['DefaultAgent'];

export type SetupAgent = Schemas['SetupAgent'];

/** What a new Session in a Project would get. */
export type SessionSetup = Omit<Schemas['Setup'], 'sandbox_profile' | 'worker_pools'> & {
  sandbox_profile: SandboxProfile | null;
  worker_pools: PoolSummary[];
};

const session = (id: string) => `/sessions/${encodeURIComponent(id)}`;
const project = (id: string) => `/projects/${encodeURIComponent(id)}`;
const workItem = (id: string) => `/work-items/${encodeURIComponent(id)}/sessions`;
const profile = (id: string) => `/sandbox-profiles/${encodeURIComponent(id)}`;

/** Starting, reading, and steering Sessions, and the Sandbox Profiles they start from. */
@Service()
export class SessionsApi {
  private readonly api = inject(ApiClient);

  get(id: string): Promise<Session> {
    return this.api.get(session(id));
  }

  /** The Work Item's Sessions, newest first. */
  forWorkItem(workItemId: string): Promise<Page<Session>> {
    return this.api.get(`${workItem(workItemId)}?limit=20`);
  }

  start(workItemId: string, input: StartSession): Promise<Session> {
    return this.api.send('POST', workItem(workItemId), input);
  }

  stop(id: string): Promise<Session> {
    return this.api.send('POST', `${session(id)}/stop`);
  }

  steer(id: string, message: string): Promise<Session> {
    return this.api.send('POST', `${session(id)}/messages`, { message });
  }

  /** Lets the Session carry out its plan, which is the question with this ID. */
  approvePlan(id: string, questionId: string): Promise<Session> {
    return this.api.send('POST', `${session(id)}/plan/approve`, { question_id: questionId });
  }

  /** The Worker Pool that runs the Session. */
  pool(id: string): Promise<PoolSummary> {
    return this.api.get(`${session(id)}/worker-pool`);
  }

  setup(projectId: string): Promise<SessionSetup> {
    return this.api.get(`${project(projectId)}/session-setup`);
  }

  profiles(projectId: string, includeArchived = false): Promise<SandboxProfile[]> {
    const query = new URLSearchParams({ limit: '100' });
    if (includeArchived) {
      query.set('include_archived', 'true');
    }
    return this.api.list(`${project(projectId)}/sandbox-profiles?${query}`);
  }

  profile(id: string): Promise<SandboxProfile> {
    return this.api.get(profile(id));
  }

  createProfile(projectId: string, input: SandboxProfileInput): Promise<SandboxProfile> {
    return this.api.send('POST', `${project(projectId)}/sandbox-profiles`, input);
  }

  updateProfile(id: string, input: SandboxProfileInput): Promise<SandboxProfile> {
    return this.api.send('PATCH', profile(id), input);
  }

  archiveProfile(id: string, archive: boolean): Promise<SandboxProfile> {
    return this.api.send('POST', `${profile(id)}/${archive ? 'archive' : 'restore'}`);
  }
}
