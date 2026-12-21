import {
  afterNextRender,
  Component,
  computed,
  DOCUMENT,
  effect,
  inject,
  Injector,
  input,
  resource,
  signal,
} from '@angular/core';
import { form, FormField, minLength, required, submit } from '@angular/forms/signals';
import { Router, RouterLink } from '@angular/router';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmCardImports } from '@spartan-ng/helm/card';
import { HlmCheckboxImports } from '@spartan-ng/helm/checkbox';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmInputGroupImports } from '@spartan-ng/helm/input-group';
import { HlmNativeSelectImports } from '@spartan-ng/helm/native-select';
import { HlmProgressImports } from '@spartan-ng/helm/progress';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { HlmToggleGroupImports } from '@spartan-ng/helm/toggle-group';
import { ArtifactKind, Project, Registry } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import {
  artifactKindLabel,
  artifactKinds,
  holds,
  nameProblem,
  pathPart,
  pathProblem,
  registryPrefix,
  suggestedName,
} from '../artifacts/artifact-kinds';
import { DeliveryApi, slugify, type ApplicationSetup } from '../delivery-api';
import { PageHeader } from '../page-header';
import { RegistriesApi } from '../registries/registries-api';
import { WorkspaceContext } from '../workspace-context';

/** The project select's choice for creating a Project along with the Application. */
const newProject = 'new';

type ChannelChoice = 'default' | 'stable_and_prerelease';
type PackagingChoice = 'none' | 'container_image' | 'image_and_chart';

interface DraftArtifact {
  key: number;
  name: string;
  kind: ArtifactKind;
  registry_id: string;
  path: string;
  required: boolean;
}

const setupSteps = [
  { label: 'Basics', description: 'Name and where it belongs' },
  { label: 'Release channels', description: 'How Releases are routed' },
  { label: 'Packaging', description: 'What its Releases contain' },
];

/**
 * Creates an Application through a short guided setup: basics, starting
 * Release channels, and optional artifact declarations. Everything chosen is
 * sent in one request and can still be changed on the Application page.
 */
@Component({
  selector: 'app-new-application-page',
  imports: [
    FormField,
    RouterLink,
    PageHeader,
    HlmAlertImports,
    HlmButtonImports,
    HlmCardImports,
    HlmCheckboxImports,
    HlmFieldImports,
    HlmInputImports,
    HlmInputGroupImports,
    HlmNativeSelectImports,
    HlmProgressImports,
    HlmSpinnerImports,
    HlmToggleGroupImports,
  ],
  templateUrl: './new-application-page.html',
})
export class NewApplicationPage {
  private readonly api = inject(DeliveryApi);
  private readonly registriesApi = inject(RegistriesApi);
  private readonly router = inject(Router);
  protected readonly context = inject(WorkspaceContext);

  /** The `?project=` query parameter: the Project to start from, such as the one it was opened from. */
  readonly project = input<string>();

  protected readonly newProject = newProject;
  protected readonly steps = setupSteps;
  protected readonly artifactKindLabel = artifactKindLabel;
  protected readonly artifactKinds = artifactKinds;
  protected readonly status = new RequestStatus();
  protected readonly step = signal(1);
  protected readonly stepError = signal<string | null>(null);
  /** What's wrong with the pre-release tag, shown beside it. */
  protected readonly tagError = signal<string | null>(null);
  private readonly injector = inject(Injector);
  private readonly document = inject(DOCUMENT);
  protected readonly artifacts = signal<DraftArtifact[]>([]);
  private nextArtifactKey = 1;
  private created: Project | null = null;

  protected readonly progress = computed(() => (this.step() / setupSteps.length) * 100);

  protected readonly choices = resource({
    params: () => this.context.current()?.id,
    loader: async ({ params: workspaceId }) => {
      const [projects, teams, lifecycles, registries] = await Promise.all([
        this.api.projects(workspaceId),
        this.api.teams(),
        this.api.lifecycles(workspaceId),
        this.registriesApi.list(workspaceId),
      ]);
      return { projects, teams, lifecycles, registries };
    },
  });

  protected readonly projects = computed(() => this.choices.value()?.projects ?? []);
  protected readonly teams = computed(() => this.choices.value()?.teams ?? []);
  protected readonly lifecycles = computed(() => this.choices.value()?.lifecycles ?? []);
  protected readonly activeRegistries = computed(() =>
    (this.choices.value()?.registries ?? []).filter((r) => r.deleted_at === null),
  );
  protected readonly hasImageRegistry = computed(() =>
    this.activeRegistries().some((r) => holds(r, 'container_image')),
  );
  protected readonly hasChartRegistry = computed(() =>
    this.activeRegistries().some((r) => holds(r, 'helm_chart')),
  );

  protected readonly model = signal({
    project_id: '',
    project_name: '',
    display_name: '',
    owner_team_id: '',
    lifecycle_id: '',
    release_channels: 'default' as ChannelChoice,
    prerelease_tag: 'beta',
    packaging: 'none' as PackagingChoice,
  });
  protected readonly applicationForm = form(this.model, (path) => {
    required(path.project_id, { message: 'Choose a Project.' });
    required(path.project_name, {
      message: 'Name the Project.',
      when: ({ valueOf }) => valueOf(path.project_id) === newProject,
    });
    required(path.display_name, { message: 'Name the Application.' });
    minLength(path.display_name, 3, { message: 'Use at least 3 characters.' });
    required(path.owner_team_id, { message: 'Choose the Team that owns it.' });
    required(path.lifecycle_id, { message: 'Choose the Lifecycle its Releases follow.' });
  });

  protected readonly creatingProject = computed(() => this.model().project_id === newProject);

  constructor() {
    // Start from the first Project (or a new one), its owning Team, and the Standard Lifecycle.
    effect(() => {
      const choices = this.choices.value();
      if (!choices) {
        return;
      }
      const project = choices.projects.find((p) => p.id === this.project()) ?? choices.projects[0];
      const lifecycle =
        choices.lifecycles.find((l) => l.slug === 'standard') ?? choices.lifecycles[0];
      this.model.update((m) => ({
        ...m,
        project_id: m.project_id || (project?.id ?? newProject),
        owner_team_id: m.owner_team_id || (project?.owner_team_id ?? choices.teams[0]?.id ?? ''),
        lifecycle_id: m.lifecycle_id || (lifecycle?.id ?? ''),
      }));
    });
  }

  protected projectChanged(): void {
    const project = this.projects().find((p) => p.id === this.model().project_id);
    if (project) {
      this.model.update((m) => ({ ...m, owner_team_id: project.owner_team_id }));
    }
  }

  protected setChannels(value: string | string[] | null | undefined): void {
    if (value === 'default' || value === 'stable_and_prerelease') {
      this.model.update((m) => ({ ...m, release_channels: value }));
    }
  }

  protected setPrereleaseTag(value: string): void {
    this.tagError.set(null);
    this.model.update((m) => ({ ...m, prerelease_tag: value }));
  }

  protected setPackaging(value: string | string[] | null | undefined): void {
    if (value !== 'none' && value !== 'container_image' && value !== 'image_and_chart') {
      return;
    }
    this.model.update((m) => ({ ...m, packaging: value }));
    this.artifacts.set(this.seedArtifacts(value));
  }

  private seedArtifacts(packaging: PackagingChoice): DraftArtifact[] {
    if (packaging === 'none') {
      return [];
    }
    const appSlug = slugify(this.model().display_name.trim()) || 'application';
    const project = this.projects().find((p) => p.id === this.model().project_id);
    const projectSlug = project?.slug ?? slugify(this.model().project_name.trim());
    const imageRegistry = this.registryFor('container_image');
    const chartRegistry = this.registryFor('helm_chart', 'helm_http');
    const imagePath = [projectSlug, appSlug].filter(Boolean).join('/');
    return [
      {
        key: this.nextArtifactKey++,
        name: 'api',
        kind: 'container_image',
        registry_id: imageRegistry?.id ?? '',
        path: imagePath,
        required: true,
      },
      ...(packaging === 'image_and_chart'
        ? [
            {
              key: this.nextArtifactKey++,
              name: 'chart',
              kind: 'helm_chart' as ArtifactKind,
              registry_id: chartRegistry?.id ?? imageRegistry?.id ?? '',
              path: appSlug,
              required: true,
            },
          ]
        : []),
    ];
  }

  /** The active Registry to suggest for a kind, preferring charts.example-style repositories for charts. */
  private registryFor(kind: ArtifactKind, prefer?: Registry['kind']): Registry | undefined {
    const fits = this.activeRegistries().filter((r) => holds(r, kind));
    if (prefer) {
      const preferred = fits.find((r) => r.kind === prefer);
      if (preferred) {
        return preferred;
      }
    }
    return fits.find((r) => r.kind === 'oci') ?? fits[0];
  }

  protected addArtifact(): void {
    const kind: ArtifactKind = 'container_image';
    const registry = this.registryFor(kind);
    const appSlug = slugify(this.model().display_name.trim()) || 'application';
    const path = appSlug;
    this.artifacts.update((list) => [
      ...list,
      {
        key: this.nextArtifactKey++,
        name: suggestedName(path) || `artifact-${list.length + 1}`,
        kind,
        registry_id: registry?.id ?? '',
        path,
        required: true,
      },
    ]);
  }

  protected updateArtifact(index: number, patch: Partial<DraftArtifact>): void {
    this.artifacts.update((list) =>
      list.map((artifact, i) => (i === index ? { ...artifact, ...patch } : artifact)),
    );
  }

  protected setArtifactKind(index: number, kind: ArtifactKind): void {
    const current = this.artifacts()[index];
    if (!current) {
      return;
    }
    const registry = this.activeRegistries().find((r) => r.id === current.registry_id);
    const nextRegistryId =
      registry && holds(registry, kind) ? registry.id : (this.registryFor(kind)?.id ?? '');
    this.updateArtifact(index, { kind, registry_id: nextRegistryId });
  }

  protected removeArtifact(index: number): void {
    this.artifacts.update((list) => list.filter((_, i) => i !== index));
  }

  protected registryForId(id: string): Registry | undefined {
    return this.activeRegistries().find((r) => r.id === id);
  }

  protected prefixFor(id: string): string {
    const registry = this.registryForId(id);
    return registry ? registryPrefix(registry) : '';
  }

  protected registryChoices(kind: ArtifactKind): Registry[] {
    return this.activeRegistries().filter((r) => holds(r, kind));
  }

  protected next(): void {
    const problem = this.currentStepProblem();
    this.stepError.set(null);
    if (problem) {
      this.focusFirstProblem();
      return;
    }
    if (this.step() === 2 && this.model().release_channels === 'stable_and_prerelease') {
      this.model.update((m) => ({
        ...m,
        prerelease_tag: m.prerelease_tag.trim().toLowerCase() || 'beta',
      }));
    }
    this.step.update((s) => Math.min(s + 1, setupSteps.length));
    this.focusStepHeading();
  }

  protected back(): void {
    this.stepError.set(null);
    this.tagError.set(null);
    this.step.update((s) => Math.max(s - 1, 1));
    this.focusStepHeading();
  }

  /** Moves focus to the new step's heading, so a keyboard or screen reader user starts there. */
  private focusStepHeading(): void {
    afterNextRender(() => this.document.getElementById('step-heading')?.focus(), {
      injector: this.injector,
    });
  }

  /** Moves focus to the first field that has a problem, which now shows it beside the field. */
  private focusFirstProblem(): void {
    afterNextRender(
      () =>
        this.document
          .querySelector<HTMLElement>('#application-form [aria-invalid="true"]')
          ?.focus(),
      { injector: this.injector },
    );
  }

  /**
   * What stops the current step, if anything. A problem with a field marks the field, which then
   * shows it beside itself; the returned text is for the page's own record.
   */
  private currentStepProblem(): string | null {
    if (this.step() === 1) {
      const f = this.applicationForm;
      const fields = [
        f.project_id,
        f.project_name,
        f.display_name,
        f.owner_team_id,
        f.lifecycle_id,
      ];
      for (const field of fields) {
        field().markAsTouched();
      }
      const invalid = fields.find((field) => field().invalid());
      return invalid ? (invalid().errors()[0].message ?? 'Check this field.') : null;
    }
    if (this.step() === 2 && this.model().release_channels === 'stable_and_prerelease') {
      const tag = this.model().prerelease_tag.trim().toLowerCase() || 'beta';
      let problem: string | null = null;
      if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(tag)) {
        problem = 'Use lowercase letters, digits, and single hyphens for the pre-release tag.';
      } else if (tag === 'default') {
        problem = 'The pre-release tag cannot be "default".';
      }
      this.tagError.set(problem);
      return problem;
    }
    return null;
  }

  private setup(): { setup?: ApplicationSetup; problem?: string } {
    const m = this.model();
    const drafts = this.artifacts();
    const declarations = [];
    const seen = new Set<string>();
    for (const a of drafts) {
      const name = a.name.trim();
      const registry = this.registryForId(a.registry_id);
      if (!registry) {
        return { problem: `Choose a Registry for artifact ${name || 'without a name'}.` };
      }
      if (!holds(registry, a.kind)) {
        return {
          problem: `Registry ${registry.display_name} cannot hold a ${artifactKindLabel(a.kind).toLowerCase()}.`,
        };
      }
      const prefix = registryPrefix(registry);
      const path = pathPart(a.path, prefix);
      const nameIssue = nameProblem(name);
      if (nameIssue) {
        return { problem: nameIssue };
      }
      if (seen.has(name)) {
        return { problem: `Artifact name ${name} is used twice.` };
      }
      seen.add(name);
      const pathIssue = pathProblem(path, registry);
      if (pathIssue) {
        return { problem: `${name}: ${pathIssue}` };
      }
      declarations.push({
        name,
        artifact_kind: a.kind,
        artifact_name: prefix + path,
        registry_id: registry.id,
        required: a.required,
      });
    }
    if (m.release_channels === 'default' && declarations.length === 0) {
      return {};
    }
    const setup: ApplicationSetup = {};
    if (m.release_channels === 'stable_and_prerelease') {
      setup.release_channels = m.release_channels;
      setup.prerelease_tag = m.prerelease_tag.trim().toLowerCase() || 'beta';
    }
    if (declarations.length > 0) {
      setup.artifacts = declarations;
    }
    return { setup };
  }

  protected async create(event: Event): Promise<void> {
    event.preventDefault();
    if (this.step() !== setupSteps.length) {
      this.next();
      return;
    }
    const problem = this.currentStepProblem();
    const built = this.setup();
    if (problem) {
      this.focusFirstProblem();
      return;
    }
    if (built.problem) {
      this.stepError.set(built.problem);
      return;
    }
    const workspace = this.context.current();
    const model = this.model();
    const projectName = model.project_name.trim();
    if (!workspace) {
      return;
    }
    await submit(this.applicationForm, async () => {
      let applicationId = '';
      const done = await this.status.run(async () => {
        let projectId = model.project_id;
        if (projectId === newProject) {
          this.created ??= await this.api.createProject(workspace.id, {
            display_name: projectName,
            slug: slugify(projectName),
            owner_team_id: model.owner_team_id,
          });
          projectId = this.created.id;
        }
        const application = await this.api.createApplication(projectId, {
          display_name: model.display_name.trim(),
          owner_team_id: model.owner_team_id,
          default_lifecycle_id: model.lifecycle_id,
          ...(built.setup ? { setup: built.setup } : {}),
        });
        applicationId = application.id;
      });
      if (done) {
        await this.router.navigate(['/applications', applicationId]);
      }
      return undefined;
    });
  }
}
