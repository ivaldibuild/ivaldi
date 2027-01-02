import { inject, Service } from '@angular/core';
import { ApiClient } from './api-client';
import { ConnectLinkedAccount, LinkedAccount, LinkedAccountStart } from './models';

/**
 * The signed-in person's own accounts at providers such as GitHub. They connect one by authorizing
 * Ivaldi there: `start` gives the page to send them to, and the callback page passes what the
 * provider sent back to `connect`.
 */
@Service()
export class LinkedAccountsApi {
  private readonly api = inject(ApiClient);

  list(): Promise<LinkedAccount[]> {
    return this.api.get('/me/linked-accounts');
  }

  start(provider: ConnectLinkedAccount['provider']): Promise<LinkedAccountStart> {
    return this.api.send('POST', '/me/linked-accounts/authorizations', { provider });
  }

  connect(body: ConnectLinkedAccount): Promise<LinkedAccount> {
    return this.api.send('POST', '/me/linked-accounts', body);
  }

  disconnect(id: string): Promise<void> {
    return this.api.send('DELETE', `/me/linked-accounts/${encodeURIComponent(id)}`);
  }
}
