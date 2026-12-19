import { Component, computed, input, linkedSignal, output, signal } from '@angular/core';
import { form, FormField, submit, validate } from '@angular/forms/signals';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { Artifact, ChannelRule, ChannelRuleBody } from '../../api/models';
import { RequestStatus } from '../../shared/request-status';
import {
  describeRange,
  rangeProblem,
  refsProblem,
  regexProblem,
  ruleBody,
  RuleFields,
  ruleFields,
  ruleKinds,
  tryRule,
} from './channel-rules';

let nextId = 0;

/**
 * Adds or changes one Channel rule: a version range or pattern, or the Git refs Builds come from,
 * for the whole Release or one artifact. The person can try a version or a ref against it before
 * saving. Saving hands the rule to `save`, which either keeps it in a new Channel's draft or sends
 * it to the control plane.
 */
@Component({
  selector: 'app-rule-form',
  imports: [
    FormField,
    HlmAlertImports,
    HlmButtonImports,
    HlmFieldImports,
    HlmInputImports,
    HlmSpinnerImports,
  ],
  templateUrl: './rule-form.html',
})
export class RuleForm {
  /** The rule to change; without one, the form adds a rule. */
  readonly rule = input<ChannelRule | ChannelRuleBody | null>(null);
  /** The Application's artifacts a rule may check: active ones, and the rule's own. */
  readonly artifacts = input.required<Artifact[]>();
  /** Keeps the rule; a failure's message shows in the form. */
  readonly save = input.required<(rule: ChannelRuleBody) => Promise<unknown>>();

  readonly done = output<void>();
  readonly cancelled = output<void>();

  /** Prefixes the form's element IDs, as several rule forms can be on a page. */
  protected readonly uid = `rule-${nextId++}`;
  protected readonly kinds = ruleKinds;
  protected readonly status = new RequestStatus();

  private readonly model = linkedSignal<RuleFields>(() => ruleFields(this.rule()));

  protected readonly fields = form(this.model, (path) => {
    validate(path.range, ({ value }) =>
      this.applies('version', 'range') ? this.error('range', rangeProblem(value())) : null,
    );
    validate(path.pattern, ({ value }) =>
      this.applies('version', 'pattern') ? this.error('pattern', regexProblem(value())) : null,
    );
    validate(path.pre_release_pattern, ({ value }) =>
      this.applies('version', 'range') && this.model().pre_release === 'custom'
        ? this.error('pre_release', regexProblem(value()))
        : null,
    );
    validate(path.refs, ({ value }) =>
      this.model().kind === 'git_ref' ? this.error('refs', refsProblem(value())) : null,
    );
  });

  private applies(kind: RuleFields['kind'], match: RuleFields['version_match']): boolean {
    const m = this.model();
    return m.kind === kind && m.version_match === match;
  }

  private error(kind: string, message: string | null) {
    return message ? { kind, message } : null;
  }

  /** What the rule checks, by its kind: the Release or every Build, or one artifact's Build. */
  protected readonly subjects = computed(() => {
    const version = this.model().kind === 'version';
    return [
      { id: '', label: version ? 'The Release’s version' : 'Every Build in the Release' },
      ...this.artifacts().map((a) => ({
        id: a.id,
        label: version ? `The ${a.name} Build’s version` : `The ${a.name} Build`,
      })),
    ];
  });

  /** The range in words, under the range field. */
  protected readonly rangeMeaning = computed(() => {
    const meaning = describeRange(this.model().range);
    return meaning ? `Admits versions ${meaning}.` : null;
  });

  /** A version or ref to try the rule on. */
  protected readonly sample = signal('');
  protected readonly trial = computed(() => tryRule(this.model(), this.sample()));
  protected readonly sampleLabel = computed(() =>
    this.model().kind === 'git_ref' ? 'Try a ref' : 'Try a version',
  );
  protected readonly samplePlaceholder = computed(() => {
    const m = this.model();
    if (m.kind === 'git_ref') {
      return 'refs/heads/main';
    }
    return m.version_match === 'pattern' ? 'build-1042' : '2.4.0';
  });

  protected async submit(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      if (await this.status.run(() => this.save()(ruleBody(this.model())))) {
        this.done.emit();
      }
      return undefined;
    });
  }
}
