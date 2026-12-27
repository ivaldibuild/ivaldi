import { Component, computed, inject, input, linkedSignal, output } from '@angular/core';
import {
  form,
  FormField,
  maxLength,
  pattern,
  required,
  submit,
  validate,
} from '@angular/forms/signals';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmFieldImports } from '@spartan-ng/helm/field';
import { HlmInputImports } from '@spartan-ng/helm/input';
import { RequestStatus } from '../shared/request-status';
import { shortDuration } from './session-words';
import { SandboxProfile, SandboxProfileInput, SessionsApi } from './sessions-api';

const wholeNumber = /^\d*$/;
const image = 'ghcr.io/ivaldibuild/ivaldi-sandbox-opencode';

/** Adds a Sandbox Profile, or changes one. */
@Component({
  selector: 'app-profile-form',
  imports: [FormField, HlmButtonImports, HlmFieldImports, HlmInputImports],
  templateUrl: './profile-form.html',
})
export class ProfileForm {
  private readonly api = inject(SessionsApi);

  readonly projectId = input.required<string>();
  /** The profile to change; a new one is added without it. */
  readonly existing = input<SandboxProfile | null>(null);
  readonly saved = output<SandboxProfile>();
  readonly cancelled = output();

  protected readonly image = image;
  protected readonly headingId = computed(() => `profile-form-${this.existing()?.id ?? 'new'}`);
  private readonly model = linkedSignal(() => fieldsOf(this.existing()));
  protected readonly fields = form(this.model, (path) => {
    required(path.name, { message: 'Name the profile, such as Default.' });
    maxLength(path.name, 255, { message: 'Use at most 255 characters.' });
    required(path.base, { message: 'Give the image that sandboxes start from.' });
    maxLength(path.base, 1024, { message: 'Use at most 1,024 characters.' });
    for (const size of [path.cpus, path.memory, path.disk]) {
      pattern(size, wholeNumber, { message: 'Use a whole number.' });
    }
    pattern(path.maxDuration, /^(\d+h)?(\d+m)?(\d+s)?$/, {
      message: 'Write it like 4h or 1h30m, up to 24h.',
    });
    validate(path.egress, ({ value }) => {
      const wrong = lines(value()).find((host) => !/^[a-z0-9.-]+$/i.test(host));
      return wrong
        ? { kind: 'host', message: `“${wrong}” is not a host name. Leave out https:// and paths.` }
        : undefined;
    });
  });
  protected readonly request = new RequestStatus();

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    await submit(this.fields, async () => {
      const existing = this.existing();
      const input = inputOf(this.model());
      let done: SandboxProfile | undefined;
      await this.request.run(async () => {
        done = existing
          ? await this.api.updateProfile(existing.id, input)
          : await this.api.createProfile(this.projectId(), input);
      });
      if (done) {
        this.saved.emit(done);
      }
      return undefined;
    });
  }
}

function fieldsOf(profile: SandboxProfile | null) {
  const size = (value: number | undefined, unit: number) => (value ? String(value / unit) : '');
  return {
    name: profile?.name ?? '',
    base: profile?.base ?? '',
    setup: (profile?.setup ?? []).join('\n'),
    egress: (profile?.egress ?? []).join('\n'),
    cpus: size(profile?.resources.cpu_millis, 1000),
    memory: size(profile?.resources.memory_mib, 1024),
    disk: size(profile?.resources.disk_gib, 1),
    maxDuration: profile ? shortDuration(profile.max_duration) : '4h',
  };
}

function inputOf(fields: ReturnType<typeof fieldsOf>): SandboxProfileInput {
  return {
    name: fields.name.trim(),
    base: fields.base.trim(),
    setup: lines(fields.setup),
    egress: lines(fields.egress),
    resources: {
      cpu_millis: Number(fields.cpus) * 1000,
      memory_mib: Number(fields.memory) * 1024,
      disk_gib: Number(fields.disk),
    },
    max_duration: fields.maxDuration.trim() || '4h',
  };
}

function lines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
}
