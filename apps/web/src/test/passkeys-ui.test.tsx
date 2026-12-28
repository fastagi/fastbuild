import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider, type AbstractIntlMessages } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { LoginForm } from '@/features/auth/components/login-form';
import { PasskeysPanel } from '@/features/auth/components/passkeys-panel';
import { ApiErrorCode, type ApiErrorCodeValue } from '@/http/codes';
import { ApiError } from '@/http/request';
import { messages } from '@/i18n/modules';

const auth = vi.hoisted(() => ({
  listSsoProviders: vi.fn(),
  getPasskeyStatus: vi.fn(),
  beginPasskeyLogin: vi.fn(),
  loginWithPasskey: vi.fn(),
  listPasskeys: vi.fn(),
  beginPasskeyRegistration: vi.fn(),
  createPasskey: vi.fn(),
  renamePasskey: vi.fn(),
  deletePasskey: vi.fn(),
  beginPasskeyReauthentication: vi.fn(),
  reauthenticateWithPasskey: vi.fn(),
}));
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
const replace = vi.hoisted(() => vi.fn());

vi.mock('@/features/auth/services/auth-service', () => ({ authService: auth }));
vi.mock('sonner', () => ({ toast }));
vi.mock('next/navigation', () => ({
  useRouter: () => ({ replace }),
  useSearchParams: () => new URLSearchParams(),
}));

const credentials = { create: vi.fn(), get: vi.fn() };
const conditional = vi.fn();
const bytes = (value: string) => new TextEncoder().encode(value).buffer;
const passkey = {
  id: 4,
  name: 'Laptop',
  synced: true,
  created_at: '2026-12-27T10:00:00Z',
  last_used_at: null,
};
const requestOptions = {
  challenge_token: 'token',
  expires_in: 300,
  public_key: { challenge: 'Y2hhbGxlbmdl', rpId: 'localhost', userVerification: 'required' },
};
// Without toJSON and the static JSON parsers, as in browsers that lack them.
const assertion = {
  id: 'Y3JlZA',
  rawId: bytes('cred'),
  type: 'public-key',
  response: {
    clientDataJSON: bytes('{}'),
    authenticatorData: bytes('data'),
    signature: bytes('sig'),
    userHandle: bytes('handle'),
  },
};
const failure = (status: number, code: ApiErrorCodeValue) =>
  new ApiError('raw detail', code, status);
const dismissed = () => new DOMException('raw browser detail', 'NotAllowedError');

function renderWithClient(children: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <NextIntlClientProvider locale="en-US" messages={messages as unknown as AbstractIntlMessages}>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    </NextIntlClientProvider>
  );
}

beforeEach(() => {
  for (const mock of [
    ...Object.values(auth),
    ...Object.values(toast),
    ...Object.values(credentials),
    replace,
  ]) {
    mock.mockReset();
  }
  conditional.mockReset().mockResolvedValue(false);
  vi.stubGlobal(
    'PublicKeyCredential',
    class {
      static isConditionalMediationAvailable = conditional;
    }
  );
  Object.defineProperty(navigator, 'credentials', { configurable: true, value: credentials });
  auth.listSsoProviders.mockResolvedValue([]);
  auth.getPasskeyStatus.mockResolvedValue({ enabled: true });
  auth.beginPasskeyLogin.mockResolvedValue(requestOptions);
  auth.listPasskeys.mockResolvedValue([passkey]);
});

afterEach(() => {
  vi.unstubAllGlobals();
  Reflect.deleteProperty(navigator, 'credentials');
});

describe('sign in with a passkey', () => {
  const button = () => screen.findByRole('button', { name: 'Sign in with a passkey' });

  it('decodes the options, encodes the answer, and continues', async () => {
    credentials.get.mockResolvedValueOnce(assertion);
    auth.loginWithPasskey.mockResolvedValueOnce({ user: {} });
    renderWithClient(<LoginForm />);
    fireEvent.click(await button());

    await waitFor(() => expect(replace).toHaveBeenCalled());
    const { publicKey } = credentials.get.mock.calls[0][0];
    expect(new TextDecoder().decode(publicKey.challenge)).toBe('challenge');
    expect(auth.loginWithPasskey).toHaveBeenCalledWith({
      challenge_token: 'token',
      credential: expect.objectContaining({
        id: 'Y3JlZA',
        rawId: 'Y3JlZA',
        response: {
          clientDataJSON: 'e30',
          authenticatorData: 'ZGF0YQ',
          signature: 'c2ln',
          userHandle: 'aGFuZGxl',
        },
      }),
    });
  });

  it('explains a dismissed prompt and a rejected passkey without raw detail', async () => {
    credentials.get.mockRejectedValueOnce(dismissed()).mockResolvedValueOnce(assertion);
    auth.loginWithPasskey.mockRejectedValueOnce(
      failure(401, ApiErrorCode.AUTH_INVALID_CREDENTIALS)
    );
    renderWithClient(<LoginForm />);

    fireEvent.click(await button());
    expect(await screen.findByRole('alert')).toHaveTextContent('cancelled or timed out');
    expect(auth.loginWithPasskey).not.toHaveBeenCalled();

    fireEvent.click(await button());
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('was not accepted'));
    expect(replace).not.toHaveBeenCalled();
  });

  it('is absent when the deployment or the browser has no passkeys', async () => {
    auth.getPasskeyStatus.mockResolvedValueOnce({ enabled: false });
    const disabled = renderWithClient(<LoginForm />);
    await waitFor(() => expect(auth.getPasskeyStatus).toHaveBeenCalled());
    expect(screen.queryByRole('button', { name: /passkey/ })).not.toBeInTheDocument();
    disabled.unmount();

    vi.stubGlobal('PublicKeyCredential', undefined);
    renderWithClient(<LoginForm />);
    await waitFor(() => expect(auth.getPasskeyStatus).toHaveBeenCalledTimes(2));
    expect(screen.queryByRole('button', { name: /passkey/ })).not.toBeInTheDocument();
  });

  it('offers passkeys in autofill, gives way to a prompt, and stops on unmount', async () => {
    conditional.mockResolvedValue(true);
    const signals: AbortSignal[] = [];
    credentials.get.mockImplementation(
      ({ mediation, signal }: { mediation?: string; signal: AbortSignal }) => {
        if (mediation !== 'conditional') return Promise.reject(dismissed());
        signals.push(signal);
        return new Promise((_, reject) =>
          signal.addEventListener('abort', () => reject(new DOMException('', 'AbortError')))
        );
      }
    );
    const view = renderWithClient(<LoginForm />);
    expect(screen.getByLabelText('Email')).toHaveAttribute('autocomplete', 'username webauthn');
    await waitFor(() => expect(signals).toHaveLength(1));

    fireEvent.click(await button());
    await waitFor(() => expect(signals).toHaveLength(2));
    expect(signals[0].aborted).toBe(true);
    expect(signals[1].aborted).toBe(false);

    view.unmount();
    expect(signals[1].aborted).toBe(true);
  });

  it('signs in when a passkey is picked from autofill', async () => {
    conditional.mockResolvedValue(true);
    credentials.get.mockResolvedValueOnce(assertion);
    auth.loginWithPasskey.mockResolvedValueOnce({ user: {} });
    renderWithClient(<LoginForm />);

    await waitFor(() => expect(replace).toHaveBeenCalled());
    expect(credentials.get.mock.calls[0][0].mediation).toBe('conditional');
  });
});

describe('passkeys panel', () => {
  it('confirms with a passkey, then adds one', async () => {
    const blocked = failure(403, ApiErrorCode.AUTH_REAUTHENTICATION_REQUIRED);
    auth.beginPasskeyRegistration.mockRejectedValueOnce(blocked).mockResolvedValueOnce({
      challenge_token: 'register',
      expires_in: 300,
      public_key: { challenge: 'YQ', rp: {}, user: { id: 'Yg' }, pubKeyCredParams: [] },
    });
    auth.beginPasskeyReauthentication.mockResolvedValueOnce(requestOptions);
    auth.reauthenticateWithPasskey.mockResolvedValueOnce({});
    credentials.get.mockResolvedValueOnce(assertion);
    credentials.create.mockResolvedValueOnce({
      id: 'bmV3',
      rawId: bytes('new'),
      type: 'public-key',
      response: {
        clientDataJSON: bytes('{}'),
        attestationObject: bytes('att'),
        getTransports: () => ['internal'],
      },
    });
    auth.createPasskey.mockResolvedValueOnce(passkey);
    renderWithClient(<PasskeysPanel />);

    fireEvent.click(await screen.findByRole('button', { name: 'Add a passkey' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Use a passkey' }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Passkey added'));
    expect(auth.createPasskey).toHaveBeenCalledWith({
      challenge_token: 'register',
      credential: expect.objectContaining({
        id: 'bmV3',
        response: { clientDataJSON: 'e30', attestationObject: 'YXR0', transports: ['internal'] },
      }),
    });
  });

  it('reports a device that already holds a passkey', async () => {
    auth.beginPasskeyRegistration.mockResolvedValueOnce({
      challenge_token: 'register',
      expires_in: 300,
      public_key: { challenge: 'YQ', rp: {}, user: { id: 'Yg' }, pubKeyCredParams: [] },
    });
    credentials.create.mockRejectedValueOnce(new DOMException('', 'InvalidStateError'));
    renderWithClient(<PasskeysPanel />);

    fireEvent.click(await screen.findByRole('button', { name: 'Add a passkey' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('already has a passkey');
    expect(auth.createPasskey).not.toHaveBeenCalled();
  });

  it('renames a passkey and warns before the last one is deleted', async () => {
    auth.renamePasskey.mockResolvedValueOnce({ ...passkey, name: 'Work laptop' });
    auth.deletePasskey.mockResolvedValueOnce(undefined);
    renderWithClient(<PasskeysPanel />);

    fireEvent.click(await screen.findByRole('button', { name: 'Rename Laptop' }));
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: ' Work laptop ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(auth.renamePasskey).toHaveBeenCalledWith(4, 'Work laptop'));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Delete Laptop' }));
    expect(screen.getByText(/your last passkey/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(auth.deletePasskey).toHaveBeenCalledWith(4));
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Passkey deleted'));
  });
});
