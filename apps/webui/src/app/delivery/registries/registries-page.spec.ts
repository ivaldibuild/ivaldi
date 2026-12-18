import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { Registry, RegistryKind, RuntimeAgentChartSources } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { DeliveryApi } from '../delivery-api';
import { WorkspaceContext } from '../workspace-context';
import { RegistriesApi } from './registries-api';
import { RegistriesPage } from './registries-page';

const registry = (changes: Partial<Registry>): Registry => ({
  id: 'reg_ghcr',
  organization_id: 'org_1',
  workspace_id: 'wsp_1',
  slug: 'ghcr',
  display_name: 'GHCR',
  kind: 'oci',
  url: 'https://ghcr.io',
  credential_ref: null,
  lookup_from: 'control_plane',
  lookup_pool: null,
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
  deleted_at: null,
  ...changes,
});

const agent = (changes: Partial<RuntimeAgentChartSources>): RuntimeAgentChartSources => ({
  cluster_id: 'cls_prod',
  display_name: 'prod-eu',
  environment_ids: ['env_prod'],
  last_reported_at: '2026-12-18T10:00:00Z',
  chart_sources: ['oci', 'helm_http'],
  ...changes,
});

describe('RegistriesPage', () => {
  let created: {
    workspaceId: string;
    fields: { display_name: string; kind: RegistryKind; url: string };
  }[];
  let updated: { id: string; changes: unknown }[];
  let archived: string[];
  let restored: string[];

  async function render(
    granted = ['registry.manage'],
    agents: RuntimeAgentChartSources[] = [],
  ): Promise<{ fixture: ComponentFixture<RegistriesPage>; el: HTMLElement }> {
    created = [];
    updated = [];
    archived = [];
    restored = [];
    TestBed.configureTestingModule({
      imports: [RegistriesPage],
      providers: [
        {
          provide: RegistriesApi,
          useValue: {
            list: () =>
              Promise.resolve([
                registry({}),
                registry({
                  id: 'reg_charts',
                  slug: 'charts',
                  display_name: 'Charts',
                  kind: 'helm_http',
                  url: 'https://charts.example.com/acme',
                }),
                registry({
                  id: 'reg_old',
                  slug: 'old',
                  display_name: 'Old museum',
                  kind: 'helm_http',
                  url: 'https://museum.example.com',
                  deleted_at: '2026-12-10T10:00:00Z',
                }),
              ]),
            runtimeAgents: () => Promise.resolve(agents),
            create: (workspaceId: string, fields: never) => {
              created.push({ workspaceId, fields });
              return Promise.resolve(registry({}));
            },
            update: (id: string, changes: unknown) => {
              updated.push({ id, changes });
              return Promise.resolve(registry({ id }));
            },
            archive: (id: string) => {
              archived.push(id);
              return Promise.resolve(registry({ id }));
            },
            restore: (id: string) => {
              restored.push(id);
              return Promise.resolve(registry({ id }));
            },
          },
        },
        { provide: PermissionsApi, useValue: { granted: () => Promise.resolve(new Set(granted)) } },
        {
          provide: DeliveryApi,
          useValue: {
            environments: () =>
              Promise.resolve([
                { id: 'env_prod', display_name: 'Production' },
                { id: 'env_dev', display_name: 'Development' },
              ]),
          },
        },
        {
          provide: WorkspaceContext,
          useValue: { current: signal({ id: 'wsp_1', display_name: 'Platform' }) },
        },
      ],
    });
    const fixture = TestBed.createComponent(RegistriesPage);
    fixture.detectChanges();
    await settle(fixture);
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  async function settle(fixture: ComponentFixture<unknown>): Promise<void> {
    for (let i = 0; i < 4; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      fixture.detectChanges();
    }
  }

  function button(el: HTMLElement, label: string): HTMLButtonElement {
    const found = [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
    expect(found, `a button labelled "${label}"`).toBeTruthy();
    return found!;
  }

  function set(el: HTMLElement, selector: string, value: string): void {
    const field = el.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
    field.value = value;
    field.dispatchEvent(new Event('input'));
    field.dispatchEvent(new Event('change'));
  }

  // The Registries, not the warnings listed inside them.
  const items = (el: HTMLElement) =>
    [...el.querySelectorAll('li')]
      .filter((li) => !li.parentElement?.closest('li'))
      .map((li) => li.textContent?.replace(/\s+/g, ' ').trim());

  it('says what each Registry is, and how charts in a chart repository are named', async () => {
    const { el } = await render();
    const [ghcr, charts, old] = items(el);
    expect(ghcr).toContain('GHCR OCI registry');
    expect(ghcr).toContain('https://ghcr.io');
    expect(ghcr).not.toContain('Helm charts only');
    expect(charts).toContain('Charts Helm chart repository');
    expect(charts).toContain(
      'Holds Helm charts only, published as charts.example.com/acme/<chart>',
    );
    expect(old).toContain('Archived');
    expect(old).toContain('Restore');
    expect(old).not.toContain('Change');
  });

  it('adds a Helm chart repository', async () => {
    const { fixture, el } = await render();
    button(el, 'Add registry').click();
    fixture.detectChanges();
    set(el, '#registry-new-name', 'Museum');
    set(el, '#registry-new-kind', 'helm_http');
    fixture.detectChanges();
    expect(el.querySelector('#registry-new-hint')?.textContent).toContain('ChartMuseum');
    expect(el.querySelector('#registry-new-url')?.getAttribute('placeholder')).toBe(
      'https://charts.example.com/acme',
    );
    set(el, '#registry-new-url', ' https://charts.example.com/acme ');
    el.querySelector('#registry-new-name')!.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    expect(created).toEqual([
      {
        workspaceId: 'wsp_1',
        fields: {
          display_name: 'Museum',
          kind: 'helm_http',
          url: 'https://charts.example.com/acme',
        },
      },
    ]);
    expect(el.querySelector('#registry-new-name')).toBeNull();
  });

  it('refuses an address that is not http or https', async () => {
    const { fixture, el } = await render();
    button(el, 'Add registry').click();
    fixture.detectChanges();
    set(el, '#registry-new-name', 'Museum');
    set(el, '#registry-new-url', 'charts.example.com');
    el.querySelector('#registry-new-name')!.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    expect(created).toEqual([]);
    expect(el.textContent).toContain('Give an https or http address');
  });

  it('moves a chart repository, saying older Releases are fetched from the new address', async () => {
    const { fixture, el } = await render();
    button(el, 'Change Charts').click();
    fixture.detectChanges();
    expect(el.querySelector('#registry-reg_charts-kind')).toBeNull();
    expect(el.querySelector('[role="note"]')?.textContent).toContain('the older ones too');
    set(el, '#registry-reg_charts-url', 'https://charts.example.net/acme');
    el.querySelector('#registry-reg_charts-url')!
      .closest('form')!
      .dispatchEvent(new Event('submit'));
    await settle(fixture);

    expect(updated).toEqual([
      {
        id: 'reg_charts',
        changes: { display_name: 'Charts', url: 'https://charts.example.net/acme' },
      },
    ]);
  });

  it('archives a Registry once confirmed, and restores an archived one', async () => {
    const { fixture, el } = await render();
    button(el, 'Archive GHCR').click();
    fixture.detectChanges();
    expect(el.querySelector('[role="alertdialog"]')?.textContent).toContain(
      'Artifacts that already do keep it',
    );
    button(el, 'Archive registry').click();
    await settle(fixture);
    expect(archived).toEqual(['reg_ghcr']);

    button(el, 'Restore Old museum').click();
    await settle(fixture);
    expect(restored).toEqual(['reg_old']);
  });

  it("warns about chart repositories the serving Clusters' runtime agents can't fetch from", async () => {
    const { el } = await render(
      ['registry.manage'],
      [
        agent({}),
        agent({
          cluster_id: 'cls_old',
          display_name: 'old-cluster',
          environment_ids: ['env_dev', 'env_prod'],
          chart_sources: ['oci'],
        }),
        agent({
          cluster_id: 'cls_new',
          display_name: 'new-cluster',
          environment_ids: ['env_dev'],
          last_reported_at: null,
          chart_sources: ['oci'],
        }),
      ],
    );
    const [ghcr, charts, old] = items(el);
    expect(ghcr).not.toContain('runtime agents');
    expect(charts).toContain("Some runtime agents can't fetch from it");
    expect(charts).toContain(
      "old-cluster: Deployments to Development and Production of a chart kept here are refused, because its runtime agent can't fetch charts from Helm chart repositories. Upgrade ivaldi-k8s-agent there.",
    );
    expect(charts).toContain(
      "new-cluster: Deployments to Development of a chart kept here are refused, because its runtime agent hasn't reported yet.",
    );
    expect(charts).not.toContain('prod-eu');
    // An archived Registry still serves the artifacts in it.
    expect(old).toContain('old-cluster');
  });

  it('warns before adding a chart repository a runtime agent cannot fetch from', async () => {
    const { fixture, el } = await render(
      ['registry.manage'],
      [agent({ display_name: 'old-cluster', chart_sources: ['oci'] })],
    );
    button(el, 'Add registry').click();
    fixture.detectChanges();
    const form = () => el.querySelector('#registry-new-name')!.closest('form')!;
    expect(form().textContent).not.toContain('old-cluster');
    set(el, '#registry-new-kind', 'helm_http');
    fixture.detectChanges();
    expect(form().querySelector('[role="note"]')?.textContent).toContain(
      'old-cluster: Deployments to Production of a chart kept here are refused',
    );
    expect(form().textContent).toContain('It can still be added.');
  });

  it('offers no changes to someone who cannot manage Registries', async () => {
    const { el } = await render([]);
    expect(el.textContent).not.toContain('Add registry');
    expect(el.querySelectorAll('li button')).toHaveLength(0);
  });
});
