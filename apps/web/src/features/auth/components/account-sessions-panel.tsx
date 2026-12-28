'use client';

import { useMemo, useState } from 'react';
import { AlertCircle, LogOut, MonitorSmartphone, RotateCw } from 'lucide-react';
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
import {
  useAccountSessions,
  useRevokeAccountSession,
  useRevokeOtherAccountSessions,
} from '@/features/auth/hooks/use-account-sessions';
import {
  ReauthenticationCancelledError,
  useReauthentication,
} from '@/features/auth/hooks/use-reauthentication';
import type { AccountSession } from '@/features/auth/types';
import { getAuthErrorStatus } from '@/features/auth/utils/auth-failure';
import { useT } from '@/i18n';

export function AccountSessionsPanel() {
  const t = useT('settings.sessions');
  const locale = useLocale();
  const sessions = useAccountSessions();
  const revokeSession = useRevokeAccountSession();
  const revokeOthers = useRevokeOtherAccountSessions();
  const reauthentication = useReauthentication();
  const [target, setTarget] = useState<AccountSession | 'others' | null>(null);
  const dateFormatter = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }),
    [locale]
  );

  const confirmRevoke = async () => {
    if (!target) return;
    try {
      if (target === 'others') {
        const { revoked_count: count } = await reauthentication.run(() =>
          revokeOthers.mutateAsync()
        );
        toast.success(t('othersRevoked', { count }));
      } else {
        await revokeSession.mutateAsync(target.id);
        toast.success(t('revoked'));
      }
      setTarget(null);
    } catch (error) {
      if (error instanceof ReauthenticationCancelledError) return;
      if (target !== 'others' && getAuthErrorStatus(error) === 404) {
        // Already ended elsewhere, which is what the user asked for.
        toast.success(t('revoked'));
        setTarget(null);
        return;
      }
      toast.error(t('revokeError'));
    }
  };

  return (
    <>
      <Card className="max-w-2xl">
        <CardHeader className="flex flex-col gap-4 space-y-0 sm:flex-row sm:items-start sm:justify-between">
          <div className="space-y-1.5">
            <CardTitle className="flex items-center gap-2">
              <MonitorSmartphone aria-hidden="true" className="size-5 text-primary" />
              {t('title')}
            </CardTitle>
            <CardDescription>{t('description')}</CardDescription>
          </div>
          {sessions.data?.some(session => !session.current) ? (
            <Button size="sm" variant="outline" onClick={() => setTarget('others')}>
              {t('revokeOthers')}
            </Button>
          ) : null}
        </CardHeader>
        <CardContent>
          {sessions.isPending ? (
            <p className="text-sm text-muted-foreground">{t('loading')}</p>
          ) : sessions.isError ? (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertTitle>{t('loadErrorTitle')}</AlertTitle>
              <AlertDescription className="flex items-center justify-between gap-4">
                <span>{t('loadError')}</span>
                <Button
                  size="xs"
                  variant="outline"
                  icon={<RotateCw aria-hidden="true" className="size-3" />}
                  onClick={() => void sessions.refetch()}
                >
                  {t('retry')}
                </Button>
              </AlertDescription>
            </Alert>
          ) : (
            <ul className="divide-y divide-border">
              {sessions.data.map(session => {
                const device = session.device ?? t('unknownDevice');
                return (
                  <li
                    key={session.id}
                    className="flex items-center justify-between gap-4 py-3 first:pt-0 last:pb-0"
                  >
                    <div className="min-w-0 space-y-1 text-sm">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-medium">{device}</span>
                        <Badge variant="outline">{t(`kind.${session.kind}`)}</Badge>
                        {session.current ? <Badge>{t('current')}</Badge> : null}
                      </div>
                      <p className="text-muted-foreground">
                        {t('times', {
                          created: dateFormatter.format(new Date(session.created_at)),
                          lastSeen: dateFormatter.format(new Date(session.last_seen_at)),
                        })}
                      </p>
                    </div>
                    {session.current ? null : (
                      <Button
                        isIcon
                        size="sm"
                        variant="ghost"
                        aria-label={t('revokeDevice', { device })}
                        title={t('revoke')}
                        onClick={() => setTarget(session)}
                      >
                        <LogOut aria-hidden="true" className="size-4" />
                      </Button>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </CardContent>
      </Card>

      <Dialog open={target !== null} onOpenChange={open => !open && setTarget(null)}>
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>{target === 'others' ? t('revokeOthersTitle') : t('revokeTitle')}</DialogTitle>
            <DialogDescription>
              {target === 'others' ? t('revokeOthersDescription') : t('revokeDescription')}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setTarget(null)}>
              {t('cancel')}
            </Button>
            <Button
              variant="destructive"
              loading={revokeSession.isPending || revokeOthers.isPending}
              onClick={() => void confirmRevoke()}
            >
              {t('revoke')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {reauthentication.dialog}
    </>
  );
}
