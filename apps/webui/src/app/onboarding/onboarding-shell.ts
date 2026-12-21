import { Component, computed, inject, resource } from '@angular/core';
import { toSignal } from '@angular/core/rxjs-interop';
import { ActivatedRoute, NavigationEnd, Router, RouterLink, RouterOutlet } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCheck, lucideX } from '@ng-icons/lucide';
import { filter, map } from 'rxjs';
import { ClustersApi } from '../delivery/clusters-api';
import { OrganisationBadge, UserBadge } from '../shared/identity';
import { OnboardingApi } from './onboarding-api';
import { SetupStepPath, setupSteps } from './setup-steps';

/** How a step in the rail looks: the one showing, one set up, one not yet, or not known. */
type StepState = 'current' | 'configured' | 'unset' | 'done' | 'next';

/**
 * The first-run setup: the step rail beside the current step. The rail says which steps are
 * already set up, from what exists, so someone coming back from Organisation settings sees what is
 * left, and "Exit setup" returns to where they came from without saving anything.
 */
@Component({
  selector: 'app-onboarding-shell',
  imports: [RouterOutlet, RouterLink, NgIcon, OrganisationBadge, UserBadge],
  providers: [provideIcons({ lucideCheck, lucideX })],
  templateUrl: './onboarding-shell.html',
})
export class OnboardingShell {
  private readonly router = inject(Router);
  private readonly onboarding = inject(OnboardingApi);
  private readonly clusters = inject(ClustersApi);

  private readonly url = toSignal(
    this.router.events.pipe(
      filter((e) => e instanceof NavigationEnd),
      map(() => this.router.url),
    ),
    { initialValue: this.router.url },
  );

  /** Where "Exit setup" goes: back to Organisation settings when setup was opened from there. */
  protected readonly exitTo =
    inject(ActivatedRoute).snapshot.queryParamMap.get('from') === 'settings'
      ? '/settings/general'
      : '/dashboard';

  /** The current step, 1 to 5, or 6 when setup is finished. */
  protected readonly current = computed(() => {
    const path = this.url().split('?')[0].split('/').pop();
    const index = setupSteps.findIndex((s) => s.path === path);
    return index < 0 ? setupSteps.length + 1 : index + 1;
  });

  protected readonly progress = computed(
    () => `${Math.round(((Math.min(this.current(), 6) - 1) / setupSteps.length) * 100)}%`,
  );

  /**
   * Which steps are already set up, read again on each step since a step sets things up. A step
   * whose state can't be read, such as sign-in methods, is left to its position.
   */
  private readonly configured = resource({
    params: () => this.current(),
    loader: async (): Promise<Partial<Record<SetupStepPath, boolean>>> => {
      const workspace = await this.onboarding.defaultWorkspace().catch(() => null);
      const [teams, environments, lifecycles, clusters] = await Promise.all([
        this.onboarding.teams().catch(() => null),
        workspace ? this.onboarding.environments(workspace.id).catch(() => null) : null,
        workspace ? this.onboarding.lifecycles(workspace.id).catch(() => null) : null,
        this.clusters.clusters().catch(() => null),
      ]);
      const known = <T>(list: T[] | null) => (list === null ? undefined : list.length > 0);
      return {
        organisation: true,
        team: known(teams),
        environments:
          environments === null || lifecycles === null
            ? undefined
            : environments.length > 0 && lifecycles.length > 0,
        cluster: known(clusters),
      };
    },
  });

  protected readonly steps = computed(() => {
    const configured = this.configured.value() ?? {};
    return setupSteps.map((step, i) => {
      const number = i + 1;
      const set = configured[step.path];
      let state: StepState;
      if (number === this.current()) {
        state = 'current';
      } else if (set !== undefined) {
        state = set ? 'configured' : 'unset';
      } else {
        state = number < this.current() ? 'done' : 'next';
      }
      return { ...step, number, state };
    });
  });

  protected readonly total = setupSteps.length;
}
