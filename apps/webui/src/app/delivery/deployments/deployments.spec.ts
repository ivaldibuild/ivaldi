import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { API_BASE_URL } from '../../api-base-url';
import { nowhereYet, readyForProduction } from '../releases/promotion.fixture';
import { DeployPage } from './deploy-page';
import { DeploymentList } from './deployment-list';
import { DeploymentPage, refreshMs } from './deployment-page';
import { DeploymentLogPanel, logRefreshMs } from './deployment-log';
import { VariablesApi } from '../variables/variables-api';

const v1 = 'https://cp.test/v1';
const ok = <T>(data: T) => ({ status: 'success', data });
const page = <T>(items: T[]) =>
  ok({ items, total_count: items.length, has_next: false, next_cursor: null });

const application = {
  id: 'app_1',
  workspace_id: 'wsp_1',
  project_id: 'prj_1',
  owner_team_id: 'team_1',
  slug: 'payments-api',
  display_name: 'payments-api',
};
const project = { id: 'prj_1', workspace_id: 'wsp_1', display_name: 'Payments', slug: 'payments' };
const environments = [
  { id: 'env_prd', display_name: 'Production', tier: 'production', execution_enabled: true },
  { id: 'env_stg', display_name: 'Staging', tier: 'staging', execution_enabled: true },
];
const targets = {
  env_stg: [
    {
      id: 'tgt_stg',
      environment_id: 'env_stg',
      display_name: 'staging-eu-1',
      cluster_id: 'cls_agent',
      locator: {},
    },
  ],
  env_prd: [
    {
      id: 'tgt_prd',
      environment_id: 'env_prd',
      display_name: 'prod-eu-1',
      cluster_id: 'cls_other',
      locator: {},
    },
  ],
};
const lifecycle = {
  id: 'lc_std',
  display_name: 'Standard',
  phases: [
    { id: 'ph_1', name: 'Staging', position: 0, environment_ids: ['env_stg'] },
    { id: 'ph_2', name: 'Production', position: 1, environment_ids: ['env_prd'] },
  ],
};
const channel = { id: 'ch_main', display_name: 'Mainline', lifecycle_id: 'lc_std', rules: [] };
const build = (version: string, digest: string) => ({
  id: 'bld_' + version,
  artifact_name: 'ghcr.io/northwind/payments-api',
  digest,
  version,
});
const release = (overrides: Record<string, unknown> = {}) => ({
  id: 'rel_2',
  application_id: 'app_1',
  channel_id: 'ch_main',
  version: '1.5.0',
  status: 'published',
  builds: [],
  ...overrides,
});
const placement = (target_id: string, current_release_id: string | null) => ({
  application_id: 'app_1',
  target_id,
  source: 'configured',
  apply_config: { definition_artifact: 'chart' },
  current_release_id,
});
const checks = (failing?: { name: string; reason: string }) => [
  { name: 'placement', ok: true, reason: '' },
  failing
    ? { name: failing.name, ok: false, reason: failing.reason }
    : { name: 'runtime_agent_assigned', ok: true, reason: '' },
];
const deployment = (overrides: Record<string, unknown> = {}) => ({
  id: 'dep_1',
  application_id: 'app_1',
  release_id: 'rel_2',
  environment_id: 'env_stg',
  target_id: 'tgt_stg',
  status: 'applying',
  source: 'executed',
  reason: 'rollout',
  findings: [],
  requested_at: '2026-11-07T10:00:00Z',
  started_at: '2026-11-07T10:00:00Z',
  finished_at: null,
  session_id: null,
  ...overrides,
});

describe('deployments', () => {
  let http: HttpTestingController;
  let navigate: ReturnType<typeof vi.spyOn>;

  function render<T>(component: Type<T>, inputs: Record<string, unknown>) {
    TestBed.configureTestingModule({
      imports: [component],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: API_BASE_URL, useValue: 'https://cp.test' },
        // A Release's variables have their own spec (variables/release-variables.spec.ts).
        {
          provide: VariablesApi,
          useValue: { releaseVariables: () => Promise.resolve({ revision: null, resolved: [] }) },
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

  const button = (el: HTMLElement, text: string) =>
    [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(text));

  const logLine = (position: number, level: string, message: string, attributes?: unknown) => ({
    position,
    deployment_id: 'dep_1',
    attempt: 'a1',
    sequence: position - 1,
    level,
    message,
    attributes,
    logged_at: '2026-11-07T10:00:0' + position + 'Z',
  });

  /** Answers the log reads under way, with `lines` first and nothing new after. */
  async function answerLog(
    fixture: ComponentFixture<unknown>,
    lines: ReturnType<typeof logLine>[] = [],
  ) {
    for (let i = 0; i < 5; i++) {
      const reads = http.match((r) => r.url.startsWith(`${v1}/deployments/dep_1/log`));
      if (reads.length === 0) {
        return;
      }
      for (const read of reads) {
        const after = Number(new URL(read.request.urlWithParams).searchParams.get('after'));
        read.flush(ok({ lines, next: lines.length ? lines[lines.length - 1].position : after }));
        lines = [];
      }
      await settle(fixture);
    }
  }

  afterEach(() => {
    vi.useRealTimers();
    http.verify();
  });

  describe('the Deploy page', () => {
    async function renderDeploy(
      releaseOverrides: Record<string, unknown> = {},
      attempts: ReturnType<typeof deployment>[] = [],
      inputs: Record<string, unknown> = {},
      progress = nowhereYet('rel_2'),
      running = 'rel_1',
    ) {
      const { fixture, el } = render(DeployPage, { id: 'rel_2', ...inputs });
      await settle(fixture);
      http.expectOne(`${v1}/releases/rel_2/progress`).flush(ok(progress));
      http.expectOne(`${v1}/releases/rel_2`).flush(ok(release(releaseOverrides)));
      await settle(fixture);
      http.expectOne(`${v1}/applications/app_1`).flush(ok(application));
      await settle(fixture);
      http.expectOne(`${v1}/projects/prj_1`).flush(ok(project));
      http
        .expectOne(`${v1}/applications/app_1/placements`)
        .flush(ok([placement('tgt_stg', running), placement('tgt_prd', null)]));
      http
        .expectOne((r) => r.url.startsWith(`${v1}/workspaces/wsp_1/environments`))
        .flush(page(environments));
      http.expectOne(`${v1}/applications/app_1/channels`).flush(ok([channel]));
      http.expectOne(`${v1}/workspaces/wsp_1/lifecycles`).flush(page([lifecycle]));
      http
        .expectOne(
          `${v1}/applications/app_1/deployments?limit=100&sort_by=requested_at&sort_order=desc&release_id=rel_2`,
        )
        .flush(page(attempts));
      await settle(fixture);
      http
        .expectOne((r) => r.url.startsWith(`${v1}/environments/env_prd/targets`))
        .flush(page(targets.env_prd));
      http
        .expectOne((r) => r.url.startsWith(`${v1}/environments/env_stg/targets`))
        .flush(page(targets.env_stg));
      if (running === 'rel_1') {
        http
          .expectOne(`${v1}/releases/rel_1`)
          .flush(ok(release({ id: 'rel_1', version: '1.4.0' })));
      }
      await settle(fixture);
      return { fixture, el };
    }

    async function choose(fixture: ComponentFixture<unknown>, el: HTMLElement, name: string) {
      const label = [...el.querySelectorAll('fieldset label')].find((l) =>
        l.textContent?.includes(name),
      )!;
      label.querySelector('input')!.click();
      await settle(fixture);
    }

    function commit(sha: string, title: string) {
      return {
        commit_sha: sha,
        source_id: 'src_1',
        title,
        message: title,
        author_name: 'Ada',
        author_email: 'ada@example.com',
        committed_at: '2026-11-08T10:00:00Z',
        url: null,
        change_id: 'chg_1',
        session_id: 'ses_1',
        work_item_id: 'wki_1',
      };
    }

    function level(value: string) {
      return {
        name: 'Log.Level',
        kind: 'text',
        values_path: 'log.level',
        deliver_as: null,
        winner: {
          value,
          secret: null,
          scope: { environment_ids: [], target_ids: [], channel_ids: [] },
          source: 'application',
        },
        beaten: [],
      };
    }

    function changes(
      targetId: string,
      failing?: { name: string; reason: string },
      removed: ReturnType<typeof commit>[] = [],
    ) {
      return ok({
        release_id: 'rel_2',
        target_id: targetId,
        current_release_id: 'rel_1',
        artifacts: [
          {
            artifact_id: 'art_api',
            artifact_name: 'api',
            previous: build('1.4.0', 'sha256:aaa'),
            next: build('1.5.0', 'sha256:bbb'),
            commit_shas: ['bbbbbbbb'],
            removed_commit_shas: removed.map((c) => c.commit_sha),
            unresolved: [],
          },
        ],
        checks: checks(failing),
        approval: { required: false, exempt: false, rule: '', reason: '' } as object | null,
        changes: [commit('bbbbbbbb', 'Add checkout')],
        removed_changes: removed,
        variable_changes: {
          against: 'deployment',
          deployment_id: 'dep_0',
          changes: [
            {
              name: 'Log.Level',
              before: level('info'),
              after: level('debug'),
            },
          ],
        },
      });
    }

    it("lists the Application's Targets in the order of the Release's Lifecycle", async () => {
      const { el } = await renderDeploy();

      expect(el.querySelector('h1')?.textContent).toContain('Deploy 1.5.0');
      const groups = [...el.querySelectorAll('fieldset > div')].map((g) =>
        g.textContent?.replace(/\s+/g, ' ').trim(),
      );
      expect(groups[0]).toContain('Staging');
      expect(groups[0]).toContain('staging-eu-1');
      expect(groups[0]).toContain('Runs 1.4.0');
      expect(groups[1]).toContain('prod-eu-1');
      expect(groups[1]).toContain('Nothing deployed yet');
      expect(button(el, 'Deploy 1.5.0')?.disabled).toBe(true);
    });

    it('names the Release itself on a Target already running it', async () => {
      const { el } = await renderDeploy({}, [], {}, nowhereYet('rel_2'), 'rel_2');

      expect(el.querySelector('fieldset')?.textContent).toContain('Runs 1.5.0');
    });

    it('starts with the Targets a link names chosen, and warns of an earlier problem', async () => {
      const { fixture, el } = await renderDeploy(
        {},
        [],
        { targets: 'tgt_prd,tgt_gone' },
        readyForProduction('rel_2', 'degraded'),
      );
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush(changes('tgt_prd'));
      await settle(fixture);

      const chosen = [...el.querySelectorAll('fieldset label')].filter(
        (l) => l.querySelector('input')!.checked,
      );
      expect(chosen.map((l) => l.textContent)).toEqual([expect.stringContaining('prod-eu-1')]);
      expect(el.textContent).toContain(
        'It was healthy in Staging, but later became degraded on staging-eu-1.',
      );
      expect(button(el, 'Deploy 1.5.0')?.disabled).toBe(false);
    });

    it('shows what changes on a Target and deploys there', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'staging-eu-1');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_stg`).flush(changes('tgt_stg'));
      await settle(fixture);

      const preview = el.querySelector('article[aria-label="staging-eu-1"]')!;
      const cells = [...preview.querySelector('table')!.querySelectorAll('tbody tr > *')].map((c) =>
        c.textContent?.trim(),
      );
      expect(cells).toEqual(['api', '1.4.0', '1.5.0']);
      expect(preview.textContent).toContain('Add checkout');
      expect(preview.textContent).toContain('Work item wki_1');
      expect(preview.textContent).toContain('The Application is placed on the Target');
      expect(preview.textContent).toContain(
        'These variables change from what the Target runs with.',
      );
      const variables = preview.querySelector('app-variable-changes table')!;
      expect(
        [...variables.querySelectorAll('tbody tr > *')].map((c) => c.textContent?.trim()),
      ).toEqual(['Log.Level', 'info', 'debug']);
      button(el, 'Deploy 1.5.0')!.click();
      await settle(fixture);

      const post = http.expectOne(`${v1}/releases/rel_2/deployments`);
      expect(post.request.body).toEqual({ target_ids: ['tgt_stg'] });
      post.flush(ok([deployment()]));
      await settle(fixture);
      expect(navigate).toHaveBeenCalledWith(['/deployments', 'dep_1']);
    });

    it('lists the commits a Release would take away from a Target', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'staging-eu-1');
      http
        .expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_stg`)
        .flush(changes('tgt_stg', undefined, [commit('cccccccc', 'Hotfix the cart')]));
      await settle(fixture);

      const preview = el.querySelector('article[aria-label="staging-eu-1"]')!;
      const added = preview.querySelector('ul[aria-label="Commits"]')!;
      const removed = preview.querySelector('ul[aria-label="Commits this removes"]')!;
      expect(added.textContent).toContain('Add checkout');
      expect(added.textContent).not.toContain('Hotfix the cart');
      expect(removed.textContent).toContain('Hotfix the cart');
      expect(removed.textContent).toContain('Work item wki_1');
    });

    it('says when a Deployment would wait for approval, and still deploys', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      const answer = changes('tgt_prd');
      const approval = {
        required: true,
        exempt: false,
        rule: 'arl_1',
        reason: 'Production changes need a second person',
      };
      http
        .expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`)
        .flush({ ...answer, data: { ...answer.data, approval } });
      await settle(fixture);

      const preview = el.querySelector('article[aria-label="prod-eu-1"]')!;
      expect(preview.querySelector('[role="note"]')?.textContent).toContain(
        'Needs approval: Production changes need a second person',
      );
      expect(el.textContent).toContain('It waits for a person’s approval before it starts.');
      expect(button(el, 'Deploy 1.5.0')?.disabled).toBe(false);
    });

    it('says when an approval rule lets a rollback start at once', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      const answer = changes('tgt_prd');
      const approval = {
        required: false,
        exempt: true,
        rule: 'arl_1',
        reason: 'a rollback to the previous release is exempt from this approval rule',
      };
      http
        .expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`)
        .flush({ ...answer, data: { ...answer.data, approval } });
      await settle(fixture);

      const preview = el.querySelector('article[aria-label="prod-eu-1"]')!;
      expect(preview.querySelector('[role="note"]')?.textContent).toContain(
        'Starts without approval',
      );
      expect(el.textContent).not.toContain('It waits for a person’s approval');
    });

    it('asks again about a rollback when it is to read the latest secrets', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      const answer = changes('tgt_prd');
      const rollback = (approval: object) => ({
        ...answer,
        data: { ...answer.data, reason: 'rollback', restores_deployment_id: 'dep_0', approval },
      });
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush(
        rollback({
          required: false,
          exempt: true,
          rule: 'arl_1',
          reason: 'a rollback to the previous release is exempt from this approval rule',
        }),
      );
      await settle(fixture);
      const preview = () => el.querySelector('article[aria-label="prod-eu-1"]')!;
      expect(preview().querySelector('[role="note"]')?.textContent).toContain(
        'Starts without approval',
      );

      const latest = [...el.querySelectorAll('label')]
        .find((l) => l.textContent?.includes('Roll back with the latest secrets'))!
        .querySelector('input')!;
      latest.click();
      await settle(fixture);
      expect(preview().textContent).toContain('Starts without approval');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd&secrets=latest`).flush(
        rollback({
          required: true,
          exempt: false,
          rule: 'arl_1',
          reason: 'Production changes need a second person',
        }),
      );
      await settle(fixture);
      expect(preview().querySelector('[role="note"]')?.textContent).toContain(
        'Needs approval: Production changes need a second person',
      );
      expect(el.textContent).toContain('It waits for a person’s approval before it starts.');
    });

    it('holds back while a chosen Target fails a check, and says why', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush(
        changes('tgt_prd', {
          name: 'runtime_agent_assigned',
          reason: 'the target has no agent assigned',
        }),
      );
      await settle(fixture);

      expect(el.textContent).toContain('Failed: A runtime agent serves the Target’s Cluster');
      expect(el.textContent).toContain('the target has no agent assigned');
      expect(button(el, 'Deploy 1.5.0')?.disabled).toBe(true);
      expect(el.textContent).toContain('Every chosen Target must pass its checks');
      expect(
        el.querySelector('article[aria-label="prod-eu-1"] [role="note"]')?.textContent,
      ).toContain('Production blocked: the target has no agent assigned.');
    });

    it('puts failed checks first and folds away the ones that passed', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush(
        changes('tgt_prd', {
          name: 'variables_defined',
          reason: '#{Database.Host} has no value',
        }),
      );
      await settle(fixture);

      const preview = el.querySelector('article[aria-label="prod-eu-1"]')!;
      const failed = preview.querySelector('ul[aria-label="Failed checks"]')!;
      expect(failed.textContent).toContain('#{Database.Host} has no value');
      const passed = preview.querySelector('details')!;
      expect(passed.open).toBe(false);
      expect(passed.querySelector('summary')?.textContent).toContain('1 check passed');
      expect(passed.textContent).toContain('Passed: The Application is placed on the Target');
      expect(
        failed.compareDocumentPosition(passed) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });

    it('names the Environment a Lifecycle phase waits on and links to its last attempt', async () => {
      const { fixture, el } = await renderDeploy({}, [
        deployment({ id: 'dep_9', status: 'failed', environment_id: 'env_stg' }),
      ]);

      await choose(fixture, el, 'prod-eu-1');
      const answer = changes('tgt_prd');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush({
        ...answer,
        data: {
          ...answer.data,
          checks: [
            { name: 'placement', ok: true, reason: '' },
            {
              name: 'phase_open',
              ok: false,
              reason:
                'the release needs a successful deployment in Staging first (phase "Staging")',
              environment_ids: ['env_stg'],
            },
          ],
        },
      });
      await settle(fixture);

      const block = el.querySelector('article[aria-label="prod-eu-1"] [role="note"]')!;
      expect(block.textContent).toContain(
        'Production blocked: this Release needs a successful Deployment in Staging first.',
      );
      expect(block.querySelector('a[href="/deployments/dep_9"]')?.textContent).toContain(
        'Review the failed attempt',
      );
    });

    it('blocks a Target policy would not let the reader deploy to', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'prod-eu-1');
      const answer = changes('tgt_prd');
      http
        .expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`)
        .flush({ ...answer, data: { ...answer.data, approval: null } });
      await settle(fixture);

      const review = el.querySelector('section[aria-labelledby="review-heading"]')!;
      expect(review.textContent).toContain('You can’t deploy here');
      expect(button(el, 'Deploy 1.5.0')?.disabled).toBe(true);
    });

    it('deploys to several Targets and lists what started', async () => {
      const { fixture, el } = await renderDeploy();

      await choose(fixture, el, 'staging-eu-1');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_stg`).flush(changes('tgt_stg'));
      await choose(fixture, el, 'prod-eu-1');
      http.expectOne(`${v1}/releases/rel_2/changes?target_id=tgt_prd`).flush(changes('tgt_prd'));
      await settle(fixture);

      const rows = [...el.querySelectorAll('section[aria-labelledby="review-heading"] li')].map(
        (r) => [...r.querySelectorAll('span:not(:has(span))')].map((c) => c.textContent?.trim()),
      );
      expect(rows).toEqual([
        ['Staging', 'staging-eu-1', 'Roll out', 'Starts without approval'],
        ['Production', 'prod-eu-1', 'Roll out', 'Starts without approval'],
      ]);
      expect(el.textContent).toContain('They all start without waiting for approval.');
      button(el, 'Deploy to Staging and Production')!.click();
      await settle(fixture);

      const post = http.expectOne(`${v1}/releases/rel_2/deployments`);
      expect(post.request.body).toEqual({ target_ids: ['tgt_stg', 'tgt_prd'] });
      post.flush(
        ok([
          deployment(),
          deployment({ id: 'dep_2', target_id: 'tgt_prd', status: 'awaiting_approval' }),
        ]),
      );
      await settle(fixture);

      const started = el.querySelector('[role="status"]')!;
      expect(started.textContent).toContain('1.5.0 is on its way to 2 Targets');
      expect(started.textContent).toContain('Awaiting approval');
      expect(started.querySelector('a[href="/deployments/dep_2"]')?.textContent).toContain(
        'prod-eu-1',
      );
      expect(navigate).not.toHaveBeenCalled();
    });

    it('only deploys a published Release', async () => {
      const { el } = await renderDeploy({ status: 'draft' });

      expect(el.querySelector('[role="alert"]')?.textContent).toContain(
        'Only a published Release can be deployed',
      );
      expect(el.querySelector('fieldset')).toBeNull();
    });
  });

  describe('the Deployment page', () => {
    async function renderDeployment(
      fixtureDeployment = deployment(),
      events: unknown[] = [],
      flushAll = true,
      log: ReturnType<typeof logLine>[] = [],
    ) {
      const rendered = render(DeploymentPage, { id: 'dep_1' });
      await settle(rendered.fixture);
      if (flushAll) {
        await answer(rendered.fixture, fixtureDeployment, events, log);
      }
      return rendered;
    }

    async function answer(
      fixture: ComponentFixture<unknown>,
      fixtureDeployment: ReturnType<typeof deployment>,
      events: unknown[] = [],
      log: ReturnType<typeof logLine>[] = [],
    ) {
      http
        .expectOne(`${v1}/deployments/dep_1`)
        .flush(ok({ deployment: fixtureDeployment, events }));
      await settle(fixture);
      http.expectOne(`${v1}/releases/rel_2`).flush(ok(release()));
      http.expectOne(`${v1}/applications/app_1`).flush(ok(application));
      http.expectOne(`${v1}/environments/env_stg`).flush(ok(environments[1]));
      http
        .expectOne((r) => r.url.startsWith(`${v1}/environments/env_stg/targets`))
        .flush(page(targets.env_stg));
      await settle(fixture);
      http.expectOne(`${v1}/projects/prj_1`).flush(ok(project));
      await settle(fixture);
      await answerLog(fixture, log);
    }

    it('shows the Release, Target, status and timeline, newest first', async () => {
      const { el } = await renderDeployment(deployment({ status: 'healthy' }), [
        {
          id: 'ev_1',
          kind: 'status_changed',
          status: 'applying',
          occurred_at: '2026-11-07T10:00:00Z',
          detail: null,
        },
        {
          id: 'ev_2',
          kind: 'progress',
          status: null,
          occurred_at: '2026-11-07T10:01:00Z',
          detail: { message: '2 of 3 pods ready' },
        },
        {
          id: 'ev_3',
          kind: 'status_changed',
          status: 'healthy',
          occurred_at: '2026-11-07T10:02:00Z',
          detail: null,
        },
      ]);

      expect(el.querySelector('h1')?.textContent).toContain('1.5.0 to staging-eu-1');
      expect(el.textContent).toContain('In Staging');
      expect(el.querySelector('a[href="/releases/rel_2"]')).not.toBeNull();
      const timeline = [
        ...el.querySelectorAll('section[aria-labelledby="timeline-heading"] li'),
      ].map((li) => li.querySelector('span.text-sm')?.textContent?.trim());
      expect(timeline).toEqual(['Healthy', '2 of 3 pods ready', 'Applying']);
      expect(button(el, 'Cancel deployment')).toBeUndefined();
    });

    it('says why a Deployment failed: its last step, the reason, and where to look', async () => {
      const { el } = await renderDeployment(
        deployment({ status: 'failed', finished_at: '2026-11-07T10:02:05Z' }),
        [
          {
            id: 'ev_1',
            kind: 'progress',
            status: null,
            occurred_at: '2026-11-07T10:00:30Z',
            detail: { step: 'applying', message: '' },
          },
          {
            id: 'ev_2',
            kind: 'status_changed',
            status: 'failed',
            occurred_at: '2026-11-07T10:02:05Z',
            detail: {
              reason: 'another operation is in progress for release payments-api',
              clear_with: 'helm rollback payments-api -n payments',
            },
          },
        ],
      );

      const diagnosis = el.querySelector('section[aria-labelledby="diagnosis-heading"]')!;
      const text = diagnosis.textContent?.replace(/\s+/g, ' ');
      expect(text).toContain('Why it failed');
      expect(text).toContain('Last reported stepApplying with Helm');
      expect(text).toContain('another operation is in progress for release payments-api');
      expect(text).toContain('helm rollback payments-api -n payments');
      expect(text).toContain('Ran for2m 05s');
      expect(diagnosis.querySelector('a[href="/clusters/cls_agent"]')).not.toBeNull();
      expect(diagnosis.querySelector('a[href="/environments/env_stg"]')).not.toBeNull();

      const timeline = [
        ...el.querySelectorAll('section[aria-labelledby="timeline-heading"] li'),
      ].map((li) => li.textContent?.replace(/\s+/g, ' ').trim());
      expect(timeline[0]).toContain(
        'Failed: another operation is in progress for release payments-api',
      );
      expect(timeline[0]).toMatch(/\d\d:\d\d:\d\d/);
      expect(el.querySelector('button[aria-label="Copy the Deployment ID"]')).not.toBeNull();
    });

    it('says the cause is unknown when the runtime agent reported none', async () => {
      const { el } = await renderDeployment(deployment({ status: 'failed' }), [
        {
          id: 'ev_1',
          kind: 'status_changed',
          status: 'failed',
          occurred_at: '2026-11-07T10:02:00Z',
          detail: null,
        },
      ]);

      const diagnosis = el.querySelector('section[aria-labelledby="diagnosis-heading"]')!;
      expect(diagnosis.textContent).toContain('None reported');
      expect(diagnosis.textContent).toContain(
        'The cause is unknown: the runtime agent reported no reason.',
      );
    });

    it('says which rules an observed Deployment broke', async () => {
      const { el } = await renderDeployment(
        deployment({ status: 'healthy', source: 'observed', findings: ['phase_not_open'] }),
      );

      const findings = el.querySelector('section[aria-labelledby="findings-heading"]');
      expect(findings?.textContent).toContain(
        'An earlier phase of the Lifecycle had not succeeded for this Release',
      );
      expect(findings?.textContent).not.toContain('phase_not_open');
      expect(el.querySelector('section[aria-labelledby="log-heading"]')?.textContent).toContain(
        'Another tool applied this Deployment',
      );
    });

    it('shows the log the runtime agent kept, with debug lines on request', async () => {
      const { fixture, el } = await renderDeployment(deployment({ status: 'failed' }), [], true, [
        logLine(1, 'info', 'pulling chart oci://ghcr.io/acme/api', { step: 'fetching' }),
        logLine(2, 'debug', 'preparing upgrade', { name: 'api' }),
        logLine(3, 'error', 'the apply failed', { reason: 'image pull backoff' }),
      ]);

      const log = () =>
        [...el.querySelectorAll('[role="log"] li')].map((li) =>
          li.textContent?.replace(/\s+/g, ' ').trim(),
        );
      expect(log()).toEqual([
        expect.stringContaining('INFO pulling chart oci://ghcr.io/acme/api step=fetching'),
        expect.stringContaining('ERROR the apply failed reason=image pull backoff'),
      ]);

      const debug = el.querySelector<HTMLInputElement>(
        'section[aria-labelledby="log-heading"] input[type="checkbox"]',
      )!;
      expect(debug.parentElement?.textContent).toContain('Show debug lines (1)');
      debug.click();
      await settle(fixture);
      expect(log()[1]).toContain('DEBUG preparing upgrade name=api');
    });

    it('cancels a Deployment waiting for approval once confirmed', async () => {
      const { fixture, el } = await renderDeployment(
        deployment({ status: 'awaiting_approval', started_at: null }),
      );
      expect(el.textContent).toContain('Waiting for approval');

      button(el, 'Cancel deployment')!.click();
      await settle(fixture);
      expect(el.querySelector('[role="alertdialog"]')?.textContent).toContain(
        "1.5.0 won't be applied to staging-eu-1",
      );
      [...el.querySelectorAll('[role="alertdialog"] button')]
        .find((b) => b.textContent?.includes('Cancel deployment'))!
        .dispatchEvent(new Event('click'));
      await settle(fixture);
      http
        .expectOne(`${v1}/deployments/dep_1/cancel`)
        .flush(ok({ deployment: deployment({ status: 'cancelled' }), events: [] }));
      await settle(fixture);
      await answer(fixture, deployment({ status: 'cancelled' }));

      expect(el.textContent).toContain('Cancelled');
      expect(el.querySelector('[role="alertdialog"]')).toBeNull();
      expect(button(el, 'Cancel deployment')).toBeUndefined();
    });

    it('looks again while the Deployment is still moving', async () => {
      const { fixture } = await renderDeployment(deployment({ status: 'applying' }));

      await new Promise((resolve) => setTimeout(resolve, refreshMs + 50));
      await answer(fixture, deployment({ status: 'healthy' }));

      // Healthy no longer moves by itself: nothing more is asked for.
      await new Promise((resolve) => setTimeout(resolve, refreshMs + 50));
      http.expectNone(`${v1}/deployments/dep_1`);
    }, 15000);
  });

  describe('the Deployment log', () => {
    it('reads new lines while applying, once more when it stops, then no more', async () => {
      const { fixture, el } = render(DeploymentLogPanel, {
        deploymentId: 'dep_1',
        status: 'applying',
      });
      await settle(fixture);
      http
        .expectOne(`${v1}/deployments/dep_1/log?after=0`)
        .flush(ok({ lines: [logLine(1, 'info', 'pulling chart')], next: 1 }));
      await settle(fixture);
      expect(el.querySelector('[role="log"]')?.getAttribute('aria-live')).toBe('polite');

      await new Promise((resolve) => setTimeout(resolve, logRefreshMs + 50));
      http
        .expectOne(`${v1}/deployments/dep_1/log?after=1`)
        .flush(ok({ lines: [logLine(2, 'info', 'applying release api')], next: 2 }));
      await settle(fixture);

      fixture.componentRef.setInput('status', 'progressing');
      await settle(fixture);
      http
        .expectOne(`${v1}/deployments/dep_1/log?after=2`)
        .flush(ok({ lines: [logLine(3, 'info', 'applied')], next: 3 }));
      await settle(fixture);
      expect(el.querySelectorAll('[role="log"] li').length).toBe(3);

      await new Promise((resolve) => setTimeout(resolve, logRefreshMs + 50));
      http.expectNone((r) => r.url.startsWith(`${v1}/deployments/dep_1/log`));
    }, 10000);

    it('waits for the apply to start before reading', async () => {
      const { fixture, el } = render(DeploymentLogPanel, {
        deploymentId: 'dep_1',
        status: 'awaiting_approval',
      });
      await settle(fixture);
      expect(el.textContent).toContain('The log starts when the runtime agent starts applying');
    });
  });

  describe("the Application's Deployments", () => {
    it('lists them with their Release, Target and status', async () => {
      const { fixture, el } = render(DeploymentList, {
        applicationId: 'app_1',
        targets: [...targets.env_stg, ...targets.env_prd],
        environments,
      });
      await settle(fixture);
      http
        .expectOne(
          `${v1}/applications/app_1/deployments?limit=20&sort_by=requested_at&sort_order=desc`,
        )
        .flush(page([deployment({ status: 'healthy' })]));
      await settle(fixture);
      http.expectOne(`${v1}/releases/rel_2`).flush(ok(release()));
      await settle(fixture);

      const row = el.querySelector('tbody tr')!;
      expect(row.querySelector('a')?.textContent?.trim()).toBe('1.5.0 to staging-eu-1');
      expect(row.querySelector('a')?.getAttribute('href')).toBe('/deployments/dep_1');
      expect(row.textContent).toContain('Healthy');
      expect(el.textContent).toContain('1 Deployment');
    });
  });
});
