'use client';

import { useEffect, useEffectEvent, useRef, useState } from 'react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { AlertCircle, Loader2 } from 'lucide-react';
import { toast } from 'sonner';

import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { authConfig } from '@/config/auth';
import { MfaChallengeForm } from '@/features/auth/components/mfa-challenge-form';
import { useCompleteLogin } from '@/features/auth/hooks/use-auth';
import { authService } from '@/features/auth/services/auth-service';
import type { MfaChallengeResponse, SsoFlowPurpose } from '@/features/auth/types';
import { isUnauthenticatedAuthError, resolveAuthErrorKey } from '@/features/auth/utils/auth-error';
import { getAuthErrorCode } from '@/features/auth/utils/auth-failure';
import { isMfaChallengeResponse } from '@/features/auth/utils/auth-response';
import { ApiErrorCode } from '@/http/codes';
import { useT } from '@/i18n';

export const SECURITY_SETTINGS_PATH = '/console/settings?tab=security';

export interface SsoCallbackProps {
  /** What this browser started; null when it started nothing that is still open. */
  purpose: SsoFlowPurpose | null;
  returnUrl: string | null;
  code: string | null;
  state: string | null;
  /** The provider's `error` parameter. Only its value is compared; it is never shown. */
  providerError: string | null;
}

/** Finishes a flow after the provider sent the browser back. */
export function SsoCallback({ purpose, returnUrl, code, state, providerError }: SsoCallbackProps) {
  const t = useT();
  const router = useRouter();
  const completeLogin = useCompleteLogin(returnUrl);
  const started = useRef(false);
  const [error, setError] = useState<string | null>(null);
  const [challenge, setChallenge] = useState<MfaChallengeResponse | null>(null);

  const finish = async (answer: { code: string; state: string }) => {
    try {
      if (purpose === 'connect') {
        await authService.connectIdentity(answer);
        toast.success(t('auth.ssoCallback.connected'));
        router.replace(SECURITY_SETTINGS_PATH);
        return;
      }
      const result = await authService.callbackSsoOidc(answer);
      if (isMfaChallengeResponse(result)) {
        setChallenge(result);
        return;
      }
      completeLogin();
    } catch (failure) {
      const signedOut =
        purpose === 'connect' &&
        isUnauthenticatedAuthError(failure) &&
        getAuthErrorCode(failure) !== ApiErrorCode.AUTH_SSO_STATE_INVALID;
      setError(
        signedOut ? t('auth.ssoCallback.signedOut') : t(resolveAuthErrorKey(failure, 'sso'))
      );
    }
  };

  const begin = useEffectEvent(() => {
    // The code works once, so it needs no place in the history.
    window.history.replaceState(null, '', window.location.pathname);
    if (purpose && !providerError && code && state) void finish({ code, state });
  });

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    begin();
  }, []);

  if (challenge) {
    return (
      <MfaChallengeForm
        challenge={challenge}
        returnUrl={returnUrl}
        onCancel={() => router.replace(authConfig.routes.login)}
      />
    );
  }

  const refusal = providerError
    ? t(
        providerError === 'access_denied'
          ? 'auth.ssoCallback.cancelled'
          : 'auth.ssoCallback.refused'
      )
    : purpose && code && state
      ? null
      : t('auth.ssoExpired');
  const message = refusal ?? error;
  const connecting = purpose === 'connect';

  return (
    <Card className="border-none shadow-none bg-transparent">
      <CardHeader className="space-y-1 px-0">
        <CardTitle className="text-2xl font-bold tracking-tight">
          {message
            ? t(connecting ? 'auth.ssoCallback.connectFailedTitle' : 'auth.ssoCallback.failedTitle')
            : t(connecting ? 'auth.ssoCallback.connectTitle' : 'auth.ssoCallback.title')}
        </CardTitle>
        {message ? null : <CardDescription>{t('auth.ssoCallback.pending')}</CardDescription>}
      </CardHeader>
      <CardContent className="space-y-4 px-0 pt-4">
        {message ? (
          <>
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertDescription>{message}</AlertDescription>
            </Alert>
            <Button asChild className="w-full" variant="outline">
              <Link href={connecting ? SECURITY_SETTINGS_PATH : authConfig.routes.login}>
                {connecting ? t('auth.ssoCallback.backToSettings') : t('auth.backToSignIn')}
              </Link>
            </Button>
          </>
        ) : (
          <Loader2 aria-hidden="true" className="size-6 animate-spin text-primary" />
        )}
      </CardContent>
    </Card>
  );
}
