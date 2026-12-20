import { Component, computed, inject, input, resource, signal } from '@angular/core';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../../api/api-client';
import { Placement } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { PageHeader } from '../page-header';
import { DeploymentList } from '../deployments/deployment-list';
import { ReleaseList } from '../releases/release-list';
import { VariableList } from '../variables/variable-list';
import { RegistriesApi } from '../registries/registries-api';
import { ArtifactList } from '../artifacts/artifact-list';
import { ChannelList } from '../channels/channel-list';
import { artifactKindLabel } from '../artifacts/artifact-kinds';

/**
 * One Application: its Channels and the Lifecycles they follow, its Releases, the artifacts it's
 * made of, and the Targets it's placed on.
 */
@Component({
  selector: 'app-application-page',
  imports: [
    NgIcon,
    RouterLink,
    PageHeader,
    ReleaseList,
    DeploymentList,
    VariableList,
    ArtifactList,
    ChannelList,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucidePlus })],
  templateUrl: './application-page.html',
})
export class ApplicationPage {
  private readonly api = inject(DeliveryApi);
  private readonly registriesApi = inject(RegistriesApi);

  /** The `:id` route parameter. */
  readonly id = input.required<string>();

  protected readonly details = resource({
    params: () => this.id(),
    loader: async ({ params: id }) => {
      const application = await this.api.application(id);
      const ws = application.workspace_id;
      const [
        projects,
        teams,
        channels,
        artifacts,
        placements,
        lifecycles,
        environments,
        registries,
      ] = await Promise.all([
        this.api.projects(ws),
        this.api.teams(),
        this.api.channels(id, true),
        this.api.artifacts(id, true),
        this.api.placements(id),
        this.api.lifecycles(ws),
        this.api.environments(ws),
        // Archived ones too, so an artifact still names the Registry it is kept in. Only the
        // artifact list depends on them.
        this.registriesApi.list(ws, true).catch(() => []),
      ]);
      const targets = await this.api.targetsOf(environments);
      return {
        application,
        projects,
        teams,
        channels,
        artifacts,
        placements,
        lifecycles,
        environments,
        targets,
        registries,
      };
    },
  });

  protected readonly application = computed(() => this.details.value()?.application ?? null);
  protected readonly project = computed(() => {
    const d = this.details.value();
    return d?.projects.find((p) => p.id === d.application.project_id)?.display_name ?? '';
  });
  protected readonly team = computed(() => {
    const d = this.details.value();
    return d?.teams.find((t) => t.id === d.application.owner_team_id)?.display_name ?? '';
  });

  /** The active Channels, which Variable values can be scoped to; the list shows archived ones too. */
  protected readonly activeChannels = computed(() =>
    (this.details.value()?.channels ?? []).filter((c) => !c.archived_at),
  );

  /** The active artifacts, which Releases and placements use; the list shows archived ones too. */
  protected readonly artifacts = computed(() =>
    (this.details.value()?.artifacts ?? []).filter((a) => !a.archived_at),
  );

  protected readonly placements = computed(() => {
    const d = this.details.value();
    if (!d) {
      return [];
    }
    return d.placements.map((placement) => {
      const target = d.targets.find((t) => t.id === placement.target_id);
      return {
        placement,
        target: target?.display_name ?? placement.target_id,
        environment:
          d.environments.find((e) => e.id === target?.environment_id)?.display_name ?? '',
        locator: target ? `${target.locator['cluster']} / ${target.locator['namespace']}` : '',
        namespace: target?.locator['namespace'] ?? '',
        applies: placement.apply_config?.definition_artifact
          ? `Applies ${placement.apply_config.definition_artifact} as ${placement.apply_config.release_name}`
          : 'Tracked only',
      };
    });
  });

  /** Targets the Application isn't placed on yet, labelled with their Environment. */
  protected readonly unplacedTargets = computed(() => {
    const d = this.details.value();
    if (!d) {
      return [];
    }
    const placed = new Set(d.placements.map((p) => p.target_id));
    return d.targets
      .filter((t) => !placed.has(t.id))
      .map((t) => ({
        id: t.id,
        label: `${t.display_name} · ${d.environments.find((e) => e.id === t.environment_id)?.display_name ?? ''}`,
      }));
  });

  protected readonly failure = computed(() => {
    const error = this.details.error();
    return error ? (error instanceof ApiError ? error.message : 'Something went wrong.') : null;
  });

  protected readonly kindLabel = artifactKindLabel;

  // How Releases are applied on a Target.
  protected readonly configuring = signal<string | null>(null);
  protected readonly applyArtifact = signal('');
  protected readonly valuesFiles = signal('');
  protected readonly releaseName = signal('');
  /** The Helm release another tool deployed the Application with, as observed on the Target. */
  protected readonly observedRelease = signal<string | null>(null);
  protected readonly configurationStatus = new RequestStatus();

  /** The placement being configured. */
  private readonly configured = computed(
    () => this.placements().find((p) => p.placement.target_id === this.configuring()) ?? null,
  );

  /** The release applied when the form names none: the one in use, else the slug. */
  protected readonly defaultRelease = computed(
    () => this.configured()?.placement.apply_config?.release_name || this.application()?.slug || '',
  );

  /** The release the form would apply. */
  protected readonly effectiveRelease = computed(
    () => this.releaseName().trim() || this.defaultRelease(),
  );

  /**
   * The release that runs on the Target now and would be left behind by another name: the one
   * Ivaldi applies there, or the one another tool deployed. Null when nothing would be.
   */
  protected readonly leftBehind = computed(() => {
    const item = this.configured();
    if (!item?.placement.current_deployment_id || this.applyArtifact() === '') {
      return null;
    }
    const running = item.placement.apply_config?.release_name ?? this.observedRelease();
    return running && running !== this.effectiveRelease()
      ? { name: running, namespace: item.namespace }
      : null;
  });

  protected configure(placement: Placement): void {
    this.applyArtifact.set(placement.apply_config?.definition_artifact ?? '');
    this.valuesFiles.set((placement.apply_config?.values ?? []).join('\n'));
    this.releaseName.set(placement.apply_config?.release_name ?? '');
    this.observedRelease.set(null);
    this.configurationStatus.error.set(null);
    this.configuring.set(placement.target_id);
    if (!placement.apply_config && placement.current_deployment_id) {
      void this.findObservedRelease(placement.target_id, placement.current_deployment_id);
    }
  }

  /**
   * Reads which Helm release deployed what runs on a Target Ivaldi doesn't apply to yet, and
   * offers it as the release name, so the first Deployment upgrades it rather than installing a
   * second copy beside it.
   */
  private async findObservedRelease(targetId: string, deploymentId: string): Promise<void> {
    const name = await this.api.deployment(deploymentId).then(
      (detail) => helmReleaseOf(detail.deployment.external_ref),
      () => null,
    );
    if (name && this.configuring() === targetId) {
      this.observedRelease.set(name);
      if (this.releaseName() === '') {
        this.releaseName.set(name);
      }
    }
  }

  protected async saveConfiguration(event: Event, targetId: string): Promise<void> {
    event.preventDefault();
    const artifact = this.applyArtifact();
    const files = this.valuesFiles()
      .split('\n')
      .map((file) => file.trim())
      .filter(Boolean);
    const release = this.releaseName().trim();
    const saved = await this.configurationStatus.run(() =>
      this.api.configurePlacement(
        this.id(),
        targetId,
        artifact
          ? {
              definition_artifact: artifact,
              values: files,
              ...(release && { release_name: release }),
            }
          : null,
      ),
    );
    if (saved) {
      this.configuring.set(null);
      this.details.reload();
    }
  }

  // Placing on a Target.
  protected readonly placementStatus = new RequestStatus();
  protected readonly targetToPlace = signal('');

  protected async place(event: Event): Promise<void> {
    event.preventDefault();
    const targetId = this.targetToPlace() || this.unplacedTargets()[0]?.id;
    if (!targetId) {
      return;
    }
    if (await this.placementStatus.run(() => this.api.createPlacement(this.id(), targetId))) {
      this.targetToPlace.set('');
      this.details.reload();
    }
  }
}

/** The Helm release an observed Deployment's external reference names, if it names one. */
function helmReleaseOf(ref: unknown): string | null {
  if (typeof ref !== 'object' || ref === null) {
    return null;
  }
  const { type, name } = ref as { type?: unknown; name?: unknown };
  return type === 'helm' && typeof name === 'string' && name !== '' ? name : null;
}
