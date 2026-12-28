'use client';

import { useState, type FormEvent } from 'react';
import { useMutation } from '@tanstack/react-query';
import { Fingerprint } from 'lucide-react';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { authConfig } from '@/config/auth';
import { LOCAL_ERROR_HANDLING_META } from '@/config/query-meta';
import { usePasskeys, usePasskeysAvailable } from '@/features/auth/hooks/use-passkeys';
import { authService } from '@/features/auth/services/auth-service';
import type { ReauthenticationRequest } from '@/features/auth/types';
import { isUnauthenticatedAuthError } from '@/features/auth/utils/auth-error';
import { getAuthErrorCode, getAuthErrorStatus } from '@/features/auth/utils/auth-failure';
import { promptForPasskey } from '@/features/auth/utils/passkey-ceremony';
import { resolvePasskeyErrorKey, type PasskeyErrorKey } from '@/features/auth/utils/passkey-error';
import { ApiErrorCode } from '@/http/codes';
import { useT } from '@/i18n';

interface ReauthenticationDialogProps {
  onConfirmed: () => void;
  onCancel: () => void;
}

type ConfirmationError =
  'codeRequired' | 'invalid' | 'passwordRequired' | 'rateLimited' | 'signInAgainError' | 'unavailable';

/**
 * Confirms who holds the current session. Accounts without a password, such as those created
 * through single sign-on, cannot be told apart: a passkey is offered to whoever has one, and
 * signing in again to everybody.
 */
export function ReauthenticationDialog({ onConfirmed, onCancel }: ReauthenticationDialogProps) {
  const t = useT('settings.reauthentication');
  const [password, setPassword] = useState('');
  const [code, setCode] = useState('');
  const [codeRequired, setCodeRequired] = useState(false);
  const tPasskeyErrors = useT('auth.passkeyErrors');
  const [error, setError] = useState<ConfirmationError | null>(null);
  const [passkeyError, setPasskeyError] = useState<PasskeyErrorKey | null>(null);
  const passkeysAvailable = usePasskeysAvailable();
  const passkeys = usePasskeys(passkeysAvailable);

  const confirm = useMutation({
    mutationFn: (input: ReauthenticationRequest) => authService.reauthenticate(input),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    gcTime: 0,
  });
  const confirmWithPasskey = useMutation({
    mutationFn: async () =>
      authService.reauthenticateWithPasskey(
        await promptForPasskey(() => authService.beginPasskeyReauthentication())
      ),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    gcTime: 0,
  });
  const signOut = useMutation({
    mutationFn: () => authService.logout(),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
  });
  const busy = confirm.isPending || confirmWithPasskey.isPending || signOut.isPending;

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setPasskeyError(null);
    const trimmedCode = code.trim();
    if (!password) {
      setError('passwordRequired');
      return;
    }
    if (codeRequired && trimmedCode.length < 6) {
      setError('codeRequired');
      return;
    }

    setError(null);
    try {
      await confirm.mutateAsync({ password, ...(codeRequired ? { code: trimmedCode } : {}) });
      onConfirmed();
    } catch (failure) {
      const errorCode = getAuthErrorCode(failure);
      if (errorCode === ApiErrorCode.AUTH_MFA_REQUIRED) {
        setCodeRequired(true);
      } else if (errorCode === ApiErrorCode.AUTH_INVALID_CREDENTIALS) {
        setError('invalid');
      } else if (isUnauthenticatedAuthError(failure)) {
        openSignIn();
      } else {
        setError(getAuthErrorStatus(failure) === 429 ? 'rateLimited' : 'unavailable');
      }
    }
  };

  const confirmPasskey = async () => {
    setError(null);
    setPasskeyError(null);
    try {
      await confirmWithPasskey.mutateAsync();
      onConfirmed();
    } catch (failure) {
      if (isUnauthenticatedAuthError(failure)) {
        openSignIn();
      } else {
        setPasskeyError(resolvePasskeyErrorKey(failure));
      }
    }
  };

  const signInAgain = async () => {
    setError(null);
    setPasskeyError(null);
    try {
      await signOut.mutateAsync();
    } catch (failure) {
      if (!isUnauthenticatedAuthError(failure)) {
        setError('signInAgainError');
        return;
      }
    }
    openSignIn();
  };

  return (
    <Dialog open onOpenChange={open => !open && !busy && onCancel()}>
      <DialogContent size="sm">
        <DialogHeader>
          <DialogTitle>{t('title')}</DialogTitle>
          <DialogDescription>{t('description')}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} noValidate>
          <DialogBody className="space-y-4">
            {passkeysAvailable && passkeys.data?.length ? (
              <Button
                type="button"
                variant="outline"
                className="w-full"
                loading={confirmWithPasskey.isPending}
                disabled={busy}
                onClick={() => void confirmPasskey()}
              >
                <Fingerprint aria-hidden="true" className="size-4" />
                {t('usePasskey')}
              </Button>
            ) : null}
            <div className="space-y-2">
              <Label htmlFor="reauthentication-password">{t('password')}</Label>
              <Input
                id="reauthentication-password"
                type="password"
                autoComplete="current-password"
                maxLength={128}
                value={password}
                disabled={busy}
                onChange={event => {
                  setPassword(event.target.value);
                  setError(null);
                }}
              />
            </div>
            {codeRequired ? (
              <div className="space-y-2">
                <Label htmlFor="reauthentication-code">{t('code')}</Label>
                <Input
                  id="reauthentication-code"
                  type="text"
                  autoComplete="one-time-code"
                  autoFocus
                  maxLength={32}
                  value={code}
                  disabled={busy}
                  className="font-mono tracking-wider"
                  onChange={event => {
                    setCode(event.target.value);
                    setError(null);
                  }}
                />
              </div>
            ) : null}
            {error || passkeyError ? (
              <p role="alert" className="text-sm text-danger">
                {error ? t(error) : passkeyError ? tPasskeyErrors(passkeyError) : null}
              </p>
            ) : null}
            <p className="text-sm text-muted-foreground">{t('noPassword')}</p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              loading={signOut.isPending}
              disabled={busy}
              onClick={() => void signInAgain()}
            >
              {t('signInAgain')}
            </Button>
          </DialogBody>
          <DialogFooter className="mt-4">
            <Button type="button" variant="outline" disabled={busy} onClick={onCancel}>
              {t('cancel')}
            </Button>
            <Button type="submit" loading={confirm.isPending} disabled={busy}>
              {t('confirm')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** A full navigation drops every piece of client state that belonged to the ended session. */
function openSignIn() {
  const returnUrl = encodeURIComponent(window.location.pathname);
  // eslint-disable-next-line @next/next/no-location-assign-relative-destination -- see above
  window.location.assign(`${authConfig.routes.login}?returnUrl=${returnUrl}`);
}
