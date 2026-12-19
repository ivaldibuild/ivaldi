import {
  Component,
  computed,
  effect,
  inject,
  input,
  linkedSignal,
  output,
  untracked,
} from '@angular/core';
import { form, FormField, submit, validate } from '@angular/forms/signals';
import { RouterLink } from '@angular/router';
import { NgIcon, provideIcons } from '@ng-icons/core';
import { lucideArchive, lucideBinary, lucideContainer, lucideShipWheel } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmCheckboxImports } from '@spartan-ng/helm/checkbox';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputGroupImports } from '@spartan-ng/helm/input-group';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmNativeSelectImports } from '@spartan-ng/helm/native-select';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { Artifact, ArtifactKind, Registry } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { registryKindLabel } from '../registries/registry-kinds';
import {
  artifactKindLabel,
  artifactKinds,
  holds,
  locate,
  nameProblem,
  pathPart,
  pathProblem,
  registryPrefix,
  suggestedName,
} from './artifact-kinds';

interface ArtifactFields {
  kind: ArtifactKind;
  registry_id: string;
  /** The published name after the Registry's prefix, or all of it without a Registry. */
  path: string;
  name: string;
  required: boolean;
}

/**
 * Declares an artifact, or changes one. The person picks its kind and the Registry its Builds are
 * published to, then gives only the rest of the name: the repository in an OCI registry, or the
 * chart in a chart repository. An artifact's kind never changes. One declared without a Registry
 * can keep none, as can one the runtime agent observed.
 */
@Component({
  selector: 'app-artifact-form',
  imports: [
    FormField,
    NgIcon,
    RouterLink,
    HlmAlertImports,
    HlmButtonImports,
    HlmCheckboxImports,
    HlmFieldImports,
    HlmInputGroupImports,
    HlmInputImports,
    HlmNativeSelectImports,
    HlmSpinnerImports,
  ],
  providers: [provideIcons({ lucideArchive, lucideBinary, lucideContainer, lucideShipWheel })],
  templateUrl: './artifact-form.html',
})
export class ArtifactForm {
  private readonly api = inject(DeliveryApi);

  readonly applicationId = input.required<string>();
  /** The Workspace's Registries, archived ones too, so an artifact's own still shows. */
  readonly registries = input.required<Registry[]>();
  /** The artifact to change; without one, the form declares a new artifact. */
  readonly artifact = input<Artifact | null>(null);

  readonly saved = output<Artifact>();
  readonly cancelled = output<void>();

  protected readonly kinds = artifactKinds;
  protected readonly kindLabel = artifactKindLabel;
  protected readonly registryKindLabel = registryKindLabel;
  protected readonly status = new RequestStatus();

  /** Where the artifact being changed is published, and whether its name was matched to a Registry. */
  private readonly located = computed(() => {
    const artifact = this.artifact();
    return artifact ? locate(artifact, this.registries()) : null;
  });

  private readonly model = linkedSignal<ArtifactFields>(() => {
    const artifact = this.artifact();
    const located = this.located();
    if (artifact && located) {
      return {
        kind: artifact.artifact_kind,
        registry_id: located.registry?.id ?? '',
        path: located.registry ? located.path : artifact.artifact_name,
        name: artifact.name,
        required: artifact.required,
      };
    }
    const kind: ArtifactKind = 'container_image';
    return { kind, registry_id: this.onlyChoice(kind), path: '', name: '', required: true };
  });

  /** The kind as it is changed, so what follows it runs only when it changes. */
  private readonly kind = computed(() => this.model().kind);

  /** The Registries the artifact can be kept in: active ones that hold its kind, and its own. */
  protected readonly choices = computed(() => {
    const kind = this.kind();
    const own = this.artifact()?.registry_id;
    return this.registries().filter(
      (r) => r.id === own || (r.deleted_at === null && holds(r, kind)),
    );
  });

  /**
   * Whether the artifact may stay out of any Registry: only one that is already, since a new one
   * is always declared where its Builds are published.
   */
  protected readonly mayKeepNone = computed(() => {
    const artifact = this.artifact();
    return !!artifact && artifact.registry_id === null;
  });

  protected readonly registry = computed(
    () => this.registries().find((r) => r.id === this.model().registry_id) ?? null,
  );
  protected readonly prefix = computed(() => {
    const registry = this.registry();
    return registry ? registryPrefix(registry) : '';
  });
  /** What its Builds are published under, as it will be saved. */
  protected readonly publishedName = computed(() => {
    const path = this.model().path;
    return this.registry() ? this.prefix() + pathPart(path, this.prefix()) : path.trim();
  });

  protected readonly fields = form(this.model, (path) => {
    validate(path.name, ({ value }) => this.error('name', nameProblem(value().trim())));
    validate(path.registry_id, ({ value }) =>
      !value() && !this.mayKeepNone()
        ? this.error('registry', 'Choose the Registry its Builds are published to.')
        : null,
    );
    validate(path.path, ({ value }) => {
      const registry = this.registry();
      if (registry) {
        return this.error('path', pathProblem(pathPart(value(), this.prefix()), registry));
      }
      if (!this.mayKeepNone()) {
        return null;
      }
      const name = value().trim();
      if (!name) {
        return this.error('path', 'Give where its Builds are published.');
      }
      return /[\s@]|:\/\//.test(name)
        ? this.error('path', 'Give the name without a scheme, spaces, or a digest.')
        : null;
    });
  });

  constructor() {
    // A kind its Registry can't hold moves it to the only Registry that can, or to none.
    effect(() => {
      const kind = this.kind();
      untracked(() => {
        const registry = this.registry();
        if (registry && !holds(registry, kind)) {
          this.model.update((m) => ({ ...m, registry_id: this.onlyChoice(kind) }));
        } else if (!registry && !this.artifact()) {
          this.model.update((m) => ({ ...m, registry_id: this.onlyChoice(kind) }));
        }
      });
    });
    // A new artifact is named for its repository or chart until the person names it.
    effect(() => {
      const path = pathPart(this.model().path, this.prefix());
      untracked(() => {
        if (this.artifact() || this.fields.name().dirty()) {
          return;
        }
        const name = suggestedName(path);
        if (name !== this.model().name) {
          this.model.update((m) => ({ ...m, name }));
        }
      });
    });
  }

  /** The id of the only Registry that can hold the kind, or '' when there are none or several. */
  private onlyChoice(kind: ArtifactKind): string {
    const fits = this.registries().filter((r) => r.deleted_at === null && holds(r, kind));
    return fits.length === 1 ? fits[0].id : '';
  }

  private error(kind: string, message: string | null) {
    return message ? { kind, message } : null;
  }

  /** How CI names a Build of it when creating a Release. */
  protected readonly releaseFlag = computed(
    () => `--artifact ${this.model().name.trim() || '<name>'}=sha256:…`,
  );

  /** What the person gives after the prefix, by the Registry's kind. */
  protected readonly pathLabel = computed(() => {
    const registry = this.registry();
    if (!registry) {
      return 'Published as';
    }
    return registry.kind === 'helm_http' ? 'Chart' : 'Repository';
  });
  protected readonly pathPlaceholder = computed(() => {
    const registry = this.registry();
    if (!registry) {
      return 'ghcr.io/acme/payments-api';
    }
    return registry.kind === 'helm_http' ? 'payments-api' : 'acme/payments-api';
  });

  /** Where the runtime agent or a Cluster gets each Build, under the name field. */
  protected readonly whereBuildsComeFrom = computed(() => {
    const registry = this.registry();
    const published = this.publishedName();
    if (!registry) {
      return `Builds are pulled as ${published || '<name>'}@sha256:…`;
    }
    if (registry.kind === 'helm_http') {
      const chart = published.slice(this.prefix().length) || '<chart>';
      return `The runtime agent finds each version of ${chart} in ${registry.url.replace(/\/+$/, '')}/index.yaml and checks it by its SHA-256 digest.`;
    }
    const path = published.slice(this.prefix().length) || '<repository>';
    return `Builds are pulled as ${this.prefix()}${path}@sha256:…`;
  });

  /** A note when the artifact's name and its Registry don't line up, or a Registry was matched. */
  protected readonly registryNote = computed(() => {
    const artifact = this.artifact();
    const located = this.located();
    if (!artifact || !located) {
      return null;
    }
    if (artifact.registry_id && located.path === '') {
      return `It is published as ${artifact.artifact_name}, which isn't in ${located.registry?.display_name ?? 'its Registry'}. Give the rest of its name there.`;
    }
    if (!artifact.registry_id && located.registry) {
      return `Its name starts with ${registryPrefix(located.registry)}, so saving puts it in ${located.registry.display_name}. Choose "Not in a Registry" to leave it out.`;
    }
    return null;
  });

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const { kind, registry_id, name, required } = this.model();
      const artifact = this.artifact();
      let result: Artifact | null = null;
      const done = await this.status.run(async () => {
        if (!artifact) {
          result = await this.api.createArtifact(this.applicationId(), {
            name: name.trim(),
            artifact_kind: kind,
            artifact_name: this.publishedName(),
            required,
            ...(registry_id ? { registry_id } : {}),
          });
          return;
        }
        const changes: Parameters<DeliveryApi['updateArtifact']>[1] = {};
        if (name.trim() !== artifact.name) {
          changes.name = name.trim();
        }
        if (this.publishedName() !== artifact.artifact_name) {
          changes.artifact_name = this.publishedName();
        }
        if (required !== artifact.required) {
          changes.required = required;
        }
        if (registry_id !== (artifact.registry_id ?? '')) {
          changes.registry_id = registry_id;
        }
        result =
          Object.keys(changes).length > 0
            ? await this.api.updateArtifact(artifact.id, changes)
            : artifact;
      });
      if (done && result) {
        this.saved.emit(result);
      }
      return undefined;
    });
  }
}
