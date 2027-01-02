import { Component, computed, inject, signal } from '@angular/core';
import { ActivatedRoute } from '@angular/router';
import { HlmAlertImports } from '@spartan-ng/helm/alert';
import { HlmButtonImports } from '@spartan-ng/helm/button';
import { HlmSpinnerImports } from '@spartan-ng/helm/spinner';
import { CurrentUser } from '../api/current-user';
import { LinkedAccountsApi } from '../api/linked-accounts-api';
import { LinkedAccount } from '../api/models';
import { PageHeader } from '../delivery/page-header';
import { formatDay } from '../shared/dates';
import { RequestStatus } from '../shared/request-status';
import { StartGitHub } from './start-github';

/**
 * The signed-in person's own profile, opened from their menu at the foot of the sidebar: who they
 * are in the Organisation, and the GitHub account they connected so Ivaldi recognises them there.
 */
@Component({
  selector: 'app-profile-page',
  imports: [PageHeader, HlmAlertImports, HlmButtonImports, HlmSpinnerImports],
  providers: [StartGitHub],
  templateUrl: './profile-page.html',
})
export class ProfilePage {
  private readonly api = inject(LinkedAccountsApi);
  protected readonly user = inject(CurrentUser);
  protected readonly gitHub = inject(StartGitHub);

  private readonly accounts = signal<LinkedAccount[]>([]);
  protected readonly gitHubAccounts = computed(() =>
    this.accounts().filter((a) => a.provider === 'github'),
  );
  protected readonly status = new RequestStatus();
  protected readonly removal = new RequestStatus();
  protected readonly formatDay = formatDay;

  /** Set when the callback page has just connected an account. */
  protected readonly justConnected = signal(
    inject(ActivatedRoute).snapshot.queryParamMap.get('connected') === 'github',
  );

  constructor() {
    void this.status.run(async () => this.accounts.set(await this.api.list()), 'loading');
  }

  protected async disconnect(account: LinkedAccount): Promise<void> {
    if (await this.removal.run(() => this.api.disconnect(account.id))) {
      this.justConnected.set(false);
      this.accounts.update((all) => all.filter((a) => a.id !== account.id));
    }
  }
}
