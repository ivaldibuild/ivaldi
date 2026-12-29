import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal, Type } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { API_BASE_URL } from '../../api-base-url';
import { PermissionsApi } from '../../api/permissions-api';
import { VariablesApi } from '../variables/variables-api';
import { WorkspaceContext } from '../workspace-context';
import { readyForProduction } from '../releases/promotion.fixture';
import { ApplicationOverview } from './application-overview';
import { ApplicationPage } from './application-page';
import { DashboardPage } from './dashboard-page';
import { NewApplicationPage } from './new-application-page';

const v1 = 'https://cp.test/v1';
const ok = <T>(data: T) => ({ status: 'success', data });
const page = <T>(items: T[]) =>
  ok({ items, total_count: items.length, has_next: false, next_cursor: null });
/** The Workspace's Projects, as labels and pickers ask for them. */
const projectList = `${v1}/workspaces/wsp_1/projects?limit=100&sort_by=display_name`;

const workspace = { id: 'wsp_1', slug: 'platform', display_name: 'Platform', is_default: true };
const team = { id: 'team_1', slug: 'payments', display_name: 'Payments', members: [] };
const project = {
  id: 'prj_1',
  workspace_id: 'wsp_1',
  owner_team_id: 'team_1',
  slug: 'payments',
  display_name: 'Payments',
};
const environments = [
  {
    id: 'env_stg',
    slug: 'staging',
    display_name: 'Staging',
    tier: 'staging',
    execution_enabled: true,
  },
  {
    id: 'env_prd',
    slug: 'production',
    display_name: 'Production',
    tier: 'production',
    execution_enabled: true,
  },
];
const targets = {
  env_stg: [
    {
      id: 'tgt_stg',
      environment_id: 'env_stg',
      display_name: 'staging-eu-1',
      locator: { cluster: 'eu', namespace: 'payments' },
    },
  ],
  env_prd: [
    {
      id: 'tgt_prd',
      environment_id: 'env_prd',
      display_name: 'prod-eu-1',
      locator: { cluster: 'eu', namespace: 'payments' },
    },
  ],
};
const application = {
  id: 'app_1',
  workspace_id: 'wsp_1',
  project_id: 'prj_1',
  owner_team_id: 'team_1',
  slug: 'payments-api',
  display_name: 'payments-api',
  source_id: null,
};
const standard = {
  id: 'lc_std',
  slug: 'standard',
  display_name: 'Standard',
  phases: [
    { id: 'ph_1', name: 'Staging', position: 0, environment_ids: ['env_stg'] },
    { id: 'ph_2', name: 'Production', position: 1, environment_ids: ['env_prd'] },
  ],
};

const releasesUrl = '/applications/app_1/releases?limit=20&sort_by=created_at&sort_order=desc';
const deploymentsUrl =
  '/applications/app_1/deployments?limit=20&sort_by=requested_at&sort_order=desc';

describe('delivery pages', () => {
  let http: HttpTestingController;
  let navigate: ReturnType<typeof vi.spyOn>;

  function render<T>(
    component: Type<T>,
    inputs: Record<string, unknown> = {},
  ): { fixture: ComponentFixture<T>; el: HTMLElement } {
    TestBed.configureTestingModule({
      imports: [component],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: API_BASE_URL, useValue: 'https://cp.test' },
        // The pages' variables have their own spec (variables/variable-list.spec.ts).
        {
          provide: VariablesApi,
          useValue: {
            list: () => Promise.resolve([]),
            scopeOptions: () => Promise.resolve({ environments: [], targets: [], stores: [] }),
          },
        },
        { provide: PermissionsApi, useValue: { granted: () => Promise.resolve(new Set()) } },
        {
          provide: WorkspaceContext,
          useValue: { current: signal(workspace), workspaces: signal([workspace]) },
        },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    navigate = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
    const fixture = TestBed.createComponent(component);
    for (const [name, value] of Object.entries(inputs)) {
      fixture.componentRef.setInput(name, value);
    }
    fixture.detectChanges();
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  async function settle(fixture: ComponentFixture<unknown>): Promise<void> {
    for (let i = 0; i < 4; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      fixture.detectChanges();
    }
  }

  function flushTargets(): void {
    http.expectOne(`${v1}/environments/env_stg/targets`).flush(page(targets.env_stg));
    http.expectOne(`${v1}/environments/env_prd/targets`).flush(page(targets.env_prd));
  }

  /** Answers every outstanding request from the fixtures until the page goes quiet. */
  async function drain(fixture: ComponentFixture<unknown>): Promise<void> {
    for (let round = 0; round < 5; round++) {
      await settle(fixture);
      const pending = http.match(() => true);
      if (pending.length === 0) {
        return;
      }
      for (const req of pending) {
        const url = req.request.url.replace(v1, '');
        const body: Record<string, unknown> = {
          '/applications/app_1': ok(application),
          '/workspaces/wsp_1/projects?limit=100&sort_by=display_name': page([project]),
          '/teams': page([team]),
          '/applications/app_1/channels?include_archived=true': ok([]),
          '/applications/app_1/artifacts?include_archived=true': ok([]),
          '/applications/app_1/placements': ok([]),
          '/workspaces/wsp_1/lifecycles': page([standard]),
          '/workspaces/wsp_1/environments': page(environments),
          '/workspaces/wsp_1/registries?include_archived=true': page([]),
          '/environments/env_stg/targets': page(targets.env_stg),
          '/environments/env_prd/targets': page(targets.env_prd),
          [releasesUrl]: page([]),
          [deploymentsUrl]: page([]),
        };
        req.flush(body[url] ?? ok([]));
      }
    }
  }

  afterEach(() => http.verify());

  it('shows the version and status on each Target the Application is placed on', async () => {
    const { fixture, el } = render(DashboardPage);
    await settle(fixture);
    http.expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100`).flush(
      ok({
        items: [
          {
            application,
            project: {
              id: 'prj_1',
              display_name: 'Payments',
              owner_team: { id: 'team_1', display_name: 'Payments' },
            },
            owner_team: { id: 'team_1', display_name: 'Payments' },
            targets: [
              {
                target_id: 'tgt_stg',
                target_display_name: 'staging-eu-1',
                environment_id: 'env_stg',
                environment_display_name: 'Staging',
                release_id: 'rel_1',
                release_version: '1.4.0',
                deployment_id: 'dep_1',
                deployment_status: 'healthy',
              },
            ],
          },
        ],
        environments,
        total_count: 1,
        has_next: false,
        has_previous: false,
        next_cursor: null,
        previous_cursor: null,
      }),
    );
    await settle(fixture);

    const headers = [...el.querySelectorAll('thead th')].map((th) => th.textContent?.trim());
    expect(headers).toEqual(['Application', 'Staging', 'Production']);
    const cells = [...el.querySelectorAll('tbody td')].map((td) =>
      td.textContent?.replace(/\s+/g, ' ').trim(),
    );
    expect(cells).toEqual(['1.4.0staging-eu-1Healthy', 'Not placed']);
    expect(
      el.querySelector('td a[href="/deployments/dep_1"]')?.getAttribute('aria-label'),
      'a version links to its Deployment',
    ).toBe('payments-api in Staging on staging-eu-1: 1.4.0');
    expect(el.textContent).toContain('1 of 1 applications');
    expect(el.textContent).toContain('1 healthy');
    expect(el.textContent).toContain('1 with no Deployment recorded in Ivaldi');
    const group = el.querySelector('th[scope="rowgroup"]');
    expect(group?.querySelector('a')?.textContent?.trim()).toBe('Payments');
    expect(group?.querySelector('a')?.getAttribute('href')).toBe('/projects/prj_1');
    expect(group?.textContent).toContain('Owned by Payments');
    expect(
      group?.querySelector('a[aria-label="New application in Payments"]')?.getAttribute('href'),
    ).toBe('/applications/new?project=prj_1');
    const row = el.querySelector('th[scope="row"]');
    expect(row?.textContent?.trim()).toBe('payments-api');
  });

  it('filters to what is deployed, by search, Team, Environment and status', async () => {
    const item = (
      id: string,
      name: string,
      team: { id: string; display_name: string },
      deployed: { env: string; status: string } | null,
    ) => ({
      application: { ...application, id, display_name: name, slug: name },
      project: {
        id: 'prj_1',
        display_name: 'Payments',
        owner_team: { id: 'team_1', display_name: 'Payments' },
      },
      owner_team: team,
      targets: deployed
        ? [
            {
              target_id: 'tgt_' + deployed.env,
              target_display_name: deployed.env + '-eu-1',
              environment_id: 'env_' + deployed.env,
              environment_display_name: deployed.env,
              release_id: 'rel_1',
              release_version: '1.4.0',
              deployment_id: 'dep_' + id,
              deployment_status: deployed.status,
            },
          ]
        : [],
    });
    const payments = { id: 'team_1', display_name: 'Payments' };
    const growth = { id: 'team_2', display_name: 'Growth' };
    const runsOn = ok({
      items: [
        item('app_1', 'payments-api', payments, { env: 'stg', status: 'healthy' }),
        item('app_2', 'payments-worker', payments, { env: 'prd', status: 'failed' }),
        item('app_3', 'checkout-web', growth, { env: 'stg', status: 'healthy' }),
        item('app_4', 'ledger', payments, null),
      ],
      environments,
      total_count: 4,
      has_next: false,
      has_previous: false,
      next_cursor: null,
      previous_cursor: null,
    });
    const rows = (el: HTMLElement) =>
      [...el.querySelectorAll('th[scope="row"] > a')].map((a) => a.textContent?.trim());
    const show = async (query: Record<string, string>) => {
      TestBed.resetTestingModule();
      const { fixture, el } = render(DashboardPage, query);
      await settle(fixture);
      http.expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100`).flush(runsOn);
      await settle(fixture);
      return el;
    };

    let el = await show({});
    expect(rows(el), 'only what is deployed, by default').toEqual([
      'payments-api',
      'payments-worker',
      'checkout-web',
    ]);
    expect(el.textContent).toContain('3 of 4 applications');
    expect(el.textContent).toContain('1 failed or degraded');
    el = await show({ show: 'all' });
    expect(rows(el)).toContain('ledger');
    el = await show({ q: 'PAYMENTS' });
    expect(rows(el)).toEqual(['payments-api', 'payments-worker']);
    el = await show({ team: 'team_2' });
    expect(rows(el)).toEqual(['checkout-web']);
    el = await show({ env: 'env_prd' });
    expect(rows(el)).toEqual(['payments-worker']);
    expect([...el.querySelectorAll('thead th')].map((th) => th.textContent?.trim())).toEqual([
      'Application',
      'Production',
    ]);
    el = await show({ status: 'failing' });
    expect(rows(el)).toEqual(['payments-worker']);
  });

  it('follows every page of where the Applications run', async () => {
    const { fixture, el } = render(DashboardPage);
    await settle(fixture);
    const item = (id: string, name: string) => ({
      application: { ...application, id, display_name: name, slug: name },
      project: {
        id: 'prj_1',
        display_name: 'Payments',
        owner_team: { id: 'team_1', display_name: 'Payments' },
      },
      owner_team: { id: 'team_1', display_name: 'Payments' },
      targets: [],
    });
    const runsOnPage = (items: unknown[], next_cursor: string | null) =>
      ok({
        items,
        environments,
        total_count: 2,
        has_next: !!next_cursor,
        has_previous: false,
        next_cursor,
        previous_cursor: null,
      });
    http
      .expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100`)
      .flush(runsOnPage([item('app_1', 'payments-api')], 'c2'));
    await settle(fixture);
    http
      .expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100&next_cursor=c2`)
      .flush(runsOnPage([item('app_2', 'payments-worker')], null));
    await settle(fixture);

    const rows = [...el.querySelectorAll('th[scope="row"]')].map((th) => th.textContent?.trim());
    expect(rows).toEqual(['payments-api', 'payments-worker']);
  });

  it('starts from the Project it was opened from', async () => {
    const other = { ...project, id: 'prj_2', owner_team_id: 'team_2', display_name: 'Core' };
    const { fixture, el } = render(NewApplicationPage, { project: 'prj_2' });
    await settle(fixture);
    http.expectOne(projectList).flush(page([project, other]));
    http
      .expectOne(`${v1}/teams`)
      .flush(page([team, { ...team, id: 'team_2', display_name: 'Core' }]));
    http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([standard]));
    http.expectOne(`${v1}/workspaces/wsp_1/registries`).flush(page([]));
    await settle(fixture);

    expect(el.querySelector<HTMLSelectElement>('#application-project')!.value).toBe('prj_2');
    expect(el.querySelector<HTMLSelectElement>('#application-team')!.value).toBe('team_2');
  });

  it('shows a problem beside its field and moves focus there, and announces each step', async () => {
    const { fixture, el } = render(NewApplicationPage);
    await settle(fixture);
    http.expectOne(projectList).flush(page([project]));
    http.expectOne(`${v1}/teams`).flush(page([team]));
    http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([standard]));
    http.expectOne(`${v1}/workspaces/wsp_1/registries`).flush(page([]));
    await settle(fixture);
    document.body.appendChild(el);

    expect(el.querySelector('[role="progressbar"]')?.getAttribute('aria-label')).toBe(
      'New application progress',
    );
    expect(el.querySelector('li[aria-current="step"]')?.textContent).toContain('Basics');
    const next = [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === 'Next')!;
    next.click();
    await settle(fixture);

    const name = el.querySelector<HTMLInputElement>('#application-name')!;
    expect(name.getAttribute('aria-invalid')).toBe('true');
    const describedBy = (name.getAttribute('aria-describedby') ?? '').split(' ');
    const said = describedBy.map((id) => el.querySelector(`[id="${id}"]`)?.textContent?.trim());
    expect(said).toContain('Name the Application.');
    expect(said).toContain('At least 3 characters.');
    expect(document.activeElement).toBe(name);
    expect(el.querySelector('div[role="alert"]'), 'no page-wide alert for a field').toBeNull();

    name.value = 'payments-api';
    name.dispatchEvent(new Event('input'));
    next.click();
    await settle(fixture);
    expect(el.querySelector('[aria-live="polite"]')?.textContent).toContain(
      'Step 2 of 3: Release channels',
    );
    expect(document.activeElement?.id).toBe('step-heading');
    expect(el.textContent, 'one Channel is not "both"').not.toContain('Both Channels');
    el.remove();
  });

  it('creates a Project and an Application on its Lifecycle', async () => {
    const { fixture, el } = render(NewApplicationPage);
    await settle(fixture);
    http.expectOne(projectList).flush(page([]));
    http.expectOne(`${v1}/teams`).flush(page([team]));
    http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([standard]));
    http.expectOne(`${v1}/workspaces/wsp_1/registries`).flush(page([]));
    await settle(fixture);

    const type = (selector: string, value: string) => {
      const input = el.querySelector<HTMLInputElement>(selector)!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    const clickButton = (label: string) => {
      const button = [...el.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === label,
      );
      if (!button) {
        throw new Error(`no button ${label}`);
      }
      button.click();
    };
    type('#application-name', 'payments-api');
    type('#project-name', 'Payments Team');
    clickButton('Next');
    await settle(fixture);
    clickButton('Next');
    await settle(fixture);
    el.querySelector('#application-form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    const createProject = http.expectOne(`${v1}/workspaces/wsp_1/projects`);
    expect(createProject.request.body).toEqual({
      display_name: 'Payments Team',
      slug: 'payments-team',
      owner_team_id: 'team_1',
    });
    expect(createProject.request.method).toBe('POST');
    createProject.flush(ok({ ...project, id: 'prj_new' }));
    await settle(fixture);

    const createApplication = http.expectOne(`${v1}/projects/prj_new/applications`);
    expect(createApplication.request.body).toEqual({
      display_name: 'payments-api',
      owner_team_id: 'team_1',
      default_lifecycle_id: 'lc_std',
    });
    createApplication.flush(ok({ application, default_channel: {} }));
    await settle(fixture);

    expect(navigate).toHaveBeenCalledWith(['/applications', 'app_1']);
  });

  it('creates starting Channels and an image artifact from the guided setup', async () => {
    const ghcr = {
      id: 'reg_ghcr',
      workspace_id: 'wsp_1',
      slug: 'ghcr',
      display_name: 'GHCR',
      kind: 'oci',
      url: 'https://ghcr.io',
      deleted_at: null,
    };
    const { fixture, el } = render(NewApplicationPage);
    await settle(fixture);
    http.expectOne(projectList).flush(page([project]));
    http.expectOne(`${v1}/teams`).flush(page([team]));
    http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([standard]));
    http.expectOne(`${v1}/workspaces/wsp_1/registries`).flush(page([ghcr]));
    await settle(fixture);

    const type = (selector: string, value: string) => {
      const input = el.querySelector<HTMLInputElement>(selector)!;
      input.value = value;
      input.dispatchEvent(new Event('input'));
    };
    const clickButton = (label: string) => {
      const button = [...el.querySelectorAll('button')].find(
        (b) => b.textContent?.trim() === label,
      );
      if (!button) {
        throw new Error(`no button ${label}`);
      }
      button.click();
    };
    type('#application-name', 'payments-api');
    clickButton('Next');
    await settle(fixture);
    clickButton('Stable + pre-release');
    await settle(fixture);
    clickButton('Next');
    await settle(fixture);
    clickButton('Container image');
    await settle(fixture);
    expect(el.querySelector('#artifact-prefix-0')?.textContent).toContain('ghcr.io/');
    el.querySelector('#application-form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    const createApplication = http.expectOne(`${v1}/projects/prj_1/applications`);
    expect(createApplication.request.body).toEqual({
      display_name: 'payments-api',
      owner_team_id: 'team_1',
      default_lifecycle_id: 'lc_std',
      setup: {
        release_channels: 'stable_and_prerelease',
        prerelease_tag: 'beta',
        artifacts: [
          {
            name: 'api',
            artifact_kind: 'container_image',
            artifact_name: 'ghcr.io/payments/payments-api',
            registry_id: 'reg_ghcr',
            required: true,
          },
        ],
      },
    });
    createApplication.flush(ok({ application, default_channel: {} }));
    await settle(fixture);
    expect(navigate).toHaveBeenCalledWith(['/applications', 'app_1']);
  });

  async function renderApplication(
    options: { placements?: unknown[]; artifacts?: unknown[]; registries?: unknown[] } = {},
  ) {
    const { fixture, el } = render(ApplicationPage, { id: 'app_1' });
    await settle(fixture);
    http.expectOne(`${v1}/applications/app_1`).flush(ok(application));
    await settle(fixture);
    http.expectOne(projectList).flush(page([project]));
    http.expectOne(`${v1}/teams`).flush(page([team]));
    http.expectOne(`${v1}/applications/app_1/channels?include_archived=true`).flush(
      ok([
        {
          id: 'ch_1',
          lifecycle_id: 'lc_std',
          slug: 'default',
          display_name: 'Default',
          description: null,
          is_default: true,
          rules: [],
        },
      ]),
    );
    http
      .expectOne(`${v1}/applications/app_1/artifacts?include_archived=true`)
      .flush(ok(options.artifacts ?? []));
    http.expectOne(`${v1}/applications/app_1/placements`).flush(ok(options.placements ?? []));
    http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([standard]));
    http.expectOne(`${v1}/workspaces/wsp_1/environments`).flush(page(environments));
    http
      .expectOne(`${v1}/workspaces/wsp_1/registries?include_archived=true`)
      .flush(page(options.registries ?? []));
    await settle(fixture);
    flushTargets();
    await settle(fixture);
    http.expectOne(`${v1}${releasesUrl}`).flush(page([]));
    // The Overview and the Deployments tab both read the latest Deployments.
    for (const req of http.match(`${v1}${deploymentsUrl}`)) {
      req.flush(page([]));
    }
    http
      .expectOne(`${v1}/applications/app_1/releases?limit=50&sort_by=created_at&sort_order=desc`)
      .flush(page([]));
    http.expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100&project_id=prj_1`).flush(
      ok({
        items: [],
        environments,
        total_count: 0,
        has_next: false,
        has_previous: false,
        next_cursor: null,
        previous_cursor: null,
      }),
    );
    await settle(fixture);
    return { fixture, el };
  }

  it("puts what runs in each Environment first, and doesn't show an old failure as current", async () => {
    const { fixture, el } = render(ApplicationOverview, { application });
    await settle(fixture);
    const dep = (id: string, status: string, environment_id: string, target_id: string) => ({
      id,
      application_id: 'app_1',
      release_id: 'rel_2',
      environment_id,
      target_id,
      status,
      source: 'executed',
      reason: 'rollout',
      findings: [],
      requested_at: '2026-12-21T17:04:00Z',
    });
    http.expectOne(`${v1}/workspaces/wsp_1/runs-on?limit=100&project_id=prj_1`).flush(
      ok({
        items: [
          {
            application,
            project: { id: 'prj_1', display_name: 'Payments', owner_team: team },
            owner_team: team,
            targets: [
              {
                target_id: 'tgt_stg',
                target_display_name: 'staging-eu-1',
                environment_id: 'env_stg',
                environment_display_name: 'Staging',
                release_id: 'rel_2',
                release_version: '2026.12.21-main.5168',
                deployment_id: 'dep_2',
                deployment_status: 'healthy',
              },
              {
                target_id: 'tgt_prd',
                target_display_name: 'prod-eu-1',
                environment_id: 'env_prd',
                environment_display_name: 'Production',
                release_id: null,
                release_version: null,
                deployment_id: null,
                deployment_status: null,
              },
            ],
          },
        ],
        environments,
        total_count: 1,
        has_next: false,
        has_previous: false,
        next_cursor: null,
        previous_cursor: null,
      }),
    );
    http
      .expectOne(`${v1}${deploymentsUrl}`)
      .flush(
        page([
          dep('dep_2', 'healthy', 'env_stg', 'tgt_stg'),
          { ...dep('dep_1', 'failed', 'env_stg', 'tgt_stg'), release_id: 'rel_1' },
        ]),
      );
    http
      .expectOne(`${v1}/applications/app_1/releases?limit=50&sort_by=created_at&sort_order=desc`)
      .flush(page([{ id: 'rel_2', version: '2026.12.21-main.5168', status: 'published' }]));
    await settle(fixture);
    // Too old to be among the newest Releases, so it is looked up.
    http
      .expectOne(`${v1}/releases/rel_1`)
      .flush(ok({ id: 'rel_1', version: '2026.11.02-main.4100', status: 'published' }));
    await settle(fixture);
    http.expectOne(`${v1}/releases/rel_2/progress`).flush(ok(readyForProduction('rel_2')));
    await settle(fixture);

    const cards = [...el.querySelectorAll('ul[aria-label="What runs in each Environment"] > li')];
    const staging = cards.find((c) => c.textContent?.includes('Staging'))!;
    expect(staging.textContent).toContain('Healthy');
    expect(staging.querySelector('a[href="/deployments/dep_2"]')?.textContent).toContain(
      '2026.12.21-main.5168',
    );
    expect(staging.textContent).toContain('Deployed by Ivaldi');
    expect(
      staging.querySelector('a[href="/releases/rel_2/deploy?targets=tgt_prd"]')?.textContent,
    ).toContain('Promote to Production');
    const production = cards.find((c) =>
      c.querySelector('h3')?.textContent?.includes('Production'),
    )!;
    expect(production.textContent).toContain('No deployment recorded');
    expect(production.querySelector('a[href="/releases/rel_2/deploy"]')).not.toBeNull();

    const activity = [...el.querySelectorAll('section[aria-labelledby="activity-heading"] li')].map(
      (li) => li.textContent?.replace(/\s+/g, ' ').trim(),
    );
    expect(activity[0]).toContain('Healthy');
    expect(activity[1]).toContain('Earlier failure');
    expect(activity[1]).not.toContain('Failed');
    expect(activity[1]).toContain('2026.11.02-main.4100 to Staging');
  });

  it('shows the default Channel and the Lifecycle it follows', async () => {
    const { el } = await renderApplication();

    expect(el.querySelector('h1')?.textContent).toContain('payments-api');
    const crumbs = [...el.querySelectorAll('nav[aria-label="Breadcrumb"] a')];
    expect(crumbs.map((a) => [a.textContent?.trim(), a.getAttribute('href')])).toEqual([
      ['Projects', '/projects'],
      ['Payments', '/projects/prj_1'],
    ]);
    expect(el.textContent).toContain('Follows Standard');
    const phases = [...el.querySelectorAll('ol li span.font-semibold')].map((s) =>
      s.textContent?.trim(),
    );
    expect(phases).toEqual(['Staging', 'Production']);
    expect(el.textContent).toContain('Not placed on any Target yet.');
  });

  it('places the Application on a Target and reloads', async () => {
    const { fixture, el } = await renderApplication();

    const select = el.querySelector<HTMLSelectElement>('#placement-target')!;
    select.value = 'tgt_prd';
    select.dispatchEvent(new Event('change'));
    select.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    const req = http.expectOne(`${v1}/applications/app_1/placements`);
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ target_id: 'tgt_prd' });
    req.flush(ok({ application_id: 'app_1', target_id: 'tgt_prd', source: 'configured' }));
    await settle(fixture);

    // The page reloads after a change.
    await drain(fixture);
    expect(el.querySelector('#placement-target')).not.toBeNull();
  });

  it('says how Releases are applied on a Target, and changes it', async () => {
    const chart = {
      id: 'art_chart',
      name: 'chart',
      artifact_kind: 'helm_chart',
      artifact_name: 'ghcr.io/northwind/charts/payments-api',
      required: true,
      source: 'declared',
    };
    const { fixture, el } = await renderApplication({
      artifacts: [chart],
      placements: [
        {
          application_id: 'app_1',
          target_id: 'tgt_stg',
          source: 'configured',
          apply_config: null,
          current_release_id: null,
        },
      ],
    });
    const row = el.querySelector('section[aria-labelledby="placements-heading"] li')!;
    expect(row.textContent).toContain('Tracked only');

    row
      .querySelector<HTMLButtonElement>(
        'button[aria-label="How Releases are applied on staging-eu-1"]',
      )!
      .click();
    await settle(fixture);
    const select = el.querySelector<HTMLSelectElement>('#apply-artifact')!;
    select.value = 'chart';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    const values = el.querySelector<HTMLTextAreaElement>('#apply-values')!;
    values.value = 'values.staging.yaml\n\n';
    values.dispatchEvent(new Event('input'));
    await settle(fixture);

    expect(el.querySelector<HTMLInputElement>('#apply-release')!.placeholder).toBe('payments-api');
    expect(el.textContent).toContain("Left empty, it's payments-api.");
    values.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    const put = http.expectOne(`${v1}/applications/app_1/placements/tgt_stg`);
    expect(put.request.method).toBe('PUT');
    expect(put.request.body).toEqual({
      apply_config: { definition_artifact: 'chart', values: ['values.staging.yaml'] },
    });
    put.flush(ok({}));
    await drain(fixture);
    expect(el.querySelector('#apply-artifact')).toBeNull();
  });

  const chartArtifact = {
    id: 'art_chart',
    name: 'chart',
    artifact_kind: 'helm_chart',
    artifact_name: 'ghcr.io/northwind/charts/payments-api',
    required: true,
    source: 'declared',
  };

  async function openConfiguration(fixture: ComponentFixture<unknown>, el: HTMLElement) {
    el.querySelector<HTMLButtonElement>(
      'button[aria-label="How Releases are applied on staging-eu-1"]',
    )!.click();
    await settle(fixture);
  }

  it('offers the Helm release another tool deployed with, so Ivaldi takes it over', async () => {
    const { fixture, el } = await renderApplication({
      artifacts: [chartArtifact],
      placements: [
        {
          application_id: 'app_1',
          target_id: 'tgt_stg',
          source: 'observed',
          apply_config: null,
          current_deployment_id: 'dep_seen',
          current_release_id: 'rel_seen',
        },
      ],
    });
    await openConfiguration(fixture, el);
    http.expectOne(`${v1}/deployments/dep_seen`).flush(
      ok({
        deployment: { id: 'dep_seen', external_ref: { type: 'helm', name: 'payments' } },
        events: [],
      }),
    );
    await settle(fixture);
    expect(el.querySelector<HTMLInputElement>('#apply-release')!.value).toBe('payments');

    const select = el.querySelector<HTMLSelectElement>('#apply-artifact')!;
    select.value = 'chart';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    expect(el.textContent).not.toContain('stays in the namespace');

    const release = el.querySelector<HTMLInputElement>('#apply-release')!;
    release.value = 'payments-v2';
    release.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('payments stays in the namespace');
    expect(el.textContent).toContain('helm uninstall payments -n payments');

    release.value = 'payments';
    release.dispatchEvent(new Event('input'));
    release.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);
    const put = http.expectOne(`${v1}/applications/app_1/placements/tgt_stg`);
    expect(put.request.body).toEqual({
      apply_config: { definition_artifact: 'chart', values: [], release_name: 'payments' },
    });
    put.flush(ok({}));
    await drain(fixture);
  });

  it('warns that renaming the release leaves the old one running', async () => {
    const { fixture, el } = await renderApplication({
      artifacts: [chartArtifact],
      placements: [
        {
          application_id: 'app_1',
          target_id: 'tgt_stg',
          source: 'configured',
          apply_config: { definition_artifact: 'chart', release_name: 'ivaldi-app-1' },
          current_deployment_id: 'dep_1',
          current_release_id: 'rel_1',
        },
      ],
    });
    expect(el.textContent).toContain('Applies chart as ivaldi-app-1');
    await openConfiguration(fixture, el);
    const release = el.querySelector<HTMLInputElement>('#apply-release')!;
    expect(release.value).toBe('ivaldi-app-1');
    expect(el.textContent).not.toContain('stays in the namespace');

    release.value = 'payments-api';
    release.dispatchEvent(new Event('input'));
    await settle(fixture);
    expect(el.textContent).toContain('ivaldi-app-1 stays in the namespace');
    expect(el.textContent).toContain('installs payments-api beside it');
  });
});
