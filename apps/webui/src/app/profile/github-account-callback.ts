import { Component, inject, signal } from '@angular/core';
import { ActivatedRoute, ParamMap, Router, RouterLink } from '@angular/router';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { LinkedAccountsApi } from '../api/linked-accounts-api';
import { StartGitHub } from './start-github';

/**
 * Where GitHub sends a person back after they said which account is theirs, with a `code` and the
 * `state` the flow started with. The control plane checks that the state is this person's own and
 * asks GitHub whose account it is; then this goes back to the profile.
 */
@Component({
  selector: 'app-github-account-callback',
  imports: [RouterLink, HlmButtonImports, HlmSpinnerImports],
  providers: [StartGitHub],
  template: `
    @if (failure(); as message) {
      <div class="flex max-w-150 flex-col gap-4">
        <h1 class="text-heading text-2xl font-bold">Your GitHub account isn't connected</h1>
        <p class="text-foreground text-base leading-relaxed" role="alert">{{ message }}</p>
        @if (gitHub.error(); as startError) {
          <p class="text-destructive text-sm" role="alert">{{ startError }}</p>
        }
        <div class="flex flex-wrap gap-2">
          <button hlmBtn type="button" [disabled]="gitHub.starting()" (click)="gitHub.start()">
            @if (gitHub.starting()) {
              <hlm-spinner aria-hidden="true" /> Opening GitHub…
            } @else {
              Try again
            }
          </button>
          <a hlmBtn variant="outline" routerLink="/profile">Back to your profile</a>
        </div>
      </div>
    } @else {
      <p class="text-muted-foreground flex items-center gap-3 text-sm" role="status">
        <hlm-spinner aria-hidden="true" />
        Connecting your GitHub account…
      </p>
    }
  `,
})
export class GitHubAccountCallback {
  private readonly api = inject(LinkedAccountsApi);
  private readonly router = inject(Router);
  protected readonly gitHub = inject(StartGitHub);

  protected readonly failure = signal<string | null>(null);

  constructor() {
    void this.complete(inject(ActivatedRoute).snapshot.queryParamMap);
  }

  private async complete(query: ParamMap): Promise<void> {
    const code = query.get('code');
    if (!code) {
      const error = query.get('error');
      this.failure.set(
        error === 'access_denied'
          ? 'You cancelled on GitHub.'
          : `GitHub didn't say which account is yours${error ? ` (${error})` : ''}.`,
      );
      return;
    }
    try {
      await this.api.connect({ provider: 'github', state: query.get('state')!, code });
    } catch (e) {
      this.failure.set(
        e instanceof ApiError && e.status === 409
          ? `${e.message} To use another GitHub account, try again and choose it there.`
          : e instanceof ApiError
            ? e.message
            : 'Something went wrong. Try again.',
      );
      return;
    }
    // Replacing the URL keeps the single-use code out of the address bar and history.
    await this.router.navigate(['/profile'], {
      queryParams: { connected: 'github' },
      replaceUrl: true,
    });
  }
}
