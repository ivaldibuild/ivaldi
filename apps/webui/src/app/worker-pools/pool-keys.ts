import { Component, computed, inject, input, linkedSignal, output, signal } from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideCircleAlert, lucideCircleCheck, lucidePlus } from '@ng-icons/lucide';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ConfirmDialog } from '../shared/confirm-dialog';
import { KeyForm } from './key-form';
import { keyStatus } from './key-status';
import { providers } from './worker-config';
import { PoolKey, PoolKeyList, Worker, WorkerPool, WorkerPoolsApi } from './worker-pools-api';

/**
 * A pool's keys: where the sandbox provider's key and each model credential are kept, and whether
 * the workers could read them. Ivaldi holds only where a key is, never the key.
 */
@Component({
  selector: 'app-pool-keys',
  imports: [ConfirmDialog, KeyForm, NgIcon, NgTemplateOutlet, HlmButtonImports, HlmSpinnerImports],
  providers: [provideIcons({ lucideCircleAlert, lucideCircleCheck, lucidePlus })],
  templateUrl: './pool-keys.html',
})
export class PoolKeys {
  private readonly api = inject(WorkerPoolsApi);

  readonly pool = input.required<WorkerPool>();
  readonly keys = input.required<PoolKeyList>();
  readonly workers = input.required<Worker[]>();
  readonly canManage = input(false);
  readonly changed = output();

  /** What the provider calls its key. */
  protected readonly sandboxKeyName = computed(
    () =>
      providers.find((p) => p.value === this.pool().sandbox_provider)?.key ??
      'Sandbox provider key',
  );
  private readonly rows = computed(() =>
    this.keys().keys.map((key) => ({
      key,
      label: key.purpose === 'model' ? key.name : this.sandboxKeyName(),
      status: keyStatus(key, this.keys(), this.workers()),
    })),
  );
  protected readonly sandboxRows = computed(() =>
    this.rows().filter((r) => r.key.purpose === 'sandbox_provider'),
  );
  protected readonly modelRows = computed(() =>
    this.rows().filter((r) => r.key.purpose === 'model'),
  );

  /** What the form is open for: a new key of a purpose, or the ID of the one being changed. */
  protected readonly editing = linkedSignal<string, string | null>({
    source: () => this.pool().id,
    computation: () => null,
  });
  protected readonly removing = signal<{ key: PoolKey; label: string } | null>(null);
  protected readonly remove = async () => {
    const removing = this.removing();
    if (removing) {
      await this.api.removeKey(this.pool().id, removing.key.id);
      this.changed.emit();
    }
  };

  protected saved(): void {
    this.editing.set(null);
    this.changed.emit();
  }
}
