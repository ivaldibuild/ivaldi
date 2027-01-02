import { inject } from '@angular/core';
import { CanMatchFn, Router } from '@angular/router';

/**
 * Whether GitHub is returning someone who connected their own account. The GitHub App has one
 * callback address in the web app, which also finishes installs; the control plane starts the
 * `state` of this flow with `account.` to tell the two apart.
 */
export const returningWithAccount: CanMatchFn = () => {
  const state = inject(Router).currentNavigation()?.extractedUrl.queryParams['state'];
  return typeof state === 'string' && state.startsWith('account.');
};
