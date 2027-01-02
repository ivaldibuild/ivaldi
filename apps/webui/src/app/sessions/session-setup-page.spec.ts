import { TestBed } from '@angular/core/testing';
import { provideRouter, withComponentInputBinding } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { ApiClient } from '../api/api-client';
import { SessionSetupPage } from './session-setup-page';

const key = 'orchestration.default_agent';
const agent = (id: string, name: string) => ({
  id,
  display_name: name,
  has_access: true,
  model: 'openai/gpt',
  model_credential: 'openai',
});

describe("SessionSetupPage's default Agent", () => {
  let defaultAgent: object;
  let stored: unknown[];
  let granted: string[];
  const send = vi.fn();
  const get = async (path: string) => {
    switch (path.split('?')[0]) {
      case '/projects/prj_1':
        return { id: 'prj_1', workspace_id: 'wsp_1', display_name: 'Shop', archived_at: null };
      case '/projects/prj_1/session-setup':
        return {
          sandbox_profile: null,
          worker_pool_id: null,
          worker_pools: [],
          agents: [agent('prn_1', 'Crafter'), agent('prn_2', 'Mender')],
          default_agent: defaultAgent,
        };
      case '/settings/orchestration.worker_pool/resolved':
        return { level: null, locked: false, value: null };
      case '/settings':
        return stored;
      case '/me/permissions':
        return { granted };
      default:
        return { items: [], has_next: false };
    }
  };

  async function open() {
    send.mockReset();
    send.mockResolvedValue({});
    TestBed.configureTestingModule({
      providers: [
        provideRouter(
          [
            { path: 'projects/:projectId/session-setup', component: SessionSetupPage },
            { path: '**', children: [] },
          ],
          withComponentInputBinding(),
        ),
        { provide: ApiClient, useValue: { get, send, list: get } },
      ],
    });
    const harness = await RouterTestingHarness.create();
    await harness.navigateByUrl('/projects/prj_1/session-setup');
    const settle = async () => {
      await harness.fixture.whenStable();
      harness.detectChanges();
    };
    await settle();
    const section = harness.routeNativeElement!.querySelector<HTMLElement>('#default-agent')!;
    return { section, settle };
  }

  beforeEach(() => {
    stored = [];
    granted = ['session.manage'];
  });

  it("shows the Workspace's, and lets the Project choose its own", async () => {
    defaultAgent = {
      agent_id: 'prn_1',
      display_name: 'Crafter',
      level: 'workspace',
      locked: false,
      problem: 'no_access',
    };
    const { section, settle } = await open();
    expect(section.textContent).toContain('Crafter has no role on this Project');
    expect(section.querySelector('a[href$="#agents"]')).not.toBeNull();
    const select = section.querySelector('select')!;
    expect(select.selectedOptions[0].textContent).toContain('The Workspace’s: Crafter');

    select.value = 'prn_2';
    select.dispatchEvent(new Event('change'));
    await settle();
    expect(send).toHaveBeenCalledWith(
      'PUT',
      `/settings/${key}?workspace_id=wsp_1&project_id=prj_1`,
      { value: 'prn_2', expected_version: 0 },
    );
  });

  it('keeps a suspended one in view, and can go back to the Workspace’s', async () => {
    stored = [{ key, value: 'prn_9', version: 4 }];
    defaultAgent = {
      agent_id: 'prn_9',
      display_name: 'Retired',
      level: 'project',
      locked: false,
      problem: 'inactive',
    };
    const { section, settle } = await open();
    expect(section.textContent).toContain('Retired is suspended');
    const select = section.querySelector('select')!;
    expect(select.selectedOptions[0].textContent).toContain('Retired (suspended)');

    select.value = '';
    select.dispatchEvent(new Event('change'));
    await settle();
    expect(send).toHaveBeenCalledWith(
      'DELETE',
      `/settings/${key}?workspace_id=wsp_1&project_id=prj_1&expected_version=4`,
    );
  });

  it('offers no choice while a policy locks it, or without permission', async () => {
    defaultAgent = {
      agent_id: 'prn_1',
      display_name: 'Crafter',
      level: 'workspace',
      locked: true,
      problem: '',
    };
    const locked = await open();
    expect(locked.section.textContent).toContain('A policy lock fixes the default Agent');
    expect(locked.section.querySelector('select')).toBeNull();

    TestBed.resetTestingModule();
    defaultAgent = { ...defaultAgent, locked: false };
    granted = [];
    const reader = await open();
    expect(reader.section.textContent).toContain('Set by your Workspace.');
    expect(reader.section.querySelector('select')).toBeNull();
  });
});
