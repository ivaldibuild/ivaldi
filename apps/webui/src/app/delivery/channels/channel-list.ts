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
import { lucideArrowRight, lucidePlus } from '@ng-icons/lucide';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmBadgeImports } from '@spartan-ng/helm/badge';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { Artifact, Channel, ChannelRuleBody, Environment, Lifecycle } from '../../api/models';
import { PermissionsApi } from '../../api/permissions-api';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi } from '../delivery-api';
import { ChannelForm, maxChannelRules } from './channel-form';
import { describeRule } from './channel-rules';
import { RuleForm } from './rule-form';

/**
 * What is open for changing: a Channel (`'new'` while adding one), or one of a Channel's rules
 * (`'new'` while adding one).
 */
interface Editing {
  channel: string;
  rule?: string;
}

/**
 * An Application's Channels: the Lifecycle each follows and the rules a Release must meet to join
 * it. Someone who may manage the Application adds Channels, changes them and their rules one at a
 * time, moves the default, and archives and restores them.
 */
@Component({
  selector: 'app-channel-list',
  imports: [NgIcon, ChannelForm, RuleForm, HlmAlertImports, HlmBadgeImports, HlmButtonImports],
  providers: [provideIcons({ lucideArrowRight, lucidePlus })],
  templateUrl: './channel-list.html',
})
export class ChannelList {
  private readonly api = inject(DeliveryApi);
  private readonly permissionsApi = inject(PermissionsApi);

  readonly applicationId = input.required<string>();
  /** The Application's Project, where `application.manage` is granted. */
  readonly projectId = input.required<string>();
  /** Its Channels, archived ones too. */
  readonly channels = input.required<Channel[]>();
  /** The Workspace's active Lifecycles. */
  readonly lifecycles = input.required<Lifecycle[]>();
  readonly environments = input.required<Environment[]>();
  /** Its artifacts, archived ones too, so every rule names its own. */
  readonly artifacts = input.required<Artifact[]>();
  /** An archived Application's Channels can't be changed. */
  readonly archived = input(false);

  /** Asks the page to load the Channels again after one changed. */
  readonly changed = output<void>();

  private readonly canManage = signal(false);
  protected readonly editable = computed(() => this.canManage() && !this.archived());

  protected readonly editing = signal<Editing | null>(null);
  protected readonly showArchived = signal(false);
  protected readonly actionStatus = new RequestStatus();
  protected readonly maxRules = maxChannelRules;

  /** The artifacts a new or changed rule may check. */
  protected readonly activeArtifacts = computed(() =>
    this.artifacts().filter((a) => !a.archived_at),
  );

  protected readonly archivedCount = computed(
    () => this.channels().filter((c) => !!c.archived_at).length,
  );

  private readonly defaultChannel = computed(() => this.channels().find((c) => c.is_default));
  protected readonly suggestedLifecycleId = computed(
    () => this.defaultChannel()?.lifecycle_id ?? '',
  );

  protected readonly rows = computed(() =>
    [...this.channels()]
      .filter((c) => this.showArchived() || !c.archived_at)
      .sort(
        (a, b) =>
          Number(!!a.archived_at) - Number(!!b.archived_at) ||
          Number(b.is_default) - Number(a.is_default) ||
          a.display_name.localeCompare(b.display_name),
      )
      .map((channel) => {
        const lifecycle = this.lifecycles().find((l) => l.id === channel.lifecycle_id);
        return {
          channel,
          archived: !!channel.archived_at,
          lifecycle: lifecycle?.display_name ?? 'an archived Lifecycle',
          phases: [...(lifecycle?.phases ?? [])]
            .sort((a, b) => a.position - b.position)
            .map((phase) => ({
              name: phase.name,
              environments: phase.environment_ids
                .map((id) => this.environments().find((e) => e.id === id)?.display_name)
                .filter(Boolean)
                .join(', '),
            })),
          rules: channel.rules.map((rule) => ({
            rule,
            text: describeRule(rule, this.artifacts()),
          })),
        };
      }),
  );

  /**
   * A warning when a Release created without naming a Channel may meet several Channels' rules,
   * which the control plane refuses: a Channel without rules admits every Release.
   */
  protected readonly overlap = computed(() => {
    const active = this.channels().filter((c) => !c.archived_at);
    const open = active.filter((c) => c.rules.length === 0);
    if (active.length < 2 || open.length === 0) {
      return null;
    }
    if (open.length > 1) {
      return `${open.map((c) => c.display_name).join(' and ')} have no rules, so every Release meets both. Each Release must name its Channel when it is created.`;
    }
    return `${open[0].display_name} has no rules, so it admits every Release. A Release that also meets another Channel's rules must name its Channel when it is created.`;
  });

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

  protected isEditing(channel: string, rule?: string): boolean {
    const e = this.editing();
    return !!e && e.channel === channel && e.rule === rule;
  }

  protected edit(editing: Editing | null): void {
    this.actionStatus.error.set(null);
    this.editing.set(editing);
  }

  protected saved(): void {
    this.editing.set(null);
    this.changed.emit();
  }

  /** Adds or replaces the rule being edited on its Channel. */
  protected readonly saveRule = async (rule: ChannelRuleBody): Promise<void> => {
    const e = this.editing();
    if (!e || e.channel === 'new' || !e.rule) {
      return;
    }
    if (e.rule === 'new') {
      await this.api.addChannelRule(e.channel, rule);
    } else {
      await this.api.updateChannelRule(e.channel, e.rule, rule);
    }
  };

  protected async removeRule(channel: Channel, ruleId: string): Promise<void> {
    await this.act(() => this.api.removeChannelRule(channel.id, ruleId));
  }

  protected async makeDefault(channel: Channel): Promise<void> {
    await this.act(() => this.api.makeDefaultChannel(channel.id));
  }

  protected async archive(channel: Channel): Promise<void> {
    await this.act(() => this.api.archiveChannel(channel.id));
  }

  protected async restore(channel: Channel): Promise<void> {
    await this.act(() => this.api.restoreChannel(channel.id));
  }

  private async act(work: () => Promise<unknown>): Promise<void> {
    this.editing.set(null);
    if (await this.actionStatus.run(work)) {
      this.changed.emit();
    }
  }
}
