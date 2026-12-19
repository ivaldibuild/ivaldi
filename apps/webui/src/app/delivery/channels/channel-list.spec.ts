import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Artifact, Channel, Environment, Lifecycle } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { DeliveryApi } from '../delivery-api';
import { ChannelList } from './channel-list';

const lifecycle = (id: string, name: string, phases: string[]): Lifecycle =>
  ({
    id,
    display_name: name,
    phases: phases.map((phase, position) => ({
      id: `phs_${phase}`,
      name: phase,
      position,
      environment_ids: [],
      optional: false,
      min_environments: null,
    })),
  }) as unknown as Lifecycle;
const standard = lifecycle('lc_std', 'Standard', ['Staging', 'Production']);
const fast = lifecycle('lc_fast', 'Fast lane', ['Production']);

const channel = (changes: Partial<Channel>): Channel => ({
  id: 'chn_main',
  organization_id: 'org_1',
  application_id: 'app_1',
  lifecycle_id: 'lc_std',
  slug: 'mainline',
  display_name: 'Mainline',
  description: null,
  is_default: true,
  rules: [],
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
  archived_at: null,
  ...changes,
});
const mainline = channel({});
const hotfix = channel({
  id: 'chn_hotfix',
  slug: 'hotfix',
  display_name: 'Hotfix',
  lifecycle_id: 'lc_fast',
  is_default: false,
  rules: [
    {
      id: 'chr_refs',
      kind: 'git_ref',
      artifact_id: null,
      config: { patterns: ['refs/heads/hotfix/**'] },
      created_at: '2026-12-01T10:00:00Z',
      updated_at: '2026-12-01T10:00:00Z',
    },
  ],
});

const api = { id: 'art_api', name: 'api', archived_at: null } as Artifact;

describe('ChannelList', () => {
  let calls: { method: string; args: unknown[] }[];
  let changed: number;

  async function render(options: {
    channels?: Channel[];
    granted?: string[];
  }): Promise<{ fixture: ComponentFixture<ChannelList>; el: HTMLElement }> {
    calls = [];
    changed = 0;
    const record =
      (method: string) =>
      (...args: unknown[]) => {
        calls.push({ method, args });
        return Promise.resolve(mainline);
      };
    TestBed.configureTestingModule({
      imports: [ChannelList],
      providers: [
        provideRouter([]),
        {
          provide: DeliveryApi,
          useValue: {
            createChannel: record('create'),
            updateChannel: record('update'),
            setChannelLifecycle: record('lifecycle'),
            makeDefaultChannel: record('default'),
            archiveChannel: record('archive'),
            restoreChannel: record('restore'),
            addChannelRule: record('addRule'),
            updateChannelRule: record('updateRule'),
            removeChannelRule: record('removeRule'),
          },
        },
        {
          provide: PermissionsApi,
          useValue: {
            granted: () => Promise.resolve(new Set(options.granted ?? ['application.manage'])),
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(ChannelList);
    fixture.componentRef.setInput('applicationId', 'app_1');
    fixture.componentRef.setInput('projectId', 'prj_1');
    fixture.componentRef.setInput('channels', options.channels ?? [mainline, hotfix]);
    fixture.componentRef.setInput('lifecycles', [standard, fast]);
    fixture.componentRef.setInput('environments', [] as Environment[]);
    fixture.componentRef.setInput('artifacts', [api]);
    fixture.componentInstance.changed.subscribe(() => changed++);
    await settle(fixture);
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  async function settle(fixture: ComponentFixture<unknown>): Promise<void> {
    for (let i = 0; i < 4; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      fixture.detectChanges();
    }
  }

  function button(el: HTMLElement, text: string): HTMLButtonElement | undefined {
    return [...el.querySelectorAll('button')].find(
      (b) => b.textContent?.trim() === text || b.getAttribute('aria-label') === text,
    );
  }

  /** The field whose generated ID ends with `suffix`, such as `-range`. */
  function field<T extends HTMLElement = HTMLInputElement>(el: HTMLElement, suffix: string): T {
    return el.querySelector<T>(`[id$="${suffix}"]`)!;
  }

  function type(el: HTMLElement, suffix: string, value: string): void {
    const input = field<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>(el, suffix);
    input.value = value;
    input.dispatchEvent(new Event('input'));
    input.dispatchEvent(new Event('change'));
  }

  function choose(el: HTMLElement, value: string): void {
    el.querySelector<HTMLInputElement>(
      `app-rule-form input[type="radio"][value="${value}"]`,
    )!.click();
  }

  async function submitForm(fixture: ComponentFixture<unknown>, form: Element): Promise<void> {
    form.dispatchEvent(new Event('submit'));
    await settle(fixture);
  }

  it('shows each Channel’s Lifecycle and rules, and warns that rules overlap', async () => {
    const { el } = await render({});
    const items = [...el.querySelectorAll(':scope > section > ul > li')];
    expect(
      items.map((li) => li.querySelector('h3')?.textContent?.replace(/\s+/g, ' ').trim()),
    ).toEqual(['Mainline Default', 'Hotfix']);
    expect(items[0].textContent).toContain('Admits every Release');
    expect(items[1].textContent).toContain('Follows Fast lane');
    expect(items[1].textContent).toContain('Every Build is built from refs/heads/hotfix/**');
    expect(el.querySelector('[role="note"]')?.textContent).toContain(
      'Mainline has no rules, so it admits every Release.',
    );
  });

  it('adds a Channel with a version rule, tried before it is kept', async () => {
    const { fixture, el } = await render({});
    button(el, 'Add Channel')!.click();
    await settle(fixture);
    // A new Channel starts on the default Channel's Lifecycle.
    expect(field<HTMLSelectElement>(el, '-lifecycle').value).toBe('lc_std');
    expect(el.textContent).toContain('Its Releases are deployed through Staging → Production.');

    type(el, '-name', 'Betas');
    await settle(fixture);
    expect(field(el, '-slug').placeholder).toBe('betas');
    button(el, 'Add rule')!.click();
    await settle(fixture);

    const ruleForm = el.querySelector('app-rule-form form')!;
    type(el, '-range', '[3.0,2.0)');
    await submitForm(fixture, ruleForm);
    expect(el.textContent).toContain('[3.0,2.0) contains no versions.');

    type(el, '-range', '[2.0,3.0)');
    type(el, '-pre-release', 'custom');
    await settle(fixture);
    type(el, '-pre-release-pattern', '^beta');
    type(el, '-sample', '2.1.0');
    await settle(fixture);
    expect(el.textContent).toContain('Admits versions 2.0 or higher and below 3.0.');
    expect(field(el, '-trial').textContent).toContain(
      'Doesn’t join: It has no pre-release tag matching ^beta.',
    );
    type(el, '-sample', '2.1.0-beta.2');
    await settle(fixture);
    expect(field(el, '-trial').textContent).toContain('Joins: 2.1.0-beta.2 is in the range.');

    await submitForm(fixture, el.querySelector('app-rule-form form')!);
    expect(el.querySelector('app-rule-form')).toBeNull();
    expect(el.textContent).toContain(
      'The version is 2.0 or higher and below 3.0, with a pre-release tag matching ^beta',
    );
    expect(calls).toEqual([]);

    await submitForm(fixture, el.querySelector('app-channel-form form')!);
    expect(calls).toEqual([
      {
        method: 'create',
        args: [
          'app_1',
          {
            display_name: 'Betas',
            lifecycle_id: 'lc_std',
            rules: [{ kind: 'version', config: { range: '[2.0,3.0)', pre_release: '^beta' } }],
          },
        ],
      },
    ]);
    expect(changed).toBe(1);
  });

  it('changes a Channel’s name and Lifecycle, one call each', async () => {
    const { fixture, el } = await render({});
    button(el, 'Change Hotfix')!.click();
    await settle(fixture);
    type(el, '-name', 'Hotfixes');
    type(el, '-lifecycle', 'lc_std');
    await submitForm(fixture, el.querySelector('app-channel-form form')!);
    expect(calls).toEqual([
      { method: 'update', args: ['chn_hotfix', { display_name: 'Hotfixes' }] },
      { method: 'lifecycle', args: ['chn_hotfix', 'lc_std'] },
    ]);
    expect(changed).toBe(1);
  });

  it('adds, changes, and removes an existing Channel’s rules', async () => {
    const { fixture, el } = await render({});
    button(el, 'Add a rule to Hotfix')!.click();
    await settle(fixture);
    choose(el, 'git_ref');
    await settle(fixture);
    type(el, '-subject', 'art_api');
    type(el, '-refs', 'main');
    await submitForm(fixture, el.querySelector('app-rule-form form')!);
    expect(el.textContent).toContain('Write main as a full ref');
    type(el, '-refs', 'refs/heads/main\nrefs/tags/v*');
    await submitForm(fixture, el.querySelector('app-rule-form form')!);
    expect(calls).toEqual([
      {
        method: 'addRule',
        args: [
          'chn_hotfix',
          {
            kind: 'git_ref',
            artifact_id: 'art_api',
            config: { patterns: ['refs/heads/main', 'refs/tags/v*'] },
          },
        ],
      },
    ]);

    calls = [];
    button(el, 'Change rule: Every Build is built from refs/heads/hotfix/**')!.click();
    await settle(fixture);
    expect(field<HTMLTextAreaElement>(el, '-refs').value).toBe('refs/heads/hotfix/**');
    type(el, '-refs', 'refs/heads/hotfix/**\nrefs/heads/patch/**');
    await submitForm(fixture, el.querySelector('app-rule-form form')!);
    expect(calls).toEqual([
      {
        method: 'updateRule',
        args: [
          'chn_hotfix',
          'chr_refs',
          {
            kind: 'git_ref',
            config: { patterns: ['refs/heads/hotfix/**', 'refs/heads/patch/**'] },
          },
        ],
      },
    ]);

    calls = [];
    button(el, 'Remove rule: Every Build is built from refs/heads/hotfix/**')!.click();
    await settle(fixture);
    expect(calls).toEqual([{ method: 'removeRule', args: ['chn_hotfix', 'chr_refs'] }]);
    expect(changed).toBe(3);
  });

  it('moves the default, archives, and restores, never archiving the default', async () => {
    const archived = channel({
      id: 'chn_old',
      display_name: 'Old',
      is_default: false,
      archived_at: '2026-12-02T10:00:00Z',
    });
    const { fixture, el } = await render({ channels: [mainline, hotfix, archived] });
    expect(button(el, 'Archive Mainline')).toBeUndefined();
    expect(button(el, 'Make Mainline the default')).toBeUndefined();
    expect(el.textContent).not.toContain('Old');

    button(el, 'Make Hotfix the default')!.click();
    await settle(fixture);
    button(el, 'Archive Hotfix')!.click();
    await settle(fixture);
    el.querySelector<HTMLInputElement>('label input[type="checkbox"]')!.click();
    await settle(fixture);
    button(el, 'Restore Old')!.click();
    await settle(fixture);
    expect(calls).toEqual([
      { method: 'default', args: ['chn_hotfix'] },
      { method: 'archive', args: ['chn_hotfix'] },
      { method: 'restore', args: ['chn_old'] },
    ]);
  });

  it('offers no changes without application.manage', async () => {
    const { el } = await render({ granted: [] });
    expect(el.textContent).toContain('Hotfix');
    expect(el.querySelectorAll('button')).toHaveLength(0);
  });
});
