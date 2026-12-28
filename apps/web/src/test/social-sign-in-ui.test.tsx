import { StrictMode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { NextIntlClientProvider, type AbstractIntlMessages } from 'next-intl';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { ConnectedAccountsPanel } from '@/features/auth/components/connected-accounts-panel';
import { LoginForm } from '@/features/auth/components/login-form';
import { SsoCallback, type SsoCallbackProps } from '@/features/auth/components/sso-callback';
import { ApiErrorCode, type ApiErrorCodeValue } from '@/http/codes';
import { ApiError } from '@/http/request';
import { messages } from '@/i18n/modules';

const auth = vi.hoisted(() => ({
  listSsoProviders: vi.fn(),
  startSsoOidc: vi.fn(),
  callbackSsoOidc: vi.fn(),
  getPasskeyStatus: vi.fn(),
  listIdentities: vi.fn(),
  startIdentityConnection: vi.fn(),
  connectIdentity: vi.fn(),
  disconnectIdentity: vi.fn(),
}));
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
const replace = vi.hoisted(() => vi.fn());

vi.mock('@/features/auth/services/auth-service', () => ({ authService: auth }));
vi.mock('sonner', () => ({ toast }));
vi.mock('next/navigation', () => ({
  useRouter: () => ({ replace }),
  useSearchParams: () => new URLSearchParams('returnUrl=/console/reports'),
}));

const google = { slug: 'google', name: 'Google', kind: 'google' };
const github = { slug: 'github', name: 'GitHub', kind: 'github' };
const microsoft = { slug: 'microsoft', name: 'Microsoft', kind: 'microsoft' };
const identity = {
  id: 9,
  provider: 'google',
  provider_name: 'Google',
  provider_kind: 'google',
  available: true,
  label: 'a***@gmail.com',
  created_at: '2026-12-27T10:00:00Z',
  last_used_at: null,
};
const failure = (status: number, code: ApiErrorCodeValue) =>
  new ApiError('raw detail', code, status);

function renderWithClient(children: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <StrictMode>
      <NextIntlClientProvider locale="en-US" messages={messages as unknown as AbstractIntlMessages}>
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      </NextIntlClientProvider>
    </StrictMode>
  );
}

beforeEach(() => {
  for (const mock of [...Object.values(auth), ...Object.values(toast), replace]) mock.mockReset();
  auth.getPasskeyStatus.mockResolvedValue({ enabled: false });
  auth.listSsoProviders.mockResolvedValue([google, github, microsoft]);
  auth.listIdentities.mockResolvedValue([identity]);
});

describe('provider buttons', () => {
  it('names every provider and starts the flow with the requested page', async () => {
    auth.startSsoOidc.mockReturnValue(new Promise(() => undefined));
    renderWithClient(<LoginForm />);

    for (const name of ['Google', 'GitHub', 'Microsoft']) {
      const button = await screen.findByRole('button', { name: `Sign in with ${name}` });
      expect(button.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
    }
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with GitHub' }));
    await waitFor(() =>
      expect(auth.startSsoOidc).toHaveBeenCalledWith({
        provider: 'github',
        return_url: '/console/reports',
      })
    );
  });
});

describe('return from the provider', () => {
  const callback = (props: Partial<SsoCallbackProps> = {}) =>
    renderWithClient(
      <SsoCallback
        purpose="sign_in"
        returnUrl="/console/reports"
        code="the-code"
        state="the-state"
        providerError={null}
        {...props}
      />
    );

  it('redeems the code once, removes it from the address, and continues', async () => {
    window.history.replaceState(null, '', '/auth/sso/callback?code=the-code&state=the-state');
    auth.callbackSsoOidc.mockResolvedValueOnce({ user: {} });
    callback();

    await waitFor(() => expect(replace).toHaveBeenCalledWith('/console/reports'));
    expect(auth.callbackSsoOidc).toHaveBeenCalledTimes(1);
    expect(auth.callbackSsoOidc).toHaveBeenCalledWith({ code: 'the-code', state: 'the-state' });
    expect(window.location.search).toBe('');
  });

  it('asks for the second factor', async () => {
    auth.callbackSsoOidc.mockResolvedValueOnce({
      mfa_required: true,
      challenge_token: 'challenge',
      challenge_expires_in: 300,
      method: 'totp',
    });
    callback();
    expect(await screen.findByLabelText(/verification or recovery code/i)).toBeInTheDocument();
    expect(replace).not.toHaveBeenCalled();
  });

  it('explains a cancelled, refused, or foreign flow without calling the API', async () => {
    const cases: [Partial<SsoCallbackProps>, RegExp][] = [
      [{ providerError: 'access_denied', code: null }, /you cancelled the request/i],
      [{ providerError: '<b>server_error</b>', code: null }, /could not complete the request/i],
      [{ purpose: null }, /started in another browser/i],
      [{ code: null }, /started in another browser/i],
    ];
    for (const [props, text] of cases) {
      const view = callback(props);
      expect(await screen.findByRole('alert')).toHaveTextContent(text);
      expect(screen.getByRole('link', { name: 'Back to sign in' })).toHaveAttribute(
        'href',
        '/login'
      );
      view.unmount();
    }
    expect(auth.callbackSsoOidc).not.toHaveBeenCalled();
  });

  it('tells the owner of an existing account to connect it, without raw detail', async () => {
    auth.callbackSsoOidc.mockRejectedValueOnce(failure(409, ApiErrorCode.AUTH_SSO_LINK_REQUIRED));
    callback();
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/sign in another way and connect it/i);
    expect(alert).not.toHaveTextContent('raw detail');
  });

  it('returns to the security settings after connecting and after a refusal', async () => {
    auth.connectIdentity.mockResolvedValueOnce(identity);
    const connected = callback({ purpose: 'connect', returnUrl: null });
    await waitFor(() => expect(replace).toHaveBeenCalledWith('/console/settings?tab=security'));
    expect(auth.callbackSsoOidc).not.toHaveBeenCalled();
    connected.unmount();

    auth.connectIdentity.mockRejectedValueOnce(
      failure(409, ApiErrorCode.AUTH_IDENTITY_ALREADY_LINKED)
    );
    callback({ purpose: 'connect', returnUrl: null });
    expect(await screen.findByRole('alert')).toHaveTextContent(/connected to another account/i);
    expect(screen.getByRole('link', { name: 'Back to settings' })).toBeInTheDocument();
  });
});

describe('connected accounts', () => {
  it('lists accounts and offers only the providers that are not connected', async () => {
    renderWithClient(<ConnectedAccountsPanel />);
    expect(await screen.findByText('a***@gmail.com')).toBeInTheDocument();
    expect(await screen.findByRole('button', { name: 'Connect GitHub' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Connect Microsoft' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Connect Google' })).not.toBeInTheDocument();
  });

  it('is absent when nothing is offered or connected', async () => {
    auth.listSsoProviders.mockResolvedValue([]);
    auth.listIdentities.mockResolvedValue([]);
    renderWithClient(<ConnectedAccountsPanel />);
    await waitFor(() => expect(auth.listIdentities).toHaveBeenCalled());
    expect(screen.queryByText('Connected accounts')).not.toBeInTheDocument();
  });

  it('explains why the last way in stays, then disconnects', async () => {
    auth.disconnectIdentity
      .mockRejectedValueOnce(failure(409, ApiErrorCode.AUTH_LAST_SIGN_IN_METHOD))
      .mockResolvedValueOnce(undefined);
    renderWithClient(<ConnectedAccountsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Disconnect Google' }));
    const confirm = within(await screen.findByRole('dialog')).getByRole('button', {
      name: 'Disconnect',
    });
    fireEvent.click(confirm);
    await waitFor(() =>
      expect(toast.error).toHaveBeenCalledWith(expect.stringMatching(/only way to sign in/i))
    );
    await waitFor(() => expect(confirm).toBeEnabled());
    fireEvent.click(confirm);
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Account disconnected'));
    expect(auth.disconnectIdentity).toHaveBeenCalledWith(9);
  });
});
