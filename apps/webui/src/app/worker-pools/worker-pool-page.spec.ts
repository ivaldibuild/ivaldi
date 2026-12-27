import { TestBed } from '@angular/core/testing';
import { provideRouter, withComponentInputBinding } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { ApiClient } from '../api/api-client';
import { CurrentUser } from '../api/current-user';
import { WorkerPoolPage } from './worker-pool-page';

const store = (id: string, name: string, more = {}) => ({
  id,
  organization_id: 'org_1',
  workspace_id: 'wsp_1',
  display_name: name,
  kind: 'vault',
  access: { mode: 'federated' },
  settings: {},
  credential_set_at: null,
  ...more,
});
const openai = {
  id: 'wpk_1',
  purpose: 'model',
  name: 'openai',
  secret_store_id: 'sst_1',
  secret_store: { display_name: 'Vault', address: '', unusable: '' },
  path: 'workers/openai',
  field: '',
  version: '',
  base_url: 'https://api.openai.com',
  header: '',
};
const worker = (name: string, report: unknown) => ({
  id: name,
  display_name: name,
  online: true,
  runs_sessions: true,
  free_slots: 1,
  outbound: 'blocked',
  model_credentials: [],
  pool_keys: report,
  last_report_at: '2026-12-27T10:00:00Z',
});
const status = (more: object) => ({
  purpose: 'model',
  name: 'openai',
  source: 'pool',
  ready: true,
  ...more,
});

describe('WorkerPoolPage', () => {
  let harness: RouterTestingHarness;
  let list: { revision: string; keys: unknown[] };
  let workers: unknown[];
  const send = vi.fn();
  const get = async (path: string) => {
    switch (path.split('?')[0]) {
      case '/worker-pools/wpl_1':
        return { id: 'wpl_1', display_name: 'Main', sandbox_provider: 'exe.dev' };
      case '/worker-pools/wpl_1/workers':
        return workers;
      case '/worker-pools/wpl_1/keys':
        return list;
      case '/workspaces':
        return [{ id: 'wsp_1', display_name: 'Shop' }];
      case '/workspaces/wsp_1/secret-stores':
        return [
          store('sst_0', 'In-cluster', { kind: 'kubernetes', access: { mode: 'runtime_agent' } }),
          store('sst_1', 'Vault'),
          store('sst_2', 'Doppler', { kind: 'doppler', access: { mode: 'brokered' } }),
        ];
      case '/secret-stores/federation':
        return { issuer: 'https://ivaldi.example.com/federation' };
      case '/me/permissions':
        return { granted: ['secret_store.manage'] };
      default:
        throw new Error(path);
    }
  };

  async function open(): Promise<HTMLElement> {
    send.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideRouter(
          [{ path: 'worker-pools/:id', component: WorkerPoolPage }],
          withComponentInputBinding(),
        ),
        { provide: ApiClient, useValue: { get, send } },
        { provide: CurrentUser, useValue: { canManageOrganization: () => true } },
      ],
    });
    harness = await RouterTestingHarness.create();
    await harness.navigateByUrl('/worker-pools/wpl_1');
    await settle();
    return harness.routeNativeElement!;
  }
  async function settle() {
    await harness.fixture.whenStable();
    harness.detectChanges();
  }
  const text = (el: Element) => el.textContent!.replace(/\s+/g, ' ');
  const click = async (el: HTMLElement, label: string) => {
    [...el.querySelectorAll('button')].find((b) => text(b).includes(label))!.click();
    await settle();
  };

  it('sets a key from a store workers can open, then says whether one read it', async () => {
    list = { revision: '', keys: [] };
    workers = [worker('mac', { revision: '', keys: [] })];
    const el = await open();
    await click(el, 'Add a model credential');
    const options = [...el.querySelectorAll<HTMLOptionElement>('#key-store option')];
    expect(options.filter((o) => !o.disabled).map(text)).toEqual([' Vault ']);
    expect(text(el)).toContain('Doppler: it has no minting credential yet');
    expect(text(el)).toContain('org:org_1:store:sst_1:pool:wpl_1');

    const service = el.querySelector<HTMLSelectElement>('#key-service')!;
    service.value = 'openai';
    service.dispatchEvent(new Event('change'));
    const path = el.querySelector<HTMLInputElement>('#key-path')!;
    path.value = 'workers/openai';
    path.dispatchEvent(new Event('input'));
    harness.detectChanges();
    send.mockResolvedValue(openai);
    list = { revision: 'r1', keys: [openai] };
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle();
    expect(send).toHaveBeenCalledWith('POST', '/worker-pools/wpl_1/keys', {
      purpose: 'model',
      name: 'openai',
      secret_store_id: 'sst_1',
      path: 'workers/openai',
      field: undefined,
      version: undefined,
      base_url: 'https://api.openai.com',
      header: undefined,
    });
    expect(text(el)).toContain('Waiting for a worker to read it');
  });

  it('does not move a key to another store when its own cannot be used', async () => {
    list = { revision: 'r1', keys: [{ ...openai, secret_store_id: 'sst_2' }] };
    workers = [];
    const el = await open();
    await click(el, 'Change');
    expect(el.querySelector<HTMLSelectElement>('#key-store')!.value).toBe('');
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await settle();
    expect(text(el)).toContain('Choose a Secret Store.');
    expect(send).not.toHaveBeenCalled();
  });

  it('says why a worker has no key, and which uses a file', async () => {
    list = { revision: 'r1', keys: [openai] };
    workers = [
      worker('mac', { revision: 'r1', keys: [status({ ready: false, problem: 'not found' })] }),
      worker('ci', { revision: 'r1', keys: [status({ source: 'file' })] }),
      worker('old', null),
    ];
    const el = await open();
    expect(text(el)).toContain('Some workers don’t have it.');
    expect(text(el)).toContain('mac couldn’t read it: not found.');
    expect(text(el)).toContain('ci uses a key file on its machine instead.');
    expect(text(el)).toContain('old is too old to read keys from a Secret Store.');
  });
});
