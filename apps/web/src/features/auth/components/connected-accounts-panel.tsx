'use client';

import { useMemo, useState } from 'react';
import { AlertCircle, Link2, RotateCw, Unlink } from 'lucide-react';
import { useLocale } from 'next-intl';
import { toast } from 'sonner';

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { SsoProviderButton } from '@/features/auth/components/sso-provider-button';
import { SsoProviderIcon } from '@/features/auth/components/sso-provider-icon';
import { useSsoProviders } from '@/features/auth/hooks/use-auth';
import { useDisconnectIdentity, useIdentities } from '@/features/auth/hooks/use-identities';
import {
  ReauthenticationCancelledError,
  useReauthentication,
} from '@/features/auth/hooks/use-reauthentication';
import { authService } from '@/features/auth/services/auth-service';
import type { ConnectedIdentity } from '@/features/auth/types';
import { resolveAuthErrorKey } from '@/features/auth/utils/auth-error';
import { getAuthErrorCode, getAuthErrorStatus } from '@/features/auth/utils/auth-failure';
import { ApiErrorCode } from '@/http/codes';
import { useT } from '@/i18n';

/**
 * Lists, connects, and disconnects provider accounts. It renders nothing when the deployment offers
 * no provider and the user has none left from before.
 */
export function ConnectedAccountsPanel() {
  const t = useT('settings.connectedAccounts');
  const tRoot = useT();
  const locale = useLocale();
  const providers = useSsoProviders();
  const identities = useIdentities();
  const reauthentication = useReauthentication();
  const [connecting, setConnecting] = useState<string | null>(null);
  const [connectError, setConnectError] = useState<string | null>(null);
  const [disconnecting, setDisconnecting] = useState<ConnectedIdentity | null>(null);
  const dateFormatter = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }),
    [locale]
  );

  const offered = providers.data ?? [];
  if (offered.length === 0 && !identities.data?.length) return null;

  const connected = new Set(identities.data?.map(identity => identity.provider));
  const connectable = identities.isSuccess
    ? offered.filter(provider => !connected.has(provider.slug))
    : [];

  const connect = async (provider: string) => {
    setConnectError(null);
    setConnecting(provider);
    try {
      const { authorize_url } = await reauthentication.run(() =>
        authService.startIdentityConnection(provider)
      );
      window.location.assign(authorize_url);
    } catch (error) {
      if (!(error instanceof ReauthenticationCancelledError)) {
        setConnectError(tRoot(resolveAuthErrorKey(error, 'sso')));
      }
    } finally {
      setConnecting(null);
    }
  };

  return (
    <>
      <Card className="max-w-2xl">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Link2 aria-hidden="true" className="size-5 text-primary" />
            {t('title')}
          </CardTitle>
          <CardDescription>{t('description')}</CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          {connectError ? (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertDescription>{connectError}</AlertDescription>
            </Alert>
          ) : null}
          {identities.isPending ? (
            <p className="text-sm text-muted-foreground">{t('loading')}</p>
          ) : identities.isError ? (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertTitle>{t('loadErrorTitle')}</AlertTitle>
              <AlertDescription className="flex items-center justify-between gap-4">
                <span>{t('loadError')}</span>
                <Button
                  size="xs"
                  variant="outline"
                  icon={<RotateCw aria-hidden="true" className="size-3" />}
                  onClick={() => void identities.refetch()}
                >
                  {t('retry')}
                </Button>
              </AlertDescription>
            </Alert>
          ) : identities.data.length === 0 ? (
            <p className="text-sm text-muted-foreground">{t('empty')}</p>
          ) : (
            <ul className="divide-y divide-border">
              {identities.data.map(identity => (
                <li
                  key={identity.id}
                  className="flex items-center justify-between gap-4 py-3 first:pt-0 last:pb-0"
                >
                  <div className="flex min-w-0 items-start gap-3">
                    <SsoProviderIcon
                      kind={identity.provider_kind}
                      className="mt-0.5 size-4 shrink-0"
                    />
                    <div className="min-w-0 space-y-1 text-sm">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium">{identity.provider_name}</span>
                        {identity.label ? (
                          <span className="break-all text-muted-foreground">{identity.label}</span>
                        ) : null}
                        {identity.available ? null : (
                          <Badge variant="outline">{t('unavailable')}</Badge>
                        )}
                      </div>
                      <p className="text-muted-foreground">
                        {identity.last_used_at
                          ? t('timesUsed', {
                              created: dateFormatter.format(new Date(identity.created_at)),
                              lastUsed: dateFormatter.format(new Date(identity.last_used_at)),
                            })
                          : t('timesUnused', {
                              created: dateFormatter.format(new Date(identity.created_at)),
                            })}
                      </p>
                    </div>
                  </div>
                  <Button
                    isIcon
                    size="sm"
                    variant="ghost"
                    aria-label={t('disconnectAccount', { provider: identity.provider_name })}
                    title={t('disconnect')}
                    onClick={() => setDisconnecting(identity)}
                  >
                    <Unlink aria-hidden="true" className="size-4" />
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {connectable.length > 0 ? (
            <div className="flex flex-wrap gap-2">
              {connectable.map(provider => (
                <SsoProviderButton
                  key={provider.slug}
                  kind={provider.kind}
                  size="sm"
                  disabled={connecting !== null}
                  loading={connecting === provider.slug}
                  onClick={() => void connect(provider.slug)}
                >
                  {t('connect', { provider: provider.name })}
                </SsoProviderButton>
              ))}
            </div>
          ) : null}
        </CardContent>
      </Card>

      {disconnecting ? (
        <DisconnectDialog
          identity={disconnecting}
          run={reauthentication.run}
          onClose={() => setDisconnecting(null)}
        />
      ) : null}
      {reauthentication.dialog}
    </>
  );
}

interface DisconnectDialogProps {
  identity: ConnectedIdentity;
  run: ReturnType<typeof useReauthentication>['run'];
  onClose: () => void;
}

function DisconnectDialog({ identity, run, onClose }: DisconnectDialogProps) {
  const t = useT('settings.connectedAccounts');
  const tAuth = useT('auth');
  const disconnect = useDisconnectIdentity();

  const confirmDisconnect = async () => {
    try {
      await run(() => disconnect.mutateAsync(identity.id));
    } catch (error) {
      if (error instanceof ReauthenticationCancelledError) return;
      // Already disconnected elsewhere is what the user asked for.
      if (getAuthErrorStatus(error) !== 404) {
        toast.error(
          getAuthErrorCode(error) === ApiErrorCode.AUTH_LAST_SIGN_IN_METHOD
            ? tAuth('lastSignInMethod')
            : t('disconnectError')
        );
        return;
      }
    }
    toast.success(t('disconnected'));
    onClose();
  };

  return (
    <Dialog open onOpenChange={open => !open && onClose()}>
      <DialogContent size="sm">
        <DialogHeader>
          <DialogTitle>{t('disconnectTitle', { provider: identity.provider_name })}</DialogTitle>
          <DialogDescription>{t('disconnectDescription')}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t('cancel')}
          </Button>
          <Button
            variant="destructive"
            loading={disconnect.isPending}
            onClick={() => void confirmDisconnect()}
          >
            {t('disconnect')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
