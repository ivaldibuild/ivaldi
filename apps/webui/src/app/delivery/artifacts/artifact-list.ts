import {
  Component,
  computed,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import { NgIcon, provideIcons } from '@ng-icons/core';
import {
  lucideArchive,
  lucideBinary,
  lucideContainer,
  lucidePlus,
  lucideShipWheel,
} from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { Artifact, Registry } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { artifactKinds } from './artifact-kinds';
import { ArtifactForm } from './artifact-form';

/**
 * An Application's artifacts: what each Release is made of, one Build per artifact. Someone who
 * may manage the Application adds them, changes them, confirms ones the runtime agent observed,
 * and archives and restores them.
 */
@Component({
  selector: 'app-artifact-list',
  imports: [NgIcon, ArtifactForm, HlmAlertImports, HlmBadgeImports, HlmButtonImports],
  providers: [
    provideIcons({ lucideArchive, lucideBinary, lucideContainer, lucidePlus, lucideShipWheel }),
  ],
  templateUrl: './artifact-list.html',
})
export class ArtifactList {
  private readonly api = inject(DeliveryApi);
  private readonly permissionsApi = inject(PermissionsApi);

  readonly applicationId = input.required<string>();
  /** The Application's Project, where `application.manage` is granted. */
  readonly projectId = input.required<string>();
  /** Its artifacts, archived ones too. */
  readonly artifacts = input.required<Artifact[]>();
  /** The Workspace's Registries, archived ones too, so every artifact names its own. */
  readonly registries = input.required<Registry[]>();
  /** An archived Application's artifacts can't be changed. */
  readonly archived = input(false);

  /** Asks the page to load the artifacts again after one changed. */
  readonly changed = output<void>();

  private readonly canManage = signal(false);
  protected readonly editable = computed(() => this.canManage() && !this.archived());

  /** 'new' while adding, an artifact's ID while changing it, or null. */
  protected readonly editing = signal<string | null>(null);
  protected readonly showArchived = signal(false);
  protected readonly actionStatus = new RequestStatus();

  protected readonly archivedCount = computed(
    () => this.artifacts().filter((a) => !!a.archived_at).length,
  );

  protected readonly rows = computed(() =>
    this.artifacts()
      .filter((a) => this.showArchived() || !a.archived_at)
      .map((artifact) => {
        const kind = artifactKinds.find((k) => k.value === artifact.artifact_kind);
        const registry = artifact.registry_id
          ? this.registries().find((r) => r.id === artifact.registry_id)
          : undefined;
        return {
          artifact,
          kind: kind?.label ?? artifact.artifact_kind,
          icon: kind?.icon ?? 'lucideContainer',
          registry: artifact.registry_id ? (registry?.display_name ?? artifact.registry_id) : null,
          archived: !!artifact.archived_at,
          observed: artifact.source === 'observed',
        };
      }),
  );

  constructor() {
    effect(() => {
      const projectId = this.projectId();
      untracked(() => void this.loadPermission(projectId));
    });
  }

  private async loadPermission(projectId: string): Promise<void> {
    this.canManage.set(false);
    try {
      const granted = await this.permissionsApi.granted(projectId, ['application.manage']);
      this.canManage.set(granted.has('application.manage'));
    } catch {
      // Without an answer, nothing is offered; reading still works.
    }
  }

  protected edit(id: string | null): void {
    this.actionStatus.error.set(null);
    this.editing.set(id);
  }

  protected saved(): void {
    this.editing.set(null);
    this.changed.emit();
  }

  protected async declare(artifact: Artifact): Promise<void> {
    await this.act(() => this.api.declareArtifact(artifact.id));
  }

  protected async archive(artifact: Artifact): Promise<void> {
    await this.act(() => this.api.archiveArtifact(artifact.id));
  }

  protected async restore(artifact: Artifact): Promise<void> {
    await this.act(() => this.api.restoreArtifact(artifact.id));
  }

  private async act(work: () => Promise<unknown>): Promise<void> {
    if (await this.actionStatus.run(work)) {
      this.changed.emit();
    }
  }
}
