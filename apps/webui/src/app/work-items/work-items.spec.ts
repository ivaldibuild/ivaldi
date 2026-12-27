import { TestBed } from '@angular/core/testing';
import { provideRouter, withComponentInputBinding } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { ApiClient, ApiError } from '../api/api-client';
import { WorkItemPage } from './work-item-page';
import { WorkItemsPage } from './work-items-page';

const project = { id: 'project', display_name: 'Shop', owner_team_id: 'team' };
const base = '/projects/project/work-items';
const item = {
  id: 'wki_1',
  number: 7,
  title: 'Search',
  description: 'Show results',
  kind: 'feature',
  priority: 'high',
  labels: ['web'],
  status: 'blocked',
  blocked_reason: 'Awaiting copy',
  owner_team_id: 'team',
  assignee_principal_id: 'agent',
  updated_at: '2026-11-18T00:00:00Z',
  archived_at: null,
  acceptance_criteria: [
    { id: 'wac_1', description: 'Show an empty state', met: false, evidence: null, position: 0 },
  ],
};
const page = (items: unknown[]) => ({
  items,
  total_count: items.length,
  has_next: false,
  has_previous: false,
});

describe('Project Work Items', () => {
  let harness: RouterTestingHarness;
  let grants: string[];
  let current: unknown;
  const get = vi.fn(async (path: string) => {
    switch (path.split('?')[0]) {
      case '/me/permissions':
        return { granted: grants };
      case '/teams':
        return page([{ id: 'team', display_name: 'Commerce' }]);
      case '/agents':
        return page([{ id: 'agent', display_name: 'Scout', status: 'active' }]);
      case '/people':
        return page([]);
      case '/projects/project':
        return project;
      case base:
        return page([item]);
      case base + '/7':
        return current;
      case '/work-items/wki_1/sessions':
        return page([]);
      default:
        throw new Error(path);
    }
  });
  const send = vi.fn();
  beforeEach(async () => {
    grants = ['work_item.create', 'work_item.manage'];
    current = item;
    get.mockClear();
    send.mockReset();
    TestBed.configureTestingModule({
      providers: [
        provideRouter(
          [
            { path: 'projects/:projectId/work-items', component: WorkItemsPage },
            { path: 'projects/:projectId/work-items/:number', component: WorkItemPage },
          ],
          withComponentInputBinding(),
        ),
        { provide: ApiClient, useValue: { get, send } },
      ],
    });
    harness = await RouterTestingHarness.create();
  });
  async function open(url: string) {
    await harness.navigateByUrl(url);
    await harness.fixture.whenStable();
    harness.detectChanges();
    return harness.routeNativeElement!;
  }
  function fill(el: HTMLElement, selector: string, value: string) {
    const field = el.querySelector<HTMLInputElement>(selector)!;
    field.value = value;
    field.dispatchEvent(new Event('input'));
    harness.detectChanges();
  }
  it('restores the displayed filters and the API query when returning from a Work Item', async () => {
    const url = base + '?status=blocked&team=team&assignee=agent';
    const list = await open(url);
    const link = list.querySelector<HTMLAnchorElement>('a.work-row')!;
    expect(link.textContent).toContain('Scout');
    expect(link.textContent).toContain('0/1');
    const detail = await open(link.getAttribute('href')!);
    const back = detail.querySelector<HTMLAnchorElement>('nav a:last-of-type')!;
    expect(back.getAttribute('href')).toBe(url);
    const returned = await open(url);
    expect(Array.from(returned.querySelectorAll('select'), (s) => s.value)).toEqual([
      'blocked',
      'team',
      'agent',
    ]);
    const requests = get.mock.calls.filter(([path]) => path.startsWith(base + '?'));
    expect(requests).toHaveLength(2);
    const params = new URL(requests[1][0], 'https://example.org').searchParams;
    expect(Object.fromEntries(params)).toMatchObject({
      status: 'blocked',
      owner_team_id: 'team',
      assignee_principal_id: 'agent',
    });
  });
  it('creates with the Project owner and ordered criteria and preserves the draft on failure', async () => {
    const el = await open(base + '/new');
    fill(el, 'input', '  Search  ');
    fill(el, 'textarea', 'Context');
    const criteria = el.querySelectorAll('textarea')[1];
    criteria.value = 'First\n\nSecond';
    criteria.dispatchEvent(new Event('input'));
    send.mockRejectedValueOnce(new ApiError(422, 'Check the owner'));
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await harness.fixture.whenStable();
    harness.detectChanges();
    expect(send).toHaveBeenCalledWith(
      'POST',
      base,
      expect.objectContaining({
        title: 'Search',
        description: 'Context',
        owner_team_id: 'team',
        acceptance_criteria: ['First', 'Second'],
      }),
    );
    expect(el.textContent).toContain('Check the owner');
    expect(criteria.value).toContain('Second');
  });
  it('only patches changed details, including explicit clears', async () => {
    const el = await open(base + '/7');
    Array.from(el.querySelectorAll('button'))
      .find((b) => b.textContent.includes('Edit Work Item'))!
      .click();
    harness.detectChanges();
    fill(el, 'textarea', '');
    fill(el, 'input[placeholder*="search"]', '');
    send.mockResolvedValueOnce({ ...item, description: '', labels: [] });
    el.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await harness.fixture.whenStable();
    expect(send).toHaveBeenCalledWith('PATCH', '/work-items/wki_1', {
      description: '',
      labels: [],
    });
  });
  it('requires evidence, then shows the confirmed criterion returned by the server', async ({
    onTestFinished,
  }) => {
    // jsdom has the dialog element but lacks the native modal methods.
    for (const method of ['showModal', 'close'] as const) {
      if (typeof HTMLDialogElement.prototype[method] !== 'function') {
        HTMLDialogElement.prototype[method] = vi.fn();
        onTestFinished(() => {
          Reflect.deleteProperty(HTMLDialogElement.prototype, method);
        });
      }
    }
    const el = await open(base + '/7');
    Array.from(el.querySelectorAll('button'))
      .find((b) => b.textContent.includes('Mark met'))!
      .click();
    harness.detectChanges();
    const dialog = el.querySelector('dialog')!;
    expect(dialog.querySelector<HTMLButtonElement>('button[type=submit]')!.disabled).toBe(true);
    fill(dialog, 'textarea', '  Verified in Chromium  ');
    const evidence = {
      kind: 'note',
      reference: 'Verified in Chromium',
      met_by_principal_id: 'agent',
      met_at: item.updated_at,
    };
    send.mockResolvedValueOnce({
      ...item,
      acceptance_criteria: [{ ...item.acceptance_criteria[0], met: true, evidence }],
    });
    dialog.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }));
    await harness.fixture.whenStable();
    harness.detectChanges();
    expect(send).toHaveBeenCalledWith('PUT', '/work-items/wki_1/criteria/wac_1/met', {
      kind: 'note',
      reference: 'Verified in Chromium',
    });
    expect(el.textContent).toContain('1 of 1 met');
    expect(el.textContent).toContain('Verified in Chromium');
  });
  it('confirms a criterion a Session says is met with its evidence, or dismisses it', async () => {
    const proposal = {
      kind: 'check',
      reference: 'All 12 tests pass',
      session_id: 'ses_1',
      proposed_at: item.updated_at,
    };
    const criterion = { ...item.acceptance_criteria[0], proposal };
    current = { ...item, acceptance_criteria: [criterion] };
    send.mockResolvedValue(current);
    const el = await open(base + '/7');
    expect(el.textContent).toContain('All 12 tests pass');
    expect(el.textContent).toContain('0 of 1 met');
    const press = async (label: string) => {
      Array.from(el.querySelectorAll('button'))
        .find((b) => b.textContent.includes(label))!
        .click();
      await harness.fixture.whenStable();
      harness.detectChanges();
    };
    await press('Confirm');
    expect(send).toHaveBeenLastCalledWith('PUT', '/work-items/wki_1/criteria/wac_1/met', {
      kind: 'check',
      reference: 'All 12 tests pass',
    });
    await press('Dismiss');
    expect(send).toHaveBeenLastCalledWith('DELETE', '/work-items/wki_1/criteria/wac_1/met');
  });
  it('keeps the list and criteria readable without creation or management rights', async () => {
    grants = [];
    expect((await open(base)).textContent).not.toContain('New Work Item');
    const detail = await open(base + '/7');
    expect(detail.textContent).toContain('Show an empty state');
    expect(detail.textContent).not.toMatch(
      /Edit Work Item|Change status|Reassign|Mark met|Add criterion/,
    );
  });
});
