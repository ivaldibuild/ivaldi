import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { Component, signal } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { CurrentUser } from '../api/current-user';
import { API_BASE_URL } from '../api-base-url';
import { BrowserLocation } from '../auth/browser-location';
import { GitHubAccountCallback } from './github-account-callback';
import { ProfilePage } from './profile-page';
import { returningWithAccount } from './returning-with-account';

const v1 = 'https://cp.test/v1';
const ok = <T>(data: T) => ({ status: 'success', data });
const callback = '/settings/connections/github/callback';

const ada = {
  id: 'lac_1',
  organization_id: 'org_1',
  principal_id: 'prn_ada',
  provider: 'github',
  host: 'github.com',
  external_user_id: '42',
  username: 'ada-l',
  created_at: '2026-12-08T10:00:00Z',
};

@Component({ template: 'install callback' })
class InstallCallback {}

describe('the profile and its GitHub account', () => {
  let http: HttpTestingController;
  let harness: RouterTestingHarness;
  let assign: ReturnType<typeof vi.fn>;

  async function open(url: string): Promise<HTMLElement> {
    assign = vi.fn();
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(),
        provideHttpClientTesting(),
        { provide: API_BASE_URL, useValue: 'https://cp.test' },
        { provide: BrowserLocation, useValue: { host: 'app.test', assign } },
        provideRouter([
          { path: 'profile', component: ProfilePage },
          {
            path: callback.slice(1),
            canMatch: [returningWithAccount],
            component: GitHubAccountCallback,
          },
          { path: callback.slice(1), component: InstallCallback },
        ]),
        {
          provide: CurrentUser,
          useValue: {
            organization: signal({ display_name: 'Northwind' }),
            displayName: signal('Ada Lovelace'),
            email: signal('ada@example.com'),
            roleLabel: signal('Member'),
          },
        },
      ],
    });
    http = TestBed.inject(HttpTestingController);
    harness = await RouterTestingHarness.create(url);
    await settle();
    return harness.fixture.nativeElement as HTMLElement;
  }

  async function settle(): Promise<void> {
    for (let i = 0; i < 3; i++) {
      await new Promise((resolve) => setTimeout(resolve));
      harness.fixture.detectChanges();
    }
  }

  async function click(el: HTMLElement, label: string): Promise<void> {
    [...el.querySelectorAll('button')].find((b) => b.textContent?.includes(label))!.click();
    await settle();
  }

  afterEach(() => http.verify());

  it('sends the person to GitHub to connect their account', async () => {
    const el = await open('/profile');
    http.expectOne(`${v1}/me/linked-accounts`).flush(ok([]));
    await settle();
    expect(el.textContent).toContain('Not connected');

    await click(el, 'Connect GitHub');
    const start = http.expectOne(`${v1}/me/linked-accounts/authorizations`);
    expect(start.request.body).toEqual({ provider: 'github' });
    start.flush(ok({ url: 'https://gh.test/authorize', expires_at: '' }));
    await settle();
    expect(assign).toHaveBeenCalledWith('https://gh.test/authorize');
  });

  it('says when GitHub is not set up', async () => {
    const el = await open('/profile');
    http.expectOne(`${v1}/me/linked-accounts`).flush(ok([]));
    await settle();
    await click(el, 'Connect GitHub');
    http
      .expectOne(`${v1}/me/linked-accounts/authorizations`)
      .flush({ detail: 'not set up' }, { status: 422, statusText: 'Unprocessable Entity' });
    await settle();
    expect(el.querySelector('[role=alert]')?.textContent).toContain("GitHub isn't set up");
  });

  it('disconnects the account', async () => {
    const el = await open('/profile');
    http.expectOne(`${v1}/me/linked-accounts`).flush(ok([ada]));
    await settle();
    expect(el.textContent).toContain('ada-l');

    await click(el, 'Disconnect');
    const request = http.expectOne(`${v1}/me/linked-accounts/lac_1`);
    expect(request.request.method).toBe('DELETE');
    request.flush(null, { status: 204, statusText: 'No Content' });
    await settle();
    expect(el.textContent).toContain('Not connected');
  });

  it('connects the account GitHub returns with, and drops the code from the URL', async () => {
    const el = await open(`${callback}?code=C&state=account.S`);
    const request = http.expectOne(`${v1}/me/linked-accounts`);
    expect(request.request.body).toEqual({ provider: 'github', state: 'account.S', code: 'C' });
    request.flush(ok(ada), { status: 201, statusText: 'Created' });
    await settle();

    expect(TestBed.inject(Router).url).toBe('/profile?connected=github');
    http.expectOne(`${v1}/me/linked-accounts`).flush(ok([ada]));
    await settle();
    expect(el.querySelector('[role=status]')?.textContent).toContain('recognises ada-l as you');
  });

  it("explains why an account can't be connected", async () => {
    const el = await open(`${callback}?code=C&state=account.S`);
    http
      .expectOne(`${v1}/me/linked-accounts`)
      .flush(
        { detail: 'this account already belongs to someone else in the organization' },
        { status: 409, statusText: 'Conflict' },
      );
    await settle();
    expect(el.textContent).toContain('This account already belongs to someone else');
    await click(el, 'Try again');
    http
      .expectOne(`${v1}/me/linked-accounts/authorizations`)
      .flush(ok({ url: 'https://gh.test/authorize', expires_at: '' }));
    await settle();
    expect(assign).toHaveBeenCalledWith('https://gh.test/authorize');
  });

  it('says when the person cancelled on GitHub', async () => {
    const el = await open(`${callback}?error=access_denied&state=account.S`);
    expect(el.textContent).toContain('You cancelled on GitHub.');
  });

  it("leaves an install's return to the install page", async () => {
    const el = await open(`${callback}?code=C&installation_id=42&state=S`);
    expect(el.textContent).toContain('install callback');
  });
});
