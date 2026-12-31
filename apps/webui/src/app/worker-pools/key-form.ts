import { Component, computed, inject, input, linkedSignal, output, resource } from '@angular/core';
import { form, FormField, readonly, submit } from '@angular/forms/signals';
import { RouterLink } from '@angular/router';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { SecretStoreKind } from '../api/models';
import { PermissionsApi } from '../api/permissions-api';
import { WorkspacesApi } from '../api/workspaces-api';
import { SecretStoresApi } from '../delivery/secret-stores/secret-stores-api';
import { federationAudience } from '../delivery/secret-stores/store-access';
import { RequestStatus } from '../shared/request-status';
import { poolSubject, storeRefusal } from './key-status';
import { modelServices } from './worker-config';
import { KeyLocation, PoolKey, WorkerPoolsApi } from './worker-pools-api';

const other = 'other';

/** What a key's path is in each kind of store. */
const paths: Partial<Record<SecretStoreKind, { hint: string; example: string }>> = {
  aws_secrets_manager: { hint: 'The secret’s name or ARN.', example: 'ivaldi/worker-keys' },
  vault: { hint: 'The secret’s path under the store’s mount.', example: 'ivaldi/worker-keys' },
  doppler: { hint: 'The secret’s name in the store’s config.', example: 'IVALDI_WORKER_KEY' },
  infisical: {
    hint: 'The secret’s name, or folder/NAME, under the store’s folder.',
    example: 'IVALDI_WORKER_KEY',
  },
};

interface KeyFields {
  service: string;
  region: string;
  name: string;
  baseUrl: string;
  header: string;
  storeId: string;
  path: string;
  field: string;
  version: string;
}

/** The form's fields for a key, or for a new one. */
function fieldsOf(key: PoolKey | null): KeyFields {
  const region = key?.base_url?.match(
    /^https:\/\/bedrock-runtime\.([a-z0-9-]+)\.amazonaws\.com$/,
  )?.[1];
  const service =
    region && !key?.header
      ? modelServices.find((m) => m.name === 'bedrock')
      : key
        ? modelServices.find((m) => m.baseUrl === key.base_url && (m.header ?? '') === key.header)
        : modelServices[0];
  return {
    service: service?.name ?? other,
    region: region ?? 'us-east-1',
    name: key?.name ?? service?.name ?? '',
    baseUrl: key?.base_url ?? '',
    header: key?.header ?? '',
    storeId: key?.secret_store_id ?? '',
    path: key?.path ?? '',
    field: key?.field ?? '',
    version: key?.version ?? '',
  };
}

/**
 * Says where one of a pool's keys is kept: a Secret Store its workers can open, and the path
 * there. A model credential also has the name Agents call it by and where its key is sent.
 */
@Component({
  selector: 'app-key-form',
  imports: [
    FormField,
    RouterLink,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  templateUrl: './key-form.html',
})
export class KeyForm {
  private readonly api = inject(WorkerPoolsApi);
  private readonly storesApi = inject(SecretStoresApi);
  private readonly workspaces = inject(WorkspacesApi);
  private readonly permissions = inject(PermissionsApi);

  readonly poolId = input.required<string>();
  readonly purpose = input.required<PoolKey['purpose']>();
  /** What the key is, such as "exe.dev API token". */
  readonly heading = input.required<string>();
  /** The key to change; a new one without it. */
  readonly existing = input<PoolKey | null>(null);
  readonly saved = output();
  readonly cancelled = output();

  protected readonly services = modelServices;
  protected readonly other = other;

  /** The Organisation's Secret Stores, with why workers can't read keys from some of them. */
  protected readonly data = resource({
    loader: async () => {
      const [workspaces, federation] = await Promise.all([
        this.workspaces.list(),
        this.storesApi.federation().catch(() => null),
      ]);
      const stores = await Promise.all(
        workspaces.map(async (workspace) => {
          const [stores, granted] = await Promise.all([
            this.storesApi.list(workspace.id).catch(() => []),
            this.permissions
              .granted(workspace.id, ['secret_store.manage'])
              .catch(() => new Set<string>()),
          ]);
          const canManage = granted.has('secret_store.manage');
          return stores.map((store) => ({
            store,
            label:
              workspaces.length > 1
                ? `${store.display_name} (${workspace.display_name})`
                : store.display_name,
            refusal: storeRefusal(store, canManage, !!federation?.issuer),
          }));
        }),
      );
      return { stores: stores.flat(), issuer: federation?.issuer ?? null };
    },
  });
  protected readonly stores = computed(() =>
    (this.data.hasValue() ? this.data.value().stores : []).sort(
      (a, b) => Number(!!a.refusal) - Number(!!b.refusal),
    ),
  );
  protected readonly usable = computed(() => this.stores().filter((s) => !s.refusal));

  /** What is typed, kept when the page reads the pool's keys again. */
  private readonly model = linkedSignal<PoolKey | null, KeyFields>({
    source: this.existing,
    computation: (key, before) =>
      before && before.source?.id === key?.id ? before.value : fieldsOf(key),
  });
  protected readonly fields = form(this.model, (path) => {
    readonly(path.name, () => !!this.existing());
  });
  protected readonly isOther = computed(() => this.model().service === other);
  protected readonly service = computed(() =>
    modelServices.find((m) => m.name === this.model().service),
  );
  /**
   * The store chosen; the only usable one until the person chooses. A key whose
   * store can no longer be used never moves to another by itself.
   */
  protected readonly store = computed(() => {
    const usable = this.usable();
    const id = this.model().storeId;
    const chosen = id ? usable.find((s) => s.store.id === id) : usable.length === 1 && usable[0];
    return chosen ? chosen.store : null;
  });
  protected readonly path = computed(
    () => paths[this.store()?.kind ?? 'vault'] ?? { hint: '', example: '' },
  );
  /** What a federated store must trust before the workers can read it. */
  protected readonly trust = computed(() => {
    const store = this.store();
    return store?.access.mode === 'federated' && this.data.hasValue()
      ? {
          issuer: this.data.value().issuer,
          audience: federationAudience(store),
          subject: poolSubject(store, this.poolId()),
        }
      : null;
  });

  protected readonly status = new RequestStatus();
  protected readonly invalid = linkedSignal<string, string | null>({
    source: this.poolId,
    computation: () => null,
  });

  protected pickService(event: Event): void {
    const name = (event.target as HTMLSelectElement).value;
    const service = modelServices.find((m) => m.name === name);
    this.model.update((m) => ({
      ...m,
      service: name,
      // A name that was typed stays.
      name:
        this.existing() || !modelServices.some((s) => s.name === m.name)
          ? m.name
          : (service?.name ?? ''),
    }));
  }

  protected pickStore(event: Event): void {
    this.model.update((m) => ({ ...m, storeId: (event.target as HTMLSelectElement).value }));
  }

  private problem(): string | null {
    const m = this.model();
    if (this.purpose() === 'model') {
      if (m.service === 'bedrock' && !/^[a-z]{2}(-[a-z]+)+-[0-9]+$/.test(m.region.trim()))
        return 'Use an AWS region such as us-east-1.';
      if (!m.name.trim()) {
        return 'Name the credential.';
      }
      if (this.isOther() && !m.baseUrl.trim().startsWith('https://')) {
        return 'Give the address of the model service’s API, starting with https://.';
      }
    }
    if (!this.store()) {
      return 'Choose a Secret Store.';
    }
    return m.path.trim() ? null : 'Give the key’s path in the store.';
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      this.invalid.set(this.problem());
      const store = this.store();
      if (this.invalid() || !store) {
        return undefined;
      }
      const m = this.model();
      const location: KeyLocation = {
        secret_store_id: store.id,
        path: m.path.trim(),
        field: m.field.trim() || undefined,
        version: (store.kind !== 'doppler' && m.version.trim()) || undefined,
      };
      if (this.purpose() === 'model') {
        const service = this.service();
        location.base_url =
          m.service === 'bedrock'
            ? `https://bedrock-runtime.${m.region.trim()}.amazonaws.com`
            : (service?.baseUrl ?? m.baseUrl.trim());
        location.header = (service ? service.header : m.header.trim()) || undefined;
      }
      const existing = this.existing();
      const done = await this.status.run(() =>
        existing
          ? this.api.updateKey(this.poolId(), existing.id, location)
          : this.api.createKey(this.poolId(), {
              purpose: this.purpose(),
              name: this.purpose() === 'model' ? m.name.trim() : undefined,
              ...location,
            }),
      );
      if (done) {
        this.saved.emit();
      }
      return undefined;
    });
  }
}
