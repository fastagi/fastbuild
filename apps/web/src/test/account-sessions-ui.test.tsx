import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { NextIntlClientProvider, type AbstractIntlMessages } from 'next-intl';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { AccountSessionsPanel } from '@/features/auth/components/account-sessions-panel';
import { MfaSecurityPanel } from '@/features/auth/components/mfa-security-panel';
import { ApiKeyPanel } from '@/features/api-key';
import { ApiErrorCode, type ApiErrorCodeValue } from '@/http/codes';
import { ApiError } from '@/http/request';
import { messages } from '@/i18n/modules';

const auth = vi.hoisted(() => ({
  listSessions: vi.fn(),
  revokeSession: vi.fn(),
  revokeOtherSessions: vi.fn(),
  reauthenticate: vi.fn(),
  logout: vi.fn(),
  getMfaStatus: vi.fn(),
  disableMfaTotp: vi.fn(),
}));
const apiKeys = vi.hoisted(() => ({ list: vi.fn(), create: vi.fn(), revoke: vi.fn() }));
const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock('@/features/auth/services/auth-service', () => ({ authService: auth }));
vi.mock('@/features/api-key/services/api-key-service', () => ({ apiKeyService: apiKeys }));
vi.mock('sonner', () => ({ toast }));

const session = {
  id: 'current',
  kind: 'browser',
  current: true,
  device: 'Chrome · macOS',
  created_at: '2026-12-27T10:00:00Z',
  last_seen_at: '2026-12-28T10:00:00Z',
};
const phone = { ...session, id: 'phone', kind: 'native', current: false, device: null };

const failure = (status: number, code: ApiErrorCodeValue) => new ApiError('raw detail', code, status);
const blocked = () => failure(403, ApiErrorCode.AUTH_REAUTHENTICATION_REQUIRED);

function renderPanel(panel: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <NextIntlClientProvider locale="en-US" messages={messages as unknown as AbstractIntlMessages}>
      <QueryClientProvider client={client}>{panel}</QueryClientProvider>
    </NextIntlClientProvider>
  );
}

const openRevokeOthers = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Sign out all others' }));
  fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
};
const confirmWith = (password: string) => {
  fireEvent.change(screen.getByLabelText('Current password'), { target: { value: password } });
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
};

describe('account sessions and identity confirmation', () => {
  beforeEach(() => {
    for (const mock of [...Object.values(auth), ...Object.values(apiKeys), ...Object.values(toast)]) {
      mock.mockReset();
    }
    auth.listSessions.mockResolvedValue([session, phone]);
  });

  it('shows the current session without a sign-out button and ends another one', async () => {
    auth.revokeSession.mockRejectedValueOnce(failure(404, ApiErrorCode.COMMON_NOT_FOUND));
    renderPanel(<AccountSessionsPanel />);

    const current = (await screen.findByText('Chrome · macOS')).closest('li')!;
    expect(within(current).getByText('This session')).toBeInTheDocument();
    expect(within(current).queryByRole('button')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Sign out Unknown device' }));
    expect(auth.revokeSession).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));

    // A session that ended in the meantime is what the user wanted.
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Session signed out'));
    expect(auth.revokeSession).toHaveBeenCalledWith('phone');
    await waitFor(() => expect(auth.listSessions).toHaveBeenCalledTimes(2));
  });

  it('confirms the password, then the second factor, and repeats the blocked action', async () => {
    auth.revokeOtherSessions
      .mockRejectedValueOnce(blocked())
      .mockResolvedValueOnce({ revoked_count: 1 });
    auth.reauthenticate
      .mockRejectedValueOnce(failure(403, ApiErrorCode.AUTH_MFA_REQUIRED))
      .mockRejectedValueOnce(failure(403, ApiErrorCode.AUTH_INVALID_CREDENTIALS))
      .mockResolvedValueOnce({});
    renderPanel(<AccountSessionsPanel />);

    await openRevokeOthers();
    await screen.findByText("Confirm it's you");
    confirmWith('secret-1');
    const code = await screen.findByLabelText('Authenticator or recovery code');
    fireEvent.change(code, { target: { value: '000000' } });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('not correct');
    expect(auth.revokeOtherSessions).toHaveBeenCalledTimes(1);

    fireEvent.change(code, { target: { value: '123456' } });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
    await waitFor(() =>
      expect(toast.success).toHaveBeenCalledWith('Other sessions signed out: 1')
    );
    expect(auth.reauthenticate).toHaveBeenLastCalledWith({ password: 'secret-1', code: '123456' });
    expect(auth.revokeOtherSessions).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("Confirm it's you")).not.toBeInTheDocument();
  });

  it('does not repeat the action or report an error when the user cancels', async () => {
    auth.revokeOtherSessions.mockRejectedValueOnce(blocked());
    renderPanel(<AccountSessionsPanel />);

    await openRevokeOthers();
    await screen.findByText("Confirm it's you");
    fireEvent.click(screen.getAllByRole('button', { name: 'Cancel' }).at(-1)!);

    await waitFor(() => expect(screen.queryByText("Confirm it's you")).not.toBeInTheDocument());
    expect(auth.revokeOtherSessions).toHaveBeenCalledTimes(1);
    expect(toast.error).not.toHaveBeenCalled();
  });

  it('explains throttling and lets an account without a password sign in again', async () => {
    const assign = vi.fn();
    vi.stubGlobal('location', { ...window.location, pathname: '/console/settings', assign });
    auth.revokeOtherSessions.mockRejectedValueOnce(blocked());
    auth.reauthenticate.mockRejectedValueOnce(failure(429, ApiErrorCode.COMMON_RATE_LIMITED));
    auth.logout.mockResolvedValueOnce({ success: true });
    renderPanel(<AccountSessionsPanel />);

    await openRevokeOthers();
    await screen.findByText("Confirm it's you");
    confirmWith('secret-1');
    expect(await screen.findByRole('alert')).toHaveTextContent('Too many attempts');

    fireEvent.click(screen.getByRole('button', { name: 'Sign in again' }));
    await waitFor(() =>
      expect(assign).toHaveBeenCalledWith('/login?returnUrl=%2Fconsole%2Fsettings')
    );
    vi.unstubAllGlobals();
  });

  it('creates an API key after the confirmation', async () => {
    apiKeys.list.mockResolvedValue({ items: [], meta: { total: 0 } });
    apiKeys.create
      .mockRejectedValueOnce(blocked())
      .mockResolvedValueOnce({ api_key: { id: 1 }, plaintext_key: 'fastbuild_once' });
    auth.reauthenticate.mockResolvedValueOnce({});
    renderPanel(<ApiKeyPanel />);

    fireEvent.click(await screen.findByRole('button', { name: 'Create key' }));
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Deploy' } });
    fireEvent.click(screen.getAllByRole('button', { name: 'Create key' }).at(-1)!);
    await screen.findByText("Confirm it's you");
    confirmWith('secret-1');

    expect(await screen.findByDisplayValue('fastbuild_once')).toBeInTheDocument();
    expect(apiKeys.create).toHaveBeenCalledTimes(2);
  });

  it('asks for the next code when the confirmation already used the one for disabling MFA', async () => {
    auth.getMfaStatus.mockResolvedValue({
      enabled: true,
      method: 'totp',
      remaining_recovery_codes: 8,
    });
    auth.disableMfaTotp
      .mockRejectedValueOnce(blocked())
      .mockRejectedValueOnce(failure(401, ApiErrorCode.AUTH_MFA_INVALID_CODE));
    auth.reauthenticate.mockResolvedValueOnce({});
    renderPanel(<MfaSecurityPanel />);

    fireEvent.change(await screen.findByLabelText('Authenticator or recovery code'), {
      target: { value: '123456' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Disable two-factor authentication' }));
    await screen.findByText("Confirm it's you");
    confirmWith('secret-1');

    expect(await screen.findByText(/already used\. Enter the next code/)).toBeInTheDocument();
  });
});
