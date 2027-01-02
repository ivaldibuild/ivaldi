import { Component, computed, inject, input, resource } from '@angular/core';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { AgentsApi } from '../api/agents-api';
import { ApiError } from '../api/api-client';
import { ProjectsApi } from '../delivery/projects-api';
import { defaultAgentKey } from '../sessions/readiness';
import { RequestStatus } from '../shared/request-status';

/**
 * Chooses the Agent that works in a Workspace's Projects when nobody picked one. A Project can
 * choose its own on its Session setup page.
 */
@Component({
  selector: 'app-workspace-default-agent',
  imports: [HlmFieldImports],
  host: { class: 'block' },
  template: `
    @if (loaded(); as data) {
      <div hlmField class="max-w-120">
        <label hlmFieldLabel for="workspace-default-agent">Default Agent for its Projects</label>
        <select
          id="workspace-default-agent"
          class="border-input bg-background text-foreground h-9 border px-2"
          aria-describedby="workspace-default-agent-hint"
          [disabled]="request.saving()"
          (change)="choose($event)"
        >
          <option value="" [selected]="!data.stored">None</option>
          @for (agent of data.agents; track agent.id) {
            <option [value]="agent.id" [selected]="agent.id === data.stored?.value">
              {{ agent.display_name }}{{ agent.status === 'active' ? '' : ' (suspended)' }}
            </option>
          }
        </select>
        <p id="workspace-default-agent-hint" class="text-muted-foreground text-[13px]">
          Works when nobody picked an Agent. Each Project can choose its own, and the Agent still
          needs a role on the Project. Saved as soon as you choose.
        </p>
      </div>
    }
    @if (failure(); as message) {
      <p role="alert" class="text-destructive-text text-sm">{{ message }}</p>
    }
  `,
})
export class WorkspaceDefaultAgent {
  private readonly agents = inject(AgentsApi);
  private readonly settings = inject(ProjectsApi);

  readonly workspaceId = input.required<string>();

  private readonly data = resource({
    params: () => this.workspaceId(),
    loader: async ({ params }) => {
      const [agents, stored] = await Promise.all([
        this.agents.list(true),
        this.settings.stored({ workspace_id: params }, defaultAgentKey),
      ]);
      // A suspended Agent can't be chosen, but one chosen before stays in view.
      return {
        stored,
        agents: agents.filter((a) => a.status === 'active' || a.id === stored?.value),
      };
    },
  });
  protected readonly loaded = computed(() => (this.data.hasValue() ? this.data.value() : null));
  protected readonly request = new RequestStatus();
  protected readonly failure = computed(() => {
    const error = this.data.error();
    return (
      this.request.error() ??
      (error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null)
    );
  });

  protected async choose(event: Event): Promise<void> {
    const select = event.target as HTMLSelectElement;
    const agentId = select.value;
    const at = { workspace_id: this.workspaceId() };
    const stored = this.loaded()?.stored;
    const version = stored?.version ?? 0;
    const saved = await this.request.run(() =>
      agentId
        ? this.settings.set(at, defaultAgentKey, agentId, version)
        : this.settings.clear(at, defaultAgentKey, version),
    );
    if (!saved) {
      select.value = typeof stored?.value === 'string' ? stored.value : '';
    }
    this.data.reload();
  }
}
