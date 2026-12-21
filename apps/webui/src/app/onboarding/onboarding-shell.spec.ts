import { Component, computed, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { CurrentUser } from '../api/current-user';
import { ClustersApi } from '../delivery/clusters-api';
import { OnboardingApi } from './onboarding-api';
import { OnboardingShell } from './onboarding-shell';

@Component({ template: '' })
class Blank {}

describe('OnboardingShell', () => {
  async function renderAt(url: string, setUp: { clusters: unknown[] }): Promise<HTMLElement> {
    TestBed.configureTestingModule({
      providers: [
        provideRouter([
          {
            path: 'setup',
            component: OnboardingShell,
            children: [{ path: '**', component: Blank }],
          },
          { path: '**', component: Blank },
        ]),
        {
          provide: OnboardingApi,
          useValue: {
            defaultWorkspace: () => Promise.resolve({ id: 'wsp_1' }),
            teams: () => Promise.resolve([{ id: 'team_1' }]),
            environments: () => Promise.resolve([{ id: 'env_1' }]),
            lifecycles: () => Promise.resolve([{ id: 'lc_1' }]),
          },
        },
        { provide: ClustersApi, useValue: { clusters: () => Promise.resolve(setUp.clusters) } },
        {
          provide: CurrentUser,
          useValue: {
            profile: signal({}),
            displayName: signal('Ama Mensah'),
            firstName: signal('Ama'),
            email: signal('ama@northwind.dev'),
            organization: signal({ id: 'org_1', display_name: 'Northwind', logo_url: null }),
            role: signal('owner'),
            roleLabel: signal('Owner'),
            canManageOrganization: computed(() => true),
            initials: signal('AM'),
            reload: () => undefined,
          },
        },
      ],
    });
    const harness = await RouterTestingHarness.create(url);
    for (let i = 0; i < 4; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      harness.detectChanges();
    }
    return harness.routeNativeElement!.parentElement as HTMLElement;
  }

  const rail = (el: HTMLElement) =>
    [...el.querySelectorAll('nav[aria-label="Setup steps"] li')].map((li) =>
      li.textContent?.replace(/\s+/g, ' ').trim(),
    );

  it('says which steps are already set up, not only which came before', async () => {
    const el = await renderAt('/setup/organisation', { clusters: [] });

    const steps = rail(el);
    expect(steps[2]).toContain('First Team');
    expect(steps[2]).toContain('Configured');
    expect(steps[3]).toContain('Configured');
    expect(steps[4]).toContain('Connect a cluster');
    expect(steps[4]).toContain('Not set up');
  });

  it('leaves setup back to where it was opened from', async () => {
    let el = await renderAt('/setup/organisation?from=settings', { clusters: [{ id: 'cls_1' }] });
    expect(
      [...el.querySelectorAll('a')]
        .find((a) => a.textContent?.trim() === 'Exit setup')
        ?.getAttribute('href'),
    ).toBe('/settings/general');

    TestBed.resetTestingModule();
    el = await renderAt('/setup/team', { clusters: [] });
    expect(
      [...el.querySelectorAll('a')]
        .find((a) => a.textContent?.trim() === 'Exit setup')
        ?.getAttribute('href'),
    ).toBe('/dashboard');
  });
});
