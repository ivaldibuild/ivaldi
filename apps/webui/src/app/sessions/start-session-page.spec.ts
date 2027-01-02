import { TestBed } from '@angular/core/testing';
import { provideRouter, withComponentInputBinding } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { ApiClient, ApiError } from '../api/api-client';
import { StartSessionPage } from './start-session-page';

const url = '/projects/prj_1/work-items/7/sessions/new';
const list = (items: unknown[]) => ({ items, total_count: items.length, has_next: false });
const pool = (id: string, name: string, more = {}) => ({
  id,
  display_name: name,
  sandbox_provider: 'exe.dev',
  online_workers: 1,
  free_slots: 2,
  outbound: 'blocked',
  model_credentials: ['openai'],
  ...more,
});
const agent = (id: string, name: string, more = {}) => ({
  id,
  display_name: name,
  has_access: true,
  model: 'openai/gpt',
  model_credential: 'openai',
  harness: 'opencode',
  tools: ['open_pull_request'],
  max_turns: 40,
  max_cost: 0,
  ...more,
});
const ready = {
  default_agent: { agent_id: '', display_name: '', level: '', locked: false, problem: 'not_set' },
  worker_pool_id: 'wpl_1',
  worker_pools: [pool('wpl_1', 'Main'), pool('wpl_2', 'Spare')],
  sandbox_profile: {
    id: 'sbp_1',
    name: 'Default',
    base: 'image',
    egress: [],
    max_duration: '4h0m0s',
  },
  agents: [agent('prn_new', 'Newcomer', { has_access: false }), agent('prn_1', 'Crafter')],
};

describe('StartSessionPage', () => {
  let setup: unknown;
  let assignee: string | null = null;
  let harness: RouterTestingHarness;
  const send = vi.fn();
  const get = async (path: string) => {
    switch (path.split('?')[0]) {
      case '/projects/prj_1':
        return { id: 'prj_1', display_name: 'Shop' };
      case '/projects/prj_1/work-items/7':
        return {
          id: 'wki_1',
          number: 7,
          title: 'Search',
          status: 'ready',
          archived_at: null,
          assignee_principal_id: assignee,
        };
      case '/work-items/wki_1/sessions':
        return list([]);
      case '/projects/prj_1/sources':
        return list(sources);
      case '/projects/prj_1/session-setup':
        return setup;
      case '/me/permissions':
        return { granted: ['session.create'] };
      default:
        throw new Error(path);
    }
  };
  const sources = [
    { id: 'src_1', full_name: 'acme/app', default_branch: 'main', archived_at: null },
  ];

  async function open(): Promise<HTMLElement> {
    send.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideRouter(
          [
            {
              path: 'projects/:projectId/work-items/:number/sessions/new',
              component: StartSessionPage,
            },
            { path: '**', children: [] },
          ],
          withComponentInputBinding(),
        ),
        { provide: ApiClient, useValue: { get, send } },
      ],
    });
    harness = await RouterTestingHarness.create();
    await harness.navigateByUrl(url);
    await settle();
    return harness.routeNativeElement!;
  }
  async function settle() {
    await harness.fixture.whenStable();
    harness.detectChanges();
  }
  const submit = (el: HTMLElement) => el.querySelector<HTMLButtonElement>('button[type=submit]')!;

  it('starts with the only Agent that is ready, on the pool a person picks', async () => {
    setup = ready;
    const el = await open();
    expect(el.textContent).toContain('It has no role on this Project.');
    expect(submit(el).disabled).toBe(false);
    const runsWith = el.querySelector('aside')!.textContent;
    expect(runsWith).toContain('openai/gpt');
    expect(runsWith).toContain('Open pull requests');
    expect(runsWith).toContain('Stops after 40 turns.');
    const pools = el.querySelector('select')!;
    pools.value = 'wpl_2';
    pools.dispatchEvent(new Event('change'));
    harness.detectChanges();

    el.querySelector<HTMLInputElement>('input[value=plan_first]')!.click();
    send.mockRejectedValueOnce(new ApiError(409, 'No worker can take it now'));
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle();
    expect(send).toHaveBeenCalledWith('POST', '/work-items/wki_1/sessions', {
      agent_id: 'prn_1',
      instructions: '',
      mode: 'plan_first',
      sources: ['src_1'],
      base_ref: '',
      worker_pool_id: 'wpl_2',
    });
    expect(el.textContent).toContain('No worker can take it now');
  });

  it("chooses the Project's default Agent, unless the Work Item has an Agent", async () => {
    setup = {
      ...ready,
      agents: [...ready.agents, agent('prn_2', 'Mender'), agent('prn_3', 'Tester')],
      default_agent: { ...ready.default_agent, agent_id: 'prn_2', problem: '' },
    };
    const chosen = (el: HTMLElement) =>
      el.querySelector<HTMLInputElement>('input[name=agent]:checked')?.value;
    const cases: [string | null, string | undefined][] = [
      [null, 'prn_2'],
      ['prn_someone', 'prn_2'],
      ['prn_3', 'prn_3'],
      ['prn_new', undefined],
    ];
    for (const [assigned, expected] of cases) {
      assignee = assigned;
      TestBed.resetTestingModule();
      expect(chosen(await open())).toBe(expected);
    }
    assignee = null;
  });

  it('matches the harness, provider, free slot and plan support on one worker', async () => {
    const route = {
      harness: 'claude-code',
      provider: 'bedrock',
      credential: 'team',
      takes_plans: true,
      free_slots: 1,
    };
    setup = {
      ...ready,
      agents: [
        agent('prn_1', 'Crafter', {
          harness: 'claude-code',
          model: 'bedrock/us.anthropic.claude-test',
          model_credential: 'team',
        }),
      ],
      worker_pools: [
        pool('wpl_1', 'Main', {
          model_credentials: [],
          routes: [
            { ...route, takes_plans: false },
            { ...route, free_slots: 0 },
            { ...route, provider: 'anthropic' },
            { ...route, harness: 'opencode' },
            { ...route, credential: 'another' },
          ],
        }),
      ],
    };
    const el = await open();
    expect(submit(el).disabled).toBe(false);
    el.querySelector<HTMLInputElement>('input[value=plan_first]')!.click();
    await settle();
    expect(submit(el).disabled).toBe(true);
    expect(el.textContent).toContain('All workers with this configuration are busy.');
  });

  const personal = agent('prn_1', 'Personal', {
    harness: 'claude-code',
    model: 'anthropic/claude-sonnet-4-6',
    model_credential: 'team',
    claude_subscription: true,
  });
  const shared = {
    harness: 'claude-code',
    provider: 'anthropic',
    credential: 'team',
    free_slots: 1,
    takes_plans: true,
  };
  it('never substitutes a shared key for a personal subscription', async () => {
    setup = {
      ...ready,
      agents: [personal],
      worker_pools: [pool('wpl_1', 'Main', { routes: [shared] })],
    };
    const el = await open();
    expect(submit(el).disabled).toBe(true);
    expect(el.textContent).toContain('No worker has your personal Claude subscription');
  });

  it('asks the starter to confirm the use of their Claude subscription', async () => {
    setup = {
      ...ready,
      agents: [personal],
      worker_pools: [
        pool('wpl_1', 'Main', { routes: [{ ...shared, owner_principal_id: 'prn_me' }] }),
      ],
    };
    const el = await open();
    expect(submit(el).textContent).toContain('Start with my Claude subscription');
    send.mockRejectedValueOnce(new ApiError(409, 'No worker'));
    submit(el).click();
    await settle();
    expect(send).toHaveBeenCalledWith(
      'POST',
      '/work-items/wki_1/sessions',
      expect.objectContaining({ claude_subscription: true }),
    );
  });

  it('says what is missing, with where to put it right', async () => {
    setup = {
      ...ready,
      sandbox_profile: null,
      worker_pools: [pool('wpl_1', 'Main', { online_workers: 0, free_slots: null })],
    };
    const el = await open();
    expect(el.textContent).toContain('no default Sandbox Profile');
    expect(el.textContent).toContain('No worker is connected to Main.');
    expect(el.querySelector('a[href="/worker-pools/wpl_1"]')).not.toBeNull();
    expect(submit(el).disabled).toBe(true);
  });
});
