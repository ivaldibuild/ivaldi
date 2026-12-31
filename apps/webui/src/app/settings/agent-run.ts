import {
  Component,
  computed,
  inject,
  input,
  linkedSignal,
  output,
  resource,
  signal,
} from '@angular/core';
import { form, FormField, maxLength, submit, validate } from '@angular/forms/signals';
import { RouterLink } from '@angular/router';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { AgentsApi } from '../api/agents-api';
import { AgentDetail } from '../api/models';
import {
  harnesses,
  harnessLabel,
  ivaldiTools,
  limitWords,
  modelsByCredential,
  poolsWith,
  reportedCredentials,
  RunConfig,
  toolLabels,
} from '../sessions/run-config';
import { RequestStatus } from '../shared/request-status';
import { WorkerPoolsApi } from '../worker-pools/worker-pools-api';
import { ModelInput } from './model-input';

/** The most turns the control plane can store. */
const maxTurns = 2 ** 31 - 1;

/** What the form holds. A limit is text, so that empty can mean none. */
interface RunFields {
  harness: RunConfig['harness'];
  claude_subscription: boolean;
  model: string;
  model_credential: string;
  tools: string[];
  max_turns: string;
  max_cost: string;
}

/**
 * How an Agent's Sessions run: its harness, its model and the credential for it, which of
 * Ivaldi's tools it may call, and its limits. Those who may manage Agents change them here.
 */
@Component({
  selector: 'app-agent-run',
  imports: [
    FormField,
    RouterLink,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
    ModelInput,
  ],
  templateUrl: './agent-run.html',
})
export class AgentRun {
  private readonly api = inject(AgentsApi);
  private readonly pools = inject(WorkerPoolsApi);

  readonly agent = input.required<AgentDetail>();
  readonly canManage = input.required<boolean>();
  readonly saved = output<AgentDetail>();

  protected readonly harnesses = harnesses;
  protected readonly harnessLabel = harnessLabel;
  protected readonly toolLabels = toolLabels;
  protected readonly limitWords = limitWords;

  /** What is typed, kept when something else about the Agent changes. */
  private readonly model = linkedSignal<AgentDetail, RunFields>({
    source: this.agent,
    computation: (agent, before) =>
      before &&
      before.source.id === agent.id &&
      Object.keys(changes(before.source, agent)).length === 0
        ? before.value
        : fieldsOf(agent),
  });
  protected readonly fields = form(this.model, (path) => {
    maxLength(path.model, 255, { message: 'Use at most 255 characters.' });
    validate(path.model, ({ value, valueOf }) =>
      valueOf(path.harness) === 'claude-code' &&
      valueOf(path.claude_subscription) &&
      value().trim() &&
      !value().trim().startsWith('anthropic/claude-')
        ? {
            kind: 'subscription',
            message: 'Choose an anthropic/claude- model for a personal subscription.',
          }
        : undefined,
    );
    validate(path.model, ({ value, valueOf }) =>
      valueOf(path.harness) === 'claude-code' &&
      value().trim() &&
      !/^(anthropic|bedrock)\/(?!-)[^\s/?#\\]+$/.test(value().trim())
        ? { kind: 'provider', message: 'Use anthropic/model or bedrock/model for Claude Code.' }
        : /^$|^[^/\s]+\/\S+$/.test(value().trim())
          ? undefined
          : {
              kind: 'model',
              message: 'Put the provider and a slash before the model, without spaces.',
            },
    );
    validate(path.max_turns, ({ value }) => {
      const text = value().trim();
      return text === '' || (/^\d+$/.test(text) && Number(text) >= 1 && Number(text) <= maxTurns)
        ? undefined
        : { kind: 'turns', message: 'Use a whole number from 1, or leave it empty for no limit.' };
    });
    validate(path.max_cost, ({ value }) => {
      const text = value().trim();
      return text === '' || (/^\d*\.?\d+$/.test(text) && Number(text) > 0)
        ? undefined
        : { kind: 'cost', message: 'Use an amount such as 2.50, or leave it empty for no limit.' };
    });
  });
  protected readonly request = new RequestStatus();
  /** What the saved Agent still needs before it can run Sessions; null when nothing. */
  protected readonly missing = computed(() => {
    const { model, model_credential } = this.agent();
    if (model && model_credential) return null;
    if (model) return 'It needs the credential that opens its model.';
    if (model_credential) return 'It needs a model.';
    return 'It needs a model, and the credential that opens it.';
  });
  private readonly savedAgent = signal<AgentDetail | null>(null);
  /** Whether what is shown was just saved, until something is changed. */
  protected readonly justSaved = computed(
    () => this.savedAgent() === this.agent() && !this.changed(),
  );

  /** What the workers of each pool last reported; read only for someone who can choose. */
  protected readonly poolData = resource({
    params: () => (this.canManage() ? true : undefined),
    loader: async () => {
      const pools = await this.pools.list();
      return Promise.all(
        pools.map(async (pool) => ({ pool, workers: await this.pools.workers(pool.id) })),
      );
    },
  });
  private readonly poolWorkers = computed(() =>
    this.poolData.hasValue() ? this.poolData.value() : null,
  );

  protected readonly personal = computed(
    () => this.model().harness === 'claude-code' && this.model().claude_subscription,
  );
  protected readonly credential = computed(() => this.model().model_credential);
  /** The names to choose from, with the Agent's own even when no worker reports it. */
  protected readonly credentials = computed(() => {
    const names = reportedCredentials(this.poolWorkers() ?? []);
    const own = this.agent().model_credential;
    return own && !names.includes(own) ? [own, ...names] : names;
  });
  /** Which pools can use the chosen credential; null until that is known. */
  protected readonly availability = computed(() => {
    const pools = this.poolWorkers();
    const credential = this.credential();
    return pools && credential
      ? poolsWith(
          credential,
          pools,
          this.model().harness,
          this.model().model.trim(),
          this.personal(),
        )
      : null;
  });
  /** The models that workers list; a pool whose list doesn't load has no suggestions. */
  private readonly modelData = resource({
    params: () => this.poolWorkers()?.map(({ pool }) => pool.id),
    loader: async ({ params }) => {
      const lists = await Promise.all(params.map((id) => this.pools.models(id).catch(() => [])));
      return modelsByCredential(lists.flat());
    },
  });
  private readonly models = computed(() =>
    this.modelData.hasValue() ? this.modelData.value() : new Map<string, string[]>(),
  );
  /** The models of the chosen credential, or of every one while none is chosen. */
  protected readonly suggestions = computed(() => {
    if (this.personal()) return [];
    const credential = this.credential();
    const names = credential
      ? (this.models().get(credential) ?? [])
      : [...new Set([...this.models().values()].flat())];
    return names.filter((name) =>
      this.model().harness === 'claude-code'
        ? /^(anthropic|bedrock)\//.test(name)
        : !name.startsWith('bedrock/'),
    );
  });
  /** Whether the chosen credential's provider doesn't list the model. */
  protected readonly unlisted = computed(() => {
    if (this.personal()) return false;
    const field = this.fields.model();
    const name = field.value().trim();
    const settled = field.touched() || !field.dirty();
    return (
      settled &&
      field.valid() &&
      name !== '' &&
      this.credential() !== '' &&
      this.suggestions().length > 0 &&
      !this.suggestions().includes(name)
    );
  });
  protected readonly names = (pools: string[]) =>
    new Intl.ListFormat('en', { type: 'conjunction' }).format(pools);

  /** Ivaldi's tools, and any the Agent lists that this version doesn't know. */
  protected readonly tools = computed(() => [
    ...ivaldiTools,
    ...this.agent()
      .tools.filter((name) => !ivaldiTools.some((t) => t.name === name))
      .map((name) => ({ name, label: name, detail: 'This web app doesn’t know this tool.' })),
  ]);
  protected readonly chosenTools = computed(() => this.model().tools);
  /** Proposing needs the criteria's IDs, which only reading the Work Item gives. */
  protected readonly needsWorkItem = computed(
    () =>
      this.chosenTools().includes('propose_criterion_met') &&
      !this.chosenTools().includes('get_work_item'),
  );

  protected readonly changed = computed(
    () => Object.keys(changes(this.agent(), configOf(this.model()))).length > 0,
  );

  /** Chooses the credential of a listed model, when only one can use it and none is chosen. */
  protected chooseCredential(model: string): void {
    if (this.personal() || this.credential()) return;
    const having = [...this.models()].filter(([, models]) => models.includes(model));
    if (having.length === 1) {
      this.model.update((m) => ({ ...m, model_credential: having[0][0] }));
    }
  }

  protected toggleTool(name: string, event: Event): void {
    const checked = (event.target as HTMLInputElement).checked;
    this.model.update((m) => ({
      ...m,
      tools: checked ? [...m.tools, name] : m.tools.filter((t) => t !== name),
    }));
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const body = changes(this.agent(), configOf(this.model()));
      let agent: AgentDetail | undefined;
      await this.request.run(async () => {
        agent = await this.api.update(this.agent().id, body);
      });
      if (agent) {
        this.saved.emit(agent);
        this.fields().reset(fieldsOf(agent));
        this.savedAgent.set(agent);
      }
      return undefined;
    });
    // The form is taller than most windows, so the first problem can be out of sight.
    if (this.fields().invalid()) {
      this.fields().errorSummary()[0]?.fieldTree().focusBoundControl();
    }
  }
}

function fieldsOf(run: RunConfig): RunFields {
  return {
    harness: run.harness,
    claude_subscription: !!run.claude_subscription,
    model: run.model,
    model_credential: run.model_credential,
    tools: run.tools,
    max_turns: run.max_turns > 0 ? String(run.max_turns) : '',
    max_cost: run.max_cost > 0 ? String(run.max_cost) : '',
  };
}

function configOf(fields: RunFields): RunConfig {
  return {
    ...fields,
    claude_subscription: fields.harness === 'claude-code' && fields.claude_subscription,
    model: fields.model.trim(),
    max_turns: Number(fields.max_turns),
    max_cost: Number(fields.max_cost),
  };
}

/** What differs in `to`. The order of the tools means nothing. */
function changes(from: RunConfig, to: RunConfig): Partial<RunConfig> {
  const sameTools =
    from.tools.length === to.tools.length && from.tools.every((t) => to.tools.includes(t));
  return {
    ...(to.harness !== from.harness ? { harness: to.harness } : {}),
    ...(!!to.claude_subscription !== !!from.claude_subscription
      ? { claude_subscription: to.claude_subscription }
      : {}),
    ...(to.model !== from.model ? { model: to.model } : {}),
    ...(to.model_credential !== from.model_credential
      ? { model_credential: to.model_credential }
      : {}),
    ...(sameTools ? {} : { tools: to.tools }),
    ...(to.max_turns !== from.max_turns ? { max_turns: to.max_turns } : {}),
    ...(to.max_cost !== from.max_cost ? { max_cost: to.max_cost } : {}),
  };
}
