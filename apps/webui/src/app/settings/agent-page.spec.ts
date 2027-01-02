import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { CurrentUser } from '../api/current-user';
import { API_BASE_URL } from '../api-base-url';
import { AgentPage } from './agent-page';

const v1 = 'https://cp.test/v1';
const ok = <T>(data: T) => ({ status: 'success', data });
const page = <T>(items: T[]) =>
  ok({ items, total_count: items.length, has_next: false, next_cursor: null });

const membership = {
  team_id: 'tem_pay',
  slug: 'payments',
  display_name: 'Payments',
  role: 'member',
  archived_at: null as string | null,
};
const agent = {
  id: 'prn_bot',
  organization_id: 'org_1',
  kind: 'agent',
  display_name: 'Release helper',
  status: 'active',
  metadata: {},
  created_at: '2026-11-01T10:00:00Z',
  updated_at: '2026-11-01T10:00:00Z',
  slug: 'release-helper',
  system_prompt: 'Ship carefully.',
  harness: 'opencode',
  model: 'openai/gpt-5',
  model_credential: 'openai',
  tools: ['get_work_item'],
  max_turns: 40,
  max_cost: 0,
  teams: [membership],
};
const worker = (credentials: string[], online = true) => ({
  id: 'prn_worker',
  display_name: 'worker-1',
  online,
  runs_sessions: true,
  model_credentials: credentials,
});
const team = (id: string, name: string) => ({
  id,
  organization_id: 'org_1',
  slug: name.toLowerCase(),
  display_name: name,
  description: null,
  members: [],
  created_at: '2026-11-01T10:00:00Z',
  updated_at: '2026-11-01T10:00:00Z',
  archived_at: null as string | null,
});

describe('AgentPage', () => {
  let http: HttpTestingController;

  async function render(
    role: string,
    data = agent,
    teams = [team('tem_pay', 'Payments')],
    workers = [worker(['openai', 'openrouter'])],
    models: { credential: string; models: string[] }[] = [],
  ): Promise<{ fixture: ComponentFixture<AgentPage>; el: HTMLElement }> {
    TestBed.configureTestingModule({
      imports: [AgentPage],
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        provideRouter([]),
        { provide: API_BASE_URL, useValue: 'https://cp.test' },
        {
          provide: CurrentUser,
          useValue: {
            organization: signal({ id: 'org_1', slug: 'northwind', display_name: 'Northwind' }),
            canManageOrganization: signal(['owner', 'admin'].includes(role)),
          },
        },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    const fixture = TestBed.createComponent(AgentPage);
    fixture.componentRef.setInput('id', 'prn_bot');
    fixture.detectChanges();
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot`).flush(ok(data));
    http.expectOne(`${v1}/teams?limit=100`).flush(page(teams));
    await settle(fixture);
    if (role !== 'member') {
      http
        .expectOne(`${v1}/worker-pools?limit=100`)
        .flush(page([{ id: 'wpl_1', display_name: 'Main' }]));
      await settle(fixture);
      http.expectOne(`${v1}/worker-pools/wpl_1/workers`).flush(ok(workers));
      await settle(fixture);
      http.expectOne(`${v1}/worker-pools/wpl_1/models`).flush(ok(models));
      await settle(fixture);
    }
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  async function settle(fixture: ComponentFixture<unknown>): Promise<void> {
    for (let i = 0; i < 3; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      fixture.detectChanges();
    }
  }

  async function type(fixture: ComponentFixture<unknown>, selector: string, value: string) {
    const field = (fixture.nativeElement as HTMLElement).querySelector<
      HTMLInputElement | HTMLSelectElement
    >(selector)!;
    field.value = value;
    field.dispatchEvent(new Event('input'));
    field.dispatchEvent(new Event('blur'));
    await settle(fixture);
  }

  async function submitRun(fixture: ComponentFixture<unknown>) {
    (fixture.nativeElement as HTMLElement)
      .querySelector('form[aria-labelledby="run-heading"]')!
      .dispatchEvent(new Event('submit', { cancelable: true }));
    await settle(fixture);
  }

  function button(el: HTMLElement, text: string): HTMLButtonElement | undefined {
    return [...el.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);
  }

  afterEach(() => {
    vi.unstubAllGlobals();
    http.verify();
  });

  it('saves a personal subscription only for Claude Code and Anthropic models', async () => {
    // The field error measures its height with ResizeObserver, which jsdom lacks.
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );
    const { fixture, el } = await render('admin', {
      ...agent,
      harness: 'claude-code',
      model: 'bedrock/us.anthropic.claude-test',
    });
    el.querySelector<HTMLInputElement>('#agent-subscription')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('Choose an anthropic/claude- model');
    await type(fixture, '#agent-model', 'anthropic/claude-sonnet-4-6');
    await submitRun(fixture);
    const patch = http.expectOne(`${v1}/agents/prn_bot`);
    const body = { claude_subscription: true, model: 'anthropic/claude-sonnet-4-6' };
    expect(patch.request.body).toEqual(body);
    patch.flush(ok({ ...agent, ...body, harness: 'claude-code' }));
    await settle(fixture);
  });

  it('shows the system prompt and Team memberships', async () => {
    const { el } = await render('member');

    expect(el.textContent).toContain('Ship carefully.');
    expect(el.querySelector('tbody a')?.textContent?.trim()).toBe('Payments');
    expect(el.querySelector('#agent-prompt')).toBeNull();
  });

  it('saves a changed system prompt', async () => {
    const { fixture, el } = await render('admin');

    const prompt = el.querySelector<HTMLTextAreaElement>('#agent-prompt')!;
    prompt.value = 'Prefer the graph.';
    prompt.dispatchEvent(new Event('input'));
    await settle(fixture);
    button(el, 'Save changes')!.click();
    await settle(fixture);

    const patch = http.expectOne(`${v1}/agents/prn_bot`);
    expect(patch.request.method).toBe('PATCH');
    expect(patch.request.body).toEqual({ system_prompt: 'Prefer the graph.' });
    patch.flush(ok({ ...agent, system_prompt: 'Prefer the graph.' }));
    await settle(fixture);

    expect((el.querySelector('#agent-prompt') as HTMLTextAreaElement).value).toBe(
      'Prefer the graph.',
    );
  });

  it('shows how the Agent runs to someone who cannot change it', async () => {
    const { el } = await render('member');

    const run = el.querySelector('section[aria-labelledby="run-heading"]')!;
    expect(run.querySelector('form')).toBeNull();
    expect(run.textContent).toContain('openai/gpt-5');
    expect(run.textContent).toContain('Read the Work Item');
    expect(run.textContent).toContain('40 turns');
  });

  it('saves only what changed in how it runs, and keeps an unsaved prompt', async () => {
    const { fixture, el } = await render('admin');

    await type(fixture, '#agent-prompt', 'Not saved yet.');
    await type(fixture, '#agent-credential', 'openrouter');
    await type(fixture, '#agent-model', ' openrouter/deepseek/flash ');
    await type(fixture, '#agent-max-turns', '');
    await type(fixture, '#agent-max-cost', '2.50');
    const tools = [...el.querySelectorAll<HTMLInputElement>('fieldset input[type=checkbox]')];
    expect(tools.map((t) => t.checked)).toEqual([true, false, false, false, false]);
    tools[3].click();
    await submitRun(fixture);

    const patch = http.expectOne(`${v1}/agents/prn_bot`);
    const body = {
      model: 'openrouter/deepseek/flash',
      model_credential: 'openrouter',
      tools: ['get_work_item', 'open_pull_request'],
      max_turns: 0,
      max_cost: 2.5,
    };
    expect(patch.request.body).toEqual(body);
    patch.flush(ok({ ...agent, ...body }));
    await settle(fixture);

    expect(el.textContent).toContain('Saved. New Sessions will use it.');
    expect(el.querySelector<HTMLInputElement>('#agent-model')!.value).toBe(body.model);
    expect(el.querySelector<HTMLTextAreaElement>('#agent-prompt')!.value).toBe('Not saved yet.');
  });

  it('refuses a model without its provider, and limits that are not numbers', async () => {
    const { fixture, el } = await render('admin');

    await type(fixture, '#agent-model', 'gpt-5');
    await type(fixture, '#agent-max-turns', '1.5');
    await type(fixture, '#agent-max-cost', '$5');
    await submitRun(fixture);

    http.expectNone(`${v1}/agents/prn_bot`);
    expect(el.querySelectorAll('hlm-field-error').length).toBe(3);
    expect(document.activeElement?.id).toBe('agent-model');
  });

  it('names only what the Agent still needs to run', async () => {
    const { el } = await render('admin', { ...agent, model_credential: '' });

    expect(el.textContent).toContain('It needs the credential that opens its model.');
  });

  it('warns when no connected worker has the model credential', async () => {
    const { fixture, el } = await render('admin', agent, undefined, [
      worker(['openai'], false),
      worker(['openrouter']),
    ]);

    expect(el.textContent).toContain('No connected worker has “openai”');
    await type(fixture, '#agent-credential', 'openrouter');
    expect(el.textContent).not.toContain('No connected worker has');
    expect(el.textContent).toContain('Workers in Main have it.');
  });

  describe('suggesting models', () => {
    const models = [
      { credential: 'openai', models: ['openai/gpt-6.1-sol', 'openai/gpt-5'] },
      { credential: 'openrouter', models: ['openrouter/deepseek/flash', 'openrouter/qwen/coder'] },
    ];
    const workers = [worker(['openai', 'openrouter'])];
    const options = () => [...document.querySelectorAll('[role=option]')];
    const names = () => options().map((option) => option.textContent?.trim());

    // jsdom doesn't have it.
    beforeEach(() => (Element.prototype.scrollIntoView = () => undefined));

    it('suggests the models of the chosen credential, and narrows them while typing', async () => {
      const { fixture, el } = await render('admin', agent, undefined, workers, models);
      const box = el.querySelector<HTMLInputElement>('#agent-model')!;
      expect(box.value).toBe('openai/gpt-5');

      box.click();
      await settle(fixture);
      expect(names()).toEqual(['openai/gpt-6.1-sol', 'openai/gpt-5']);

      await type(fixture, '#agent-credential', 'openrouter');
      expect(el.textContent).toContain("The list from “openrouter” doesn't have this model.");
      await type(fixture, '#agent-model', 'openrouter/deepseek/flashy');
      expect(el.textContent).toContain("The list from “openrouter” doesn't have this model.");
      box.value = 'router FLASH';
      box.dispatchEvent(new Event('input'));
      await settle(fixture);
      expect(names()).toEqual(['openrouter/deepseek/flash']);

      (options()[0] as HTMLElement).click();
      await settle(fixture);
      expect(box.value).toBe('openrouter/deepseek/flash');
      expect(box.getAttribute('aria-expanded')).toBe('false');
      expect(el.textContent).not.toContain("doesn't have this model");
    });

    it('chooses the credential of a model when none is chosen', async () => {
      const bare = { ...agent, model: '', model_credential: '' };
      const { fixture, el } = await render('admin', bare, undefined, workers, models);

      el.querySelector<HTMLInputElement>('#agent-model')!.click();
      await settle(fixture);
      expect(options().length).toBe(4);
      (options()[3] as HTMLElement).click();
      await settle(fixture);
      await submitRun(fixture);

      const patch = http.expectOne(`${v1}/agents/prn_bot`);
      const body = { model: 'openrouter/qwen/coder', model_credential: 'openrouter' };
      expect(patch.request.body).toEqual(body);
      patch.flush(ok({ ...agent, ...body }));
      await settle(fixture);
    });
  });

  it('suspends and reactivates the Agent', async () => {
    const { fixture, el } = await render('admin');

    button(el, 'Suspend')!.click();
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot/default-projects`).flush(ok([]));
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot/suspend`).flush(ok({ ...agent, status: 'suspended' }));
    await settle(fixture);
    expect(button(el, 'Reactivate')).toBeDefined();

    button(el, 'Reactivate')!.click();
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot/reactivate`).flush(ok({ ...agent, status: 'active' }));
    await settle(fixture);
    expect(button(el, 'Suspend')).toBeDefined();
  });

  it('shows which Projects lose their default Agent before suspending it', async () => {
    const { fixture, el } = await render('admin');
    const suspend = async () => {
      button(el, 'Suspend')!.click();
      await settle(fixture);
      http
        .expectOne(`${v1}/agents/prn_bot/default-projects`)
        .flush(ok([{ id: 'prj_1', workspace_id: 'wsp_1', display_name: 'Shop' }]));
      await settle(fixture);
    };

    await suspend();
    expect(el.querySelector('[role=alert]')!.textContent).toContain(
      'Release helper is the default Agent of a Project',
    );
    expect(el.querySelector('a[href="/projects/prj_1/session-setup#default-agent"]')).toBeTruthy();
    button(el, 'Cancel')!.click();
    await settle(fixture);
    expect(el.querySelector('[role=alert]')).toBeNull();

    await suspend();
    button(el, 'Suspend anyway')!.click();
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot/suspend`).flush(ok({ ...agent, status: 'suspended' }));
    await settle(fixture);
    expect(el.querySelector('[role=alert]')).toBeNull();
    expect(button(el, 'Reactivate')).toBeDefined();
  });

  it('adds the Agent to another Team', async () => {
    const { fixture, el } = await render('admin', agent, [
      team('tem_pay', 'Payments'),
      team('tem_ops', 'Operations'),
    ]);

    const select = el.querySelector<HTMLSelectElement>('#team-to-add')!;
    select.value = 'tem_ops';
    select.dispatchEvent(new Event('change'));
    await settle(fixture);
    el.querySelector('form[aria-label="Add to Team"]')!.dispatchEvent(new Event('submit'));
    await settle(fixture);

    const put = http.expectOne(`${v1}/teams/tem_ops/members/prn_bot`);
    expect(put.request.method).toBe('PUT');
    expect(put.request.body).toEqual({ role: 'member' });
    put.flush(ok(team('tem_ops', 'Operations')));
    await settle(fixture);
    http.expectOne(`${v1}/agents/prn_bot`).flush(
      ok({
        ...agent,
        teams: [
          membership,
          {
            team_id: 'tem_ops',
            slug: 'operations',
            display_name: 'Operations',
            role: 'member',
            archived_at: null,
          },
        ],
      }),
    );
    await settle(fixture);

    expect(el.querySelectorAll('tbody tr').length).toBe(2);
  });
});
