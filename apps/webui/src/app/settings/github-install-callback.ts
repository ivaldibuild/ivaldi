import { Component, computed, inject, signal } from '@angular/core';
import { ActivatedRoute, ParamMap, Router, RouterLink } from '@angular/router';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { ApiError } from '../api/api-client';
import { ConnectionsApi } from '../api/connections-api';
import { Connection, InstallationChoices } from '../api/models';
import { BrowserLocation } from '../auth/browser-location';

/** Leaving for GitHub to install the App, or to authorize it where it is already installed. */
type Route = 'install' | 'authorize';

/** Why the install could not be finished, and whether starting again could help. */
interface Failure {
  message: string;
  canRestart: boolean;
}

/**
 * Where GitHub sends the person back after installing Ivaldi's GitHub App: the App's callback
 * URL, `<web app>/settings/connections/github/callback`. With "Request user authorization
 * (OAuth) during installation" on, GitHub adds `code`, `installation_id` and the `state` from
 * `POST /v1/connections/installations`. The control plane checks the state is this person's,
 * and that GitHub lets them access the installation, before connecting it.
 *
 * Someone who authorized the App where it is already installed comes back without an
 * `installation_id`: GitHub says which installations they can access, and they choose one here.
 *
 * The page sits behind sign-in, so the completion carries the person's own token; a lapsed
 * session signs in and comes back here with the query intact.
 */
@Component({
  selector: 'app-github-install-callback',
  imports: [RouterLink, HlmButtonImports, HlmSpinnerImports],
  template: `
    @if (failure(); as f) {
      <div class="flex max-w-150 flex-col gap-4">
        <h1 class="text-heading text-2xl font-bold">GitHub isn't connected</h1>
        <p class="text-foreground text-base leading-relaxed" role="alert">{{ f.message }}</p>
        @if (restartError(); as message) {
          <p class="text-destructive text-sm" role="alert">{{ message }}</p>
        }
        <div class="flex flex-wrap gap-2">
          @if (f.canRestart) {
            <button hlmBtn type="button" [disabled]="restarting()" (click)="restart(route)">
              @if (restarting()) {
                <hlm-spinner aria-hidden="true" /> Opening GitHub…
              } @else {
                Start again
              }
            </button>
          }
          <a hlmBtn variant="outline" routerLink="/settings/connections">Back to Connections</a>
        </div>
      </div>
    } @else if (choices(); as c) {
      <div class="flex max-w-150 flex-col gap-4">
        <h1 class="text-heading text-2xl font-bold">Choose a GitHub account</h1>
        @if (c.installations.length === 0) {
          <p class="text-foreground text-base leading-relaxed">
            Ivaldi's GitHub App isn't installed on any account you can access. Install it on one to
            connect it.
          </p>
        } @else {
          <p class="text-foreground text-base leading-relaxed">
            Ivaldi's GitHub App is installed on these accounts that you can access.
          </p>
          <ul class="border-border divide-border flex flex-col divide-y border">
            @for (installation of c.installations; track installation.installation_id) {
              <li class="flex items-center justify-between gap-4 px-4 py-3">
                <span class="text-heading font-semibold">{{ installation.account_name }}</span>
                @if (installation.connected) {
                  <span class="text-muted-foreground text-sm">Already connected</span>
                } @else if (installation.access === 'member') {
                  <span class="text-muted-foreground text-sm">Only its owners can connect it</span>
                } @else if (installation.access === 'unverified') {
                  <span class="text-muted-foreground text-sm">Ivaldi can't check who owns it</span>
                } @else {
                  <button
                    hlmBtn
                    size="sm"
                    type="button"
                    [attr.aria-label]="'Connect ' + installation.account_name"
                    [disabled]="connecting() !== null || restarting()"
                    (click)="connect(c, installation.installation_id)"
                  >
                    @if (connecting() === installation.installation_id) {
                      <hlm-spinner aria-hidden="true" /> Connecting…
                    } @else {
                      Connect
                    }
                  </button>
                }
              </li>
            }
          </ul>
          @if (unverified()) {
            <p class="text-foreground text-sm leading-relaxed">
              To check who owns an organisation, Ivaldi's GitHub App needs the
              <strong>Members</strong> organisation permission (read-only). Ask whoever runs Ivaldi
              to add it, and an owner of the organisation to accept it on GitHub. Then start again.
            </p>
          }
        }
        @if (restartError(); as message) {
          <p class="text-destructive text-sm" role="alert">{{ message }}</p>
        }
        <div class="flex flex-wrap gap-2">
          <button
            hlmBtn
            variant="outline"
            type="button"
            [disabled]="connecting() !== null || restarting()"
            (click)="restart('install')"
          >
            @if (restarting()) {
              <hlm-spinner aria-hidden="true" /> Opening GitHub…
            } @else {
              {{ c.installations.length === 0 ? 'Install the App' : 'Install on another account' }}
            }
          </button>
          <a hlmBtn variant="outline" routerLink="/settings/connections">Back to Connections</a>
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
export class GitHubInstallCallback {
  private readonly api = inject(ConnectionsApi);
  private readonly router = inject(Router);
  private readonly location = inject(BrowserLocation);

  protected readonly failure = signal<Failure | null>(null);
  protected readonly restarting = signal(false);
  protected readonly restartError = signal<string | null>(null);

  /** What the person can connect, when the App was already installed. */
  protected readonly choices = signal<InstallationChoices | null>(null);
  /** Whether GitHub kept Ivaldi from checking who owns an account the person could connect. */
  protected readonly unverified = computed(() =>
    this.choices()?.installations.some((i) => !i.connected && i.access === 'unverified'),
  );
  /** The installation being connected. */
  protected readonly connecting = signal<string | null>(null);

  /** How the person left for GitHub, which starting again repeats. */
  protected readonly route: Route;

  constructor() {
    const query = inject(ActivatedRoute).snapshot.queryParamMap;
    this.route = routeOf(query);
    void this.complete(query);
  }

  protected async restart(route: Route): Promise<void> {
    this.restarting.set(true);
    this.restartError.set(null);
    try {
      const start = await this.api.startInstallation('github');
      this.location.assign(route === 'install' ? start.url : start.authorize_url);
    } catch (e) {
      this.restarting.set(false);
      this.restartError.set(e instanceof ApiError ? e.message : 'Something went wrong. Try again.');
    }
  }

  protected async connect(choices: InstallationChoices, installationId: string): Promise<void> {
    this.connecting.set(installationId);
    try {
      await this.finish(
        await this.api.connectInstallation({
          provider: 'github',
          proof: choices.proof,
          installation_id: installationId,
        }),
      );
    } catch (e) {
      this.connecting.set(null);
      this.failure.set(refused(e));
    }
  }

  private async complete(query: ParamMap): Promise<void> {
    const failure = missing(query);
    if (failure) {
      this.failure.set(failure);
      return;
    }
    const returned = {
      provider: 'github' as const,
      state: query.get('state')!,
      code: query.get('code')!,
    };
    const installationId = query.get('installation_id');
    try {
      if (installationId) {
        await this.finish(
          await this.api.completeInstallation({ ...returned, installation_id: installationId }),
        );
      } else {
        this.choices.set(await this.api.listInstallations(returned));
      }
    } catch (e) {
      this.failure.set(refused(e));
    }
  }

  private async finish(connection: Connection): Promise<void> {
    // Replacing the URL keeps the single-use code out of the address bar and history.
    await this.router.navigate(['/settings/connections'], {
      queryParams: {
        connected: connection.external_account_name ?? connection.external_account_id,
      },
      replaceUrl: true,
    });
  }
}

/**
 * GitHub names the installation when it returns from an install, so a return with a `code` alone
 * is from authorizing. Without either, the install is the safer guess: it works for everyone.
 */
function routeOf(query: ParamMap): Route {
  return query.get('code') && !query.get('installation_id') ? 'authorize' : 'install';
}

/** Explains a callback that lacks what the control plane needs, or null when it has it all. */
function missing(query: ParamMap): Failure | null {
  const error = query.get('error');
  if (error) {
    return {
      message:
        error === 'access_denied'
          ? 'The install was cancelled on GitHub.'
          : `GitHub stopped the install (${error}).`,
      canRestart: true,
    };
  }
  if (!query.get('state')) {
    return {
      message:
        'This install was not started from Ivaldi, so Ivaldi cannot tell who it is for. If the App is already installed on the account, start again from Ivaldi to connect it.',
      canRestart: true,
    };
  }
  if (!query.get('code')) {
    return {
      message:
        'GitHub did not confirm who installed the App. Ask whoever runs Ivaldi to turn on "Request user authorization (OAuth) during installation" for its GitHub App.',
      canRestart: false,
    };
  }
  return null;
}

function refused(e: unknown): Failure {
  if (e instanceof ApiError && e.status === 409) {
    return {
      message:
        'This GitHub account is already connected, to this Organisation or another. An account can be connected to one Organisation at a time.',
      canRestart: false,
    };
  }
  return {
    message: e instanceof ApiError ? e.message : 'Something went wrong. Try again.',
    canRestart: !(e instanceof ApiError && e.status === 403),
  };
}
