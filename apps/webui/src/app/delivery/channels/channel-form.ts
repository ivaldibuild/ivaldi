import { Component, computed, inject, input, linkedSignal, output, signal } from '@angular/core';
import { form, FormField, submit, validate } from '@angular/forms/signals';
import { RouterLink } from '@angular/router';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { Artifact, Channel, ChannelRuleBody, Lifecycle } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import { DeliveryApi, slugify } from '../delivery-api';
import { describeRule } from './channel-rules';
import { RuleForm } from './rule-form';

interface ChannelFields {
  display_name: string;
  slug: string;
  description: string;
  lifecycle_id: string;
}

const slugPattern = /^[a-z0-9]+(-[a-z0-9]+)*$/;
const maxSlug = 63;
const maxDisplayName = 255;
/** As many rules as the control plane keeps on one Channel. */
export const maxChannelRules = 20;

let nextId = 0;

/**
 * Adds a Channel to an Application, with the Lifecycle it follows and the rules Releases must meet
 * to join it, or changes a Channel's name, address, description, and Lifecycle. An existing
 * Channel's rules are changed one at a time from the Channel list instead.
 */
@Component({
  selector: 'app-channel-form',
  imports: [
    FormField,
    RouterLink,
    RuleForm,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  templateUrl: './channel-form.html',
})
export class ChannelForm {
  private readonly api = inject(DeliveryApi);

  readonly applicationId = input.required<string>();
  /** The Channel to change; without one, the form adds a Channel. */
  readonly channel = input<Channel | null>(null);
  /** The Workspace's active Lifecycles. */
  readonly lifecycles = input.required<Lifecycle[]>();
  /** The Application's active artifacts, which a new Channel's rules may check. */
  readonly artifacts = input.required<Artifact[]>();
  /** The Lifecycle a new Channel starts on, such as the default Channel's. */
  readonly suggestedLifecycleId = input('');

  readonly saved = output<Channel>();
  readonly cancelled = output<void>();

  protected readonly uid = `channel-form-${nextId++}`;
  protected readonly status = new RequestStatus();
  protected readonly maxRules = maxChannelRules;

  private readonly model = linkedSignal<ChannelFields>(() => {
    const channel = this.channel();
    if (channel) {
      return {
        display_name: channel.display_name,
        slug: channel.slug,
        description: channel.description ?? '',
        lifecycle_id: channel.lifecycle_id,
      };
    }
    const suggested = this.suggestedLifecycleId();
    const lifecycles = this.lifecycles();
    const lifecycle_id = lifecycles.some((l) => l.id === suggested)
      ? suggested
      : lifecycles.length === 1
        ? lifecycles[0].id
        : '';
    return { display_name: '', slug: '', description: '', lifecycle_id };
  });

  protected readonly fields = form(this.model, (path) => {
    validate(path.display_name, ({ value }) => {
      const name = value().trim();
      if (name.length < 3) {
        return { kind: 'name', message: 'Name the Channel, such as Mainline or Hotfix.' };
      }
      return name.length > maxDisplayName
        ? { kind: 'name', message: `Use at most ${maxDisplayName} characters.` }
        : null;
    });
    validate(path.slug, ({ value }) => {
      const slug = value().trim();
      if (slug === '' && !this.channel()) {
        return null;
      }
      return slug.length > maxSlug || !slugPattern.test(slug)
        ? {
            kind: 'slug',
            message: `Use lowercase letters, digits, and single hyphens, at most ${maxSlug} characters.`,
          }
        : null;
    });
    validate(path.lifecycle_id, ({ value }) =>
      value() ? null : { kind: 'lifecycle', message: 'Choose the Lifecycle its Releases follow.' },
    );
  });

  /** The Lifecycles to choose from: active ones, and the Channel's own if it isn't. */
  protected readonly lifecycleChoices = computed(() => {
    const own = this.channel()?.lifecycle_id;
    const active = this.lifecycles();
    return own && !active.some((l) => l.id === own)
      ? [...active, { id: own, display_name: 'Its current Lifecycle (archived)' }]
      : active;
  });

  /** The chosen Lifecycle's phases, in order, under the field. */
  protected readonly phases = computed(() => {
    const lifecycle = this.lifecycles().find((l) => l.id === this.model().lifecycle_id);
    return lifecycle
      ? [...lifecycle.phases]
          .sort((a, b) => a.position - b.position)
          .map((p) => p.name)
          .join(' → ')
      : '';
  });

  protected readonly slugPlaceholder = computed(
    () => slugify(this.model().display_name) || 'mainline',
  );

  // A new Channel's rules, kept here until it is added.
  protected readonly rules = signal<ChannelRuleBody[]>([]);
  /** The index of the draft rule being changed, 'new' while adding one, or null. */
  protected readonly editingRule = signal<number | 'new' | null>(null);
  protected readonly ruleRows = computed(() =>
    this.rules().map((rule) => describeRule(rule, this.artifacts())),
  );

  /** Keeps the rule being added or changed in the draft. */
  protected readonly keepRule = async (rule: ChannelRuleBody) => {
    const index = this.editingRule();
    this.rules.update((rules) =>
      index === 'new' ? [...rules, rule] : rules.map((r, i) => (i === index ? rule : r)),
    );
  };

  protected removeRule(index: number): void {
    this.rules.update((rules) => rules.filter((_, i) => i !== index));
    this.editingRule.set(null);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const { display_name, slug, description, lifecycle_id } = this.model();
      const channel = this.channel();
      let result: Channel | null = null;
      const done = await this.status.run(async () => {
        if (!channel) {
          result = await this.api.createChannel(this.applicationId(), {
            display_name: display_name.trim(),
            ...(slug.trim() ? { slug: slug.trim() } : {}),
            ...(description.trim() ? { description: description.trim() } : {}),
            lifecycle_id,
            rules: this.rules(),
          });
          return;
        }
        result = channel;
        const changes: Parameters<DeliveryApi['updateChannel']>[1] = {};
        if (display_name.trim() !== channel.display_name) {
          changes.display_name = display_name.trim();
        }
        if (slug.trim() !== channel.slug) {
          changes.slug = slug.trim();
        }
        if (description.trim() !== (channel.description ?? '')) {
          changes.description = description.trim();
        }
        if (Object.keys(changes).length > 0) {
          result = await this.api.updateChannel(channel.id, changes);
        }
        if (lifecycle_id !== channel.lifecycle_id) {
          result = await this.api.setChannelLifecycle(channel.id, lifecycle_id);
        }
      });
      if (done && result) {
        this.saved.emit(result);
      }
      return undefined;
    });
  }
}
