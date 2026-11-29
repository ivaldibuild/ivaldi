import { signal } from '@angular/core';
import { ComponentFixture, TestBed } from '@angular/core/testing';
import { ApprovalRule } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { DeliveryApi } from '../delivery-api';
import { WorkspaceContext } from '../workspace-context';
import { ApprovalRuleFields, ApprovalRulesApi } from './approval-rules-api';
import { ApprovalRulesPage } from './approval-rules-page';

const production = 'env_01JZ0000000000000000000001';
const rule = (changes: Partial<ApprovalRule>): ApprovalRule => ({
  id: 'arl_1',
  organization_id: 'org_1',
  workspace_id: '',
  level: 'organization',
  action: 'deployment.create',
  environment_tiers: ['production'],
  environment_ids: [],
  reason: 'Production changes need a second person',
  exempt_rollbacks: false,
  created_by_principal_id: 'prn_ada',
  created_at: '2026-11-29T10:00:00Z',
  updated_at: '2026-11-29T10:00:00Z',
  archived_at: null,
  archived_by_principal_id: null,
  ...changes,
});

describe('ApprovalRulesPage', () => {
  let created: { workspaceId: string | null; fields: ApprovalRuleFields }[];
  let updated: { id: string; fields: ApprovalRuleFields }[];
  let archived: string[];

  /** Renders the page for someone holding policy.manage on the given resources. */
  async function render(
    manages: string[],
  ): Promise<{ fixture: ComponentFixture<ApprovalRulesPage>; el: HTMLElement }> {
    created = [];
    updated = [];
    archived = [];
    TestBed.configureTestingModule({
      imports: [ApprovalRulesPage],
      providers: [
        {
          provide: ApprovalRulesApi,
          useValue: {
            list: () =>
              Promise.resolve([
                rule({ exempt_rollbacks: true }),
                rule({
                  id: 'arl_2',
                  level: 'workspace',
                  workspace_id: 'wsp_1',
                  environment_tiers: [],
                  environment_ids: [production],
                  reason: '',
                }),
              ]),
            create: (workspaceId: string | null, fields: ApprovalRuleFields) => {
              created.push({ workspaceId, fields });
              return Promise.resolve(rule({}));
            },
            update: (id: string, fields: ApprovalRuleFields) => {
              updated.push({ id, fields });
              return Promise.resolve(rule({ id }));
            },
            archive: (id: string) => {
              archived.push(id);
              return Promise.resolve(rule({ id }));
            },
          },
        },
        {
          provide: DeliveryApi,
          useValue: {
            environments: () =>
              Promise.resolve([
                { id: production, display_name: 'Production EU', tier: 'production' },
              ]),
          },
        },
        {
          provide: PermissionsApi,
          useValue: {
            granted: (resourceId: string) =>
              Promise.resolve(new Set(manages.includes(resourceId) ? ['policy.manage'] : [])),
          },
        },
        {
          provide: WorkspaceContext,
          useValue: {
            current: signal({ id: 'wsp_1', organization_id: 'org_1', display_name: 'Platform' }),
          },
        },
      ],
    });
    const fixture = TestBed.createComponent(ApprovalRulesPage);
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

  function button(el: HTMLElement, label: string): HTMLButtonElement | undefined {
    return [...el.querySelectorAll('button')].find(
      (b) => b.getAttribute('aria-label') === label || b.textContent?.trim() === label,
    );
  }

  it("lists the Organisation's rules and the Workspace's, saying what each matches", async () => {
    const { el } = await render([]);
    const organization = el.querySelector('section[aria-labelledby="organization-rules"]')!;
    const workspace = el.querySelector('section[aria-labelledby="workspace-rules"]')!;
    expect(organization.textContent).toContain('Production Environments');
    expect(organization.textContent).toContain('Production changes need a second person');
    expect(workspace.textContent).toContain('Production EU');
    expect(workspace.textContent).toContain('approvers are told what matched');
    expect(organization.textContent).toContain('Rollbacks skip approval');
    expect(workspace.textContent).not.toContain('Rollbacks skip approval');
    expect(button(el, 'Add rule')).toBeUndefined();
    expect(el.querySelectorAll('button').length).toBe(0);
  });

  it("lets a Workspace admin change the Workspace's rules but not the Organisation's", async () => {
    const { fixture, el } = await render(['wsp_1']);
    expect(button(el, 'Archive the rule on Production Environments')).toBeUndefined();

    button(el, 'Archive the rule on Production EU')!.click();
    fixture.detectChanges();
    button(el, 'Archive rule')!.click();
    await settle(fixture);
    expect(archived).toEqual(['arl_2']);
  });

  it('adds a rule for the Workspace, or for the whole Organisation', async () => {
    const { fixture, el } = await render(['wsp_1', 'org_1']);
    button(el, 'Add rule')!.click();
    fixture.detectChanges();
    const form = el.querySelector<HTMLFormElement>('form[aria-label="Add an approval rule"]')!;
    const reason = form.querySelector<HTMLInputElement>('#new-rule-reason')!;
    reason.value = '  Production changes need a second person ';
    reason.dispatchEvent(new Event('input'));
    form.dispatchEvent(new Event('submit'));
    await settle(fixture);
    expect(created).toEqual([
      {
        workspaceId: 'wsp_1',
        fields: {
          environment_tiers: ['production'],
          environment_ids: [],
          reason: 'Production changes need a second person',
          exempt_rollbacks: false,
        },
      },
    ]);

    button(el, 'Add rule')!.click();
    fixture.detectChanges();
    const again = el.querySelector<HTMLFormElement>('form[aria-label="Add an approval rule"]')!;
    const level = again.querySelector<HTMLSelectElement>('#new-rule-level')!;
    level.value = 'organization';
    level.dispatchEvent(new Event('change'));
    const productionTier = [...again.querySelectorAll('label')]
      .find((l) => l.textContent?.trim() === 'Production')!
      .querySelector('input')!;
    productionTier.click();
    again.dispatchEvent(new Event('submit'));
    fixture.detectChanges();
    expect(again.textContent).toContain('Choose at least one tier or Environment.');
    expect(created.length).toBe(1);

    const environment = [...again.querySelectorAll('label')]
      .find((l) => l.textContent?.trim() === 'Production EU')!
      .querySelector('input')!;
    environment.click();
    again.dispatchEvent(new Event('submit'));
    await settle(fixture);
    expect(created[1]).toEqual({
      workspaceId: null,
      fields: {
        environment_tiers: [],
        environment_ids: [production],
        reason: '',
        exempt_rollbacks: false,
      },
    });
  });

  it("changes a rule's tiers and Environments", async () => {
    const { fixture, el } = await render(['wsp_1']);
    button(el, 'Change the rule on Production EU')!.click();
    fixture.detectChanges();
    const form = el.querySelector<HTMLFormElement>('form[aria-label="Change approval rule"]')!;
    expect(form.querySelector('#arl_2-level')).toBeNull();
    [...form.querySelectorAll('label')]
      .find((l) => l.textContent?.trim() === 'Staging')!
      .querySelector('input')!
      .click();
    [...form.querySelectorAll('label')]
      .find((l) => l.textContent?.includes('Let rollbacks to the previous Release'))!
      .querySelector('input')!
      .click();
    form.dispatchEvent(new Event('submit'));
    await settle(fixture);
    expect(updated).toEqual([
      {
        id: 'arl_2',
        fields: {
          environment_tiers: ['staging'],
          environment_ids: [production],
          reason: '',
          exempt_rollbacks: true,
        },
      },
    ]);
  });
});
