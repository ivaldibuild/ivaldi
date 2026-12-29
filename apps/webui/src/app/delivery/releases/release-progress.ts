import { Component, computed, input } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCheck, lucideCircleDashed, lucideClock, lucideLock } from '@ng-icons/lucide';
import { EnvironmentProgress, PhaseProgress, ReleaseProgress } from '../../api/models';
import { DeploymentStatusBadge, inFlight } from '../deployments/deployment-status';
import { problemsIn, promotionOf } from './promotion';

/** How far a Release has come in one Environment, in words and an icon. */
function stateOf(phase: PhaseProgress, environment: EnvironmentProgress) {
  const statuses = environment.targets.map((t) => t.deployment_status);
  if (statuses.some((s) => s && inFlight(s))) {
    return { icon: 'lucideClock', text: 'On its way' };
  }
  if (environment.succeeded) {
    return environment.targets.some((t) => t.current)
      ? { icon: 'lucideCheck', text: 'Runs here' }
      : { icon: 'lucideCheck', text: 'Ran here' };
  }
  if (environment.targets.length === 0) {
    return { icon: 'lucideCircleDashed', text: 'Not placed on a Target here' };
  }
  if (phase.status === 'waiting') {
    return { icon: 'lucideLock', text: 'Not open yet' };
  }
  return { icon: 'lucideCircleDashed', text: 'Not healthy here yet' };
}

/**
 * A Release's way through its Lifecycle: each phase's Environments in order, what became of the
 * Release in each, and what the phases still closed wait for.
 */
@Component({
  selector: 'app-release-progress',
  imports: [NgIcon, RouterLink, DeploymentStatusBadge],
  providers: [provideIcons({ lucideCheck, lucideCircleDashed, lucideClock, lucideLock })],
  template: `
    <ol class="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" aria-label="Lifecycle phases">
      @for (phase of phases(); track phase.id) {
        <li class="border-border flex min-w-0 flex-col gap-4 border p-4">
          <h3 class="text-muted-foreground text-xs font-semibold tracking-[0.12em] uppercase">
            {{ phase.name }}
            @if (phase.optional) {
              <span class="font-normal tracking-normal normal-case">(optional)</span>
            }
          </h3>
          @for (environment of phase.environments; track environment.id) {
            <div class="flex min-w-0 flex-col gap-1">
              <span class="text-heading font-semibold">{{ environment.name }}</span>
              <span class="flex items-center gap-2 text-sm">
                <ng-icon [name]="environment.state.icon" aria-hidden="true" />
                {{ environment.state.text }}
              </span>
              @for (target of environment.targets; track target.id) {
                @if (target.deployment_id && target.deployment_status) {
                  <a
                    class="flex flex-wrap items-center gap-2 text-[13px]"
                    [routerLink]="['/deployments', target.deployment_id]"
                  >
                    {{ target.display_name }}
                    <app-deployment-status [status]="target.deployment_status" />
                  </a>
                }
              }
              @for (problem of environment.problems; track problem) {
                <p class="text-destructive-text text-[13px]">{{ problem }}</p>
              }
            </div>
          }
          @if (phase.reason) {
            <p class="text-muted-foreground text-[13px]">Waiting: {{ phase.reason }}.</p>
          }
        </li>
      }
    </ol>
    @if (stuck(); as reason) {
      <p class="text-muted-foreground mt-3 text-sm">Nowhere to promote it to now: {{ reason }}.</p>
    }
  `,
})
export class ReleaseProgressView {
  readonly progress = input.required<ReleaseProgress>();

  protected readonly phases = computed(() =>
    this.progress().phases.map((phase) => ({
      ...phase,
      environments: phase.environments.map((environment) => ({
        id: environment.id,
        name: environment.display_name,
        targets: environment.targets,
        state: stateOf(phase, environment),
        problems: problemsIn(environment),
      })),
    })),
  );

  /** Why a Release under way can't move on, unless a phase already says so or it is done. */
  protected readonly stuck = computed(() => {
    const p = this.progress();
    const said = p.phases.some((phase) => phase.reason === p.reason);
    const done = p.phases.every((phase) => phase.status === 'complete');
    return promotionOf(p) || said || done ? null : p.reason || null;
  });
}
