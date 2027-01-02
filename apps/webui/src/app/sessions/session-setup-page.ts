import { Component, computed, inject, input, linkedSignal, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCircleAlert, lucideCircleCheck, lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { PeopleApi } from '../api/people-api';
import { PermissionsApi } from '../api/permissions-api';
import { PageHeader } from '../delivery/page-header';
import { ProjectsApi } from '../delivery/projects-api';
import { RequestStatus } from '../shared/request-status';
import { WorkerPoolsApi } from '../worker-pools/worker-pools-api';
import { OutboundLabel } from './outbound-label';
import { ProfileForm } from './profile-form';
import {
  agentProblem,
  defaultAgentKey,
  defaultAgentProblem,
  lacksPoolKey,
  poolProblem,
} from './readiness';
import { shortDuration } from './session-words';
import { SandboxProfile, SessionsApi } from './sessions-api';

const poolKey = 'orchestration.worker_pool';
const profileKey = 'orchestration.default_sandbox_profile';

/**
 * What a Project's Sessions run with: the Worker Pool that runs them, the Sandbox Profile they
 * start from, and which Agents can work here. Each part says whether it is ready.
 */
@Component({
  selector: 'app-session-setup-page',
  imports: [
    NgIcon,
    RouterLink,
    HlmAlertImports,
    HlmBadgeImports,
    HlmButtonImports,
    HlmSpinnerImports,
    OutboundLabel,
    PageHeader,
    ProfileForm,
  ],
  providers: [provideIcons({ lucideCircleAlert, lucideCircleCheck, lucidePlus })],
  templateUrl: './session-setup-page.html',
})
export class SessionSetupPage {
  private readonly api = inject(SessionsApi);
  private readonly pools = inject(WorkerPoolsApi);
  private readonly projects = inject(ProjectsApi);
  private readonly people = inject(PeopleApi);
  private readonly permissions = inject(PermissionsApi);

  readonly projectId = input.required<string>();
  protected readonly showArchived = signal(false);

  protected readonly data = resource({
    params: () => ({ id: this.projectId(), archived: this.showArchived() }),
    loader: async ({ params }) => {
      const project = await this.projects.project(params.id);
      const [setup, profiles, pools, poolSetting, storedPool, storedProfile, storedAgent, granted] =
        await Promise.all([
          this.api.setup(params.id),
          this.api.profiles(params.id, params.archived),
          this.pools.list().catch(() => []),
          this.projects.resolved(project, poolKey),
          this.projects.stored(project, poolKey),
          this.projects.stored(project, profileKey),
          this.projects.stored(project, defaultAgentKey),
          this.permissions.granted(params.id, [
            'sandbox_profile.manage',
            'worker_pool.manage',
            'grant.manage',
            'session.manage',
          ]),
        ]);
      return {
        project,
        setup,
        profiles,
        pools,
        poolSetting,
        storedPool,
        storedProfile,
        storedAgent,
        granted,
      };
    },
  });
  /** What was loaded last, kept while it is read again after a change. */
  protected readonly loaded = linkedSignal<
    ReturnType<typeof this.data.value>,
    ReturnType<typeof this.data.value>
  >({
    source: () => (this.data.hasValue() ? this.data.value() : undefined),
    computation: (value, previous) => value ?? previous?.value,
  });
  protected readonly failure = computed(() => {
    const error = this.data.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  private can(permission: string): boolean {
    const loaded = this.loaded();
    return !!loaded && !loaded.project.archived_at && loaded.granted.has(permission);
  }
  protected readonly canProfiles = computed(() => this.can('sandbox_profile.manage'));
  protected readonly canPool = computed(() => this.can('worker_pool.manage'));
  protected readonly canDefaultAgent = computed(() => this.can('session.manage'));
  protected readonly canGrant = computed(() => this.can('grant.manage'));

  protected readonly pool = computed(() => {
    const setup = this.loaded()?.setup;
    return setup?.worker_pools.find((p) => p.id === setup.worker_pool_id) ?? null;
  });
  protected readonly poolProblem = computed(() => {
    const pool = this.pool();
    return pool ? poolProblem(pool) : 'No Worker Pool is chosen, so Sessions can’t start.';
  });
  /** Where the pool comes from, when the Project does not set its own. */
  protected readonly inheritedFrom = computed(() => {
    const level = this.loaded()?.poolSetting.level;
    return level === 'workspace' ? 'Workspace' : level === 'organization' ? 'Organisation' : null;
  });
  protected readonly agents = computed(() =>
    (this.loaded()?.setup.agents ?? []).map((agent) => ({
      ...agent,
      problem: agentProblem(agent, this.pool()),
      lacksKey: agent.has_access && lacksPoolKey(agent, this.pool()),
    })),
  );
  protected readonly defaultAgentProblem = computed(() => {
    const setup = this.loaded()?.setup;
    return setup ? defaultAgentProblem(setup.default_agent) : null;
  });
  /** The Agents to choose the default from; the one chosen stays listed while it is suspended. */
  protected readonly defaultAgentChoices = computed(() => {
    const loaded = this.loaded();
    const chosen = loaded?.setup.default_agent;
    const choices = (loaded?.setup.agents ?? []).map((a) => ({ id: a.id, name: a.display_name }));
    if (loaded?.storedAgent && chosen?.problem === 'inactive') {
      choices.push({ id: chosen.agent_id, name: `${chosen.display_name} (suspended)` });
    }
    return choices;
  });
  protected readonly defaultProfileId = computed(
    () => this.loaded()?.setup.sandbox_profile?.id ?? null,
  );

  protected readonly poolRequest = new RequestStatus();
  protected readonly profileRequest = new RequestStatus();
  protected readonly defaultAgentRequest = new RequestStatus();
  protected readonly grantRequest = new RequestStatus();
  /** The profile being changed, or `new`. */
  protected readonly editing = signal<string | null>(null);
  protected readonly duration = shortDuration;

  protected async choosePool(event: Event): Promise<void> {
    const select = event.target as HTMLSelectElement;
    const loaded = this.loaded();
    if (!loaded) {
      return;
    }
    const version = loaded.storedPool?.version ?? 0;
    await this.poolRequest.run(() =>
      select.value
        ? this.projects.set(loaded.project, poolKey, select.value, version)
        : this.projects.clear(loaded.project, poolKey, version),
    );
    this.data.reload();
  }

  protected async chooseDefaultAgent(event: Event): Promise<void> {
    const select = event.target as HTMLSelectElement;
    const agentId = select.value;
    const loaded = this.loaded();
    if (!loaded) {
      return;
    }
    const stored = loaded.storedAgent;
    const version = stored?.version ?? 0;
    const saved = await this.defaultAgentRequest.run(() =>
      agentId
        ? this.projects.set(loaded.project, defaultAgentKey, agentId, version)
        : this.projects.clear(loaded.project, defaultAgentKey, version),
    );
    if (!saved) {
      select.value = typeof stored?.value === 'string' ? stored.value : '';
    }
    this.data.reload();
  }

  protected async profileSaved(profile: SandboxProfile): Promise<void> {
    const first = this.editing() === 'new' && !this.defaultProfileId();
    this.editing.set(null);
    // The first profile is no use until it is the default, so it becomes that.
    if (first) {
      await this.makeDefault(profile);
    } else {
      this.data.reload();
    }
  }

  protected async makeDefault(profile: SandboxProfile): Promise<void> {
    const loaded = this.loaded();
    if (!loaded) {
      return;
    }
    await this.profileRequest.run(() =>
      this.projects.set(loaded.project, profileKey, profile.id, loaded.storedProfile?.version ?? 0),
    );
    this.data.reload();
  }

  protected async archive(profile: SandboxProfile, archive: boolean): Promise<void> {
    await this.profileRequest.run(() => this.api.archiveProfile(profile.id, archive));
    this.data.reload();
  }

  protected async giveAccess(agentId: string): Promise<void> {
    await this.grantRequest.run(() => this.people.grantRole(agentId, 'member', this.projectId()));
    this.data.reload();
  }
}
