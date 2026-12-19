import { ComponentFixture, TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { Artifact, Registry } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { DeliveryApi } from '../delivery-api';
import { ArtifactList } from './artifact-list';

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
const ghcr = registry({});
const charts = registry({
  id: 'reg_charts',
  slug: 'charts',
  display_name: 'Charts',
  kind: 'helm_http',
  url: 'https://charts.example.com/acme',
});

const artifact = (changes: Partial<Artifact>): Artifact => ({
  id: 'art_api',
  organization_id: 'org_1',
  application_id: 'app_1',
  name: 'api',
  artifact_kind: 'container_image',
  artifact_name: 'ghcr.io/acme/api',
  registry_id: 'reg_ghcr',
  required: true,
  source: 'declared',
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
  archived_at: null,
  ...changes,
});

describe('ArtifactList', () => {
  let calls: { method: string; args: unknown[] }[];
  let changed: number;

  async function render(options: {
    artifacts?: Artifact[];
    registries?: Registry[];
    granted?: string[];
  }): Promise<{ fixture: ComponentFixture<ArtifactList>; el: HTMLElement }> {
    calls = [];
    changed = 0;
    const record =
      (method: string) =>
      (...args: unknown[]) => {
        calls.push({ method, args });
        return Promise.resolve(artifact({}));
      };
    TestBed.configureTestingModule({
      imports: [ArtifactList],
      providers: [
        provideRouter([]),
        {
          provide: DeliveryApi,
          useValue: {
            createArtifact: record('create'),
            updateArtifact: record('update'),
            declareArtifact: record('declare'),
            archiveArtifact: record('archive'),
            restoreArtifact: record('restore'),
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
    const fixture = TestBed.createComponent(ArtifactList);
    fixture.componentRef.setInput('applicationId', 'app_1');
    fixture.componentRef.setInput('projectId', 'prj_1');
    fixture.componentRef.setInput('artifacts', options.artifacts ?? []);
    fixture.componentRef.setInput('registries', options.registries ?? [ghcr, charts]);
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

  function type(el: HTMLElement, selector: string, value: string): void {
    const field = el.querySelector<HTMLInputElement | HTMLSelectElement>(selector)!;
    field.value = value;
    field.dispatchEvent(new Event('input'));
    field.dispatchEvent(new Event('change'));
  }

  function chooseKind(el: HTMLElement, kind: string): void {
    el.querySelector<HTMLInputElement>(`input[type="radio"][value="${kind}"]`)!.click();
  }

  async function submit(fixture: ComponentFixture<unknown>, el: HTMLElement): Promise<void> {
    el.querySelector('#artifact-path')!.closest('form')!.dispatchEvent(new Event('submit'));
    await settle(fixture);
  }

  it('adds an image under its OCI registry, named for its repository', async () => {
    const { fixture, el } = await render({ registries: [ghcr, charts] });
    button(el, 'Add artifact')!.click();
    await settle(fixture);

    // GHCR is the only Registry that holds images, so it is chosen.
    expect(el.querySelector<HTMLSelectElement>('#artifact-registry')!.value).toBe('reg_ghcr');
    expect(el.querySelector('#artifact-prefix')?.textContent).toBe('ghcr.io/');
    expect(el.querySelector('label[for="artifact-path"]')?.textContent).toBe('Repository');

    type(el, '#artifact-path', 'acme/payments-api:1.4.0');
    await submit(fixture, el);
    expect(el.textContent).toContain('Leave out the tag or digest');
    expect(calls).toEqual([]);

    // A pasted reference loses the Registry's address.
    type(el, '#artifact-path', 'ghcr.io/acme/payments-api');
    await settle(fixture);
    expect(el.querySelector<HTMLInputElement>('#artifact-name')!.value).toBe('payments-api');
    expect(el.querySelector('#artifact-path-hint')?.textContent).toContain(
      'ghcr.io/acme/payments-api@sha256:',
    );
    expect(el.querySelector('#artifact-name-hint')?.textContent).toContain(
      '--artifact payments-api=sha256:',
    );
    await submit(fixture, el);

    expect(calls).toEqual([
      {
        method: 'create',
        args: [
          'app_1',
          {
            name: 'payments-api',
            artifact_kind: 'container_image',
            artifact_name: 'ghcr.io/acme/payments-api',
            required: true,
            registry_id: 'reg_ghcr',
          },
        ],
      },
    ]);
    expect(changed).toBe(1);
    expect(el.querySelector('#artifact-path')).toBeNull();
  });

  it('adds a chart to a chart repository by its name alone', async () => {
    const { fixture, el } = await render({ registries: [ghcr, charts] });
    button(el, 'Add artifact')!.click();
    await settle(fixture);
    chooseKind(el, 'helm_chart');
    await settle(fixture);

    // An OCI registry holds charts too, so GHCR stays chosen; the chart repository is offered.
    const options = [...el.querySelectorAll<HTMLOptionElement>('#artifact-registry option')];
    expect(options.map((o) => o.value)).toEqual(['', 'reg_ghcr', 'reg_charts']);
    expect(el.querySelector<HTMLSelectElement>('#artifact-registry')!.value).toBe('reg_ghcr');

    type(el, '#artifact-registry', 'reg_charts');
    await settle(fixture);
    expect(el.querySelector('#artifact-prefix')?.textContent).toBe('charts.example.com/acme/');
    expect(el.querySelector('label[for="artifact-path"]')?.textContent).toBe('Chart');
    type(el, '#artifact-path', 'acme/worker');
    type(el, '#artifact-name', 'worker-chart');
    await submit(fixture, el);
    expect(el.textContent).toContain('without slashes');
    expect(calls).toEqual([]);

    type(el, '#artifact-path', 'worker');
    await settle(fixture);
    expect(el.querySelector('#artifact-path-hint')?.textContent).toContain(
      'https://charts.example.com/acme/index.yaml',
    );
    await submit(fixture, el);

    expect(calls[0].args[1]).toEqual({
      name: 'worker-chart',
      artifact_kind: 'helm_chart',
      artifact_name: 'charts.example.com/acme/worker',
      required: true,
      registry_id: 'reg_charts',
    });
  });

  it('asks which Registry when several could hold it', async () => {
    const quay = registry({ id: 'reg_quay', display_name: 'Quay', url: 'https://quay.io' });
    const { fixture, el } = await render({ registries: [ghcr, quay] });
    button(el, 'Add artifact')!.click();
    await settle(fixture);
    expect(el.querySelector<HTMLSelectElement>('#artifact-registry')!.value).toBe('');
    expect(el.querySelector('#artifact-prefix')).toBeNull();

    type(el, '#artifact-path', 'acme/api');
    await submit(fixture, el);
    expect(el.textContent).toContain('Choose the Registry its Builds are published to.');
    expect(calls).toEqual([]);

    type(el, '#artifact-registry', 'reg_quay');
    await submit(fixture, el);
    expect(calls[0].args[1]).toMatchObject({
      artifact_name: 'quay.io/acme/api',
      registry_id: 'reg_quay',
    });
  });

  it('leaves a chart repository behind when the kind changes', async () => {
    const { fixture, el } = await render({ registries: [charts] });
    button(el, 'Add artifact')!.click();
    await settle(fixture);
    expect(el.textContent).toContain('No Registry in this Workspace can hold a container image.');
    expect(el.querySelector('a[href="/registries"]')).not.toBeNull();

    chooseKind(el, 'helm_chart');
    await settle(fixture);
    expect(el.querySelector<HTMLSelectElement>('#artifact-registry')!.value).toBe('reg_charts');

    chooseKind(el, 'binary');
    await settle(fixture);
    expect(el.querySelector('#artifact-registry')).toBeNull();
    expect(el.textContent).toContain('No Registry in this Workspace can hold a binary.');
  });

  it('changes only what was changed, moving a chart with its new name', async () => {
    const mirror = registry({
      id: 'reg_mirror',
      display_name: 'Mirror',
      kind: 'helm_http',
      url: 'https://mirror.example.com',
    });
    const chart = artifact({
      id: 'art_chart',
      name: 'chart',
      artifact_kind: 'helm_chart',
      artifact_name: 'charts.example.com/acme/payments',
      registry_id: 'reg_charts',
    });
    const { fixture, el } = await render({ artifacts: [chart], registries: [charts, mirror] });
    button(el, 'Change chart')!.click();
    await settle(fixture);

    expect(el.textContent).not.toContain('Container image');
    expect(el.querySelector<HTMLInputElement>('#artifact-path')!.value).toBe('payments');
    type(el, '#artifact-registry', 'reg_mirror');
    await settle(fixture);
    await submit(fixture, el);

    expect(calls).toEqual([
      {
        method: 'update',
        args: [
          'art_chart',
          { artifact_name: 'mirror.example.com/payments', registry_id: 'reg_mirror' },
        ],
      },
    ]);
  });

  it('puts an artifact without a Registry into the one its name is in, unless asked not to', async () => {
    const loose = artifact({ registry_id: null });
    const { fixture, el } = await render({ artifacts: [loose], registries: [ghcr] });
    expect(el.textContent).toContain('not in a Registry');
    button(el, 'Change api')!.click();
    await settle(fixture);

    expect(el.querySelector<HTMLSelectElement>('#artifact-registry')!.value).toBe('reg_ghcr');
    expect(el.querySelector('#artifact-registry-hint')?.textContent).toContain(
      'saving puts it in GHCR',
    );
    type(el, '#artifact-registry', '');
    await settle(fixture);
    expect(el.querySelector('#artifact-prefix')).toBeNull();
    expect(el.querySelector<HTMLInputElement>('#artifact-path')!.value).toBe('acme/api');
    type(el, '#artifact-path', 'ghcr.io/acme/api');
    el.querySelector<HTMLInputElement>('input[type="checkbox"]')!.click();
    await settle(fixture);
    await submit(fixture, el);

    expect(calls).toEqual([{ method: 'update', args: ['art_api', { required: false }] }]);
  });

  it('confirms, archives, and restores artifacts', async () => {
    const { fixture, el } = await render({
      artifacts: [
        artifact({ id: 'art_side', name: 'sidecar', source: 'observed', registry_id: null }),
        artifact({ id: 'art_old', name: 'old', archived_at: '2026-12-10T10:00:00Z' }),
      ],
    });
    expect(el.textContent).not.toContain('old');

    button(el, 'Confirm sidecar')!.click();
    await settle(fixture);
    button(el, 'Archive sidecar')!.click();
    await settle(fixture);

    const toggle = [...el.querySelectorAll('label')].find((l) =>
      l.textContent?.includes('Show archived (1)'),
    )!;
    toggle.querySelector('input')!.click();
    await settle(fixture);
    button(el, 'Restore old')!.click();
    await settle(fixture);

    expect(calls.map((c) => [c.method, c.args[0]])).toEqual([
      ['declare', 'art_side'],
      ['archive', 'art_side'],
      ['restore', 'art_old'],
    ]);
    expect(changed).toBe(3);
  });

  it('offers no changes without application.manage', async () => {
    const { el } = await render({ artifacts: [artifact({})], granted: [] });
    expect(el.textContent).toContain('ghcr.io/acme/api');
    expect(button(el, 'Add artifact')).toBeUndefined();
    expect(button(el, 'Change api')).toBeUndefined();
  });
});
