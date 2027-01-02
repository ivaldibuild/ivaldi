import { inject, Service, signal } from '@angular/core';
import { ApiError } from '../api/api-client';
import { LinkedAccountsApi } from '../api/linked-accounts-api';
import { BrowserLocation } from '../auth/browser-location';

/** Sends the signed-in person to GitHub to say which account is theirs. */
@Service()
export class StartGitHub {
  private readonly api = inject(LinkedAccountsApi);
  private readonly location = inject(BrowserLocation);

  /** True from the click until the browser leaves for GitHub. */
  readonly starting = signal(false);
  readonly error = signal<string | null>(null);

  async start(): Promise<void> {
    this.starting.set(true);
    this.error.set(null);
    try {
      this.location.assign((await this.api.start('github')).url);
    } catch (e) {
      this.starting.set(false);
      this.error.set(
        e instanceof ApiError && e.status === 422
          ? "GitHub isn't set up for this Ivaldi installation yet. Ask whoever runs Ivaldi to configure its GitHub App."
          : e instanceof ApiError
            ? e.message
            : 'Something went wrong. Try again.',
      );
    }
  }
}
