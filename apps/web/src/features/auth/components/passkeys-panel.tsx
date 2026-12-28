'use client';

import { useMemo, useState, type FormEvent } from 'react';
import { AlertCircle, Fingerprint, Pencil, Plus, RotateCw, Trash2 } from 'lucide-react';
import { useLocale } from 'next-intl';
import { toast } from 'sonner';

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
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
import {
  useAddPasskey,
  useDeletePasskey,
  usePasskeys,
  usePasskeysAvailable,
  useRenamePasskey,
} from '@/features/auth/hooks/use-passkeys';
import {
  ReauthenticationCancelledError,
  useReauthentication,
} from '@/features/auth/hooks/use-reauthentication';
import { authService } from '@/features/auth/services/auth-service';
import type { Passkey } from '@/features/auth/types';
import { getAuthErrorCode, getAuthErrorStatus } from '@/features/auth/utils/auth-failure';
import { resolvePasskeyErrorKey } from '@/features/auth/utils/passkey-error';
import { ApiErrorCode } from '@/http/codes';
import { useT } from '@/i18n';

/** Lists and manages the user's passkeys. It renders nothing where passkeys are unavailable. */
export function PasskeysPanel() {
  const available = usePasskeysAvailable();
  return available ? <AvailablePasskeysPanel /> : null;
}

function AvailablePasskeysPanel() {
  const t = useT('settings.passkeys');
  const tErrors = useT('auth.passkeyErrors');
  const locale = useLocale();
  const passkeys = usePasskeys(true);
  const addPasskey = useAddPasskey();
  const reauthentication = useReauthentication();
  const [addError, setAddError] = useState<string | null>(null);
  const [renaming, setRenaming] = useState<Passkey | null>(null);
  const [deleting, setDeleting] = useState<Passkey | null>(null);
  const dateFormatter = useMemo(
    () => new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }),
    [locale]
  );

  const add = async () => {
    setAddError(null);
    try {
      await addPasskey.mutateAsync(() =>
        reauthentication.run(() => authService.beginPasskeyRegistration())
      );
      toast.success(t('added'));
    } catch (error) {
      if (error instanceof ReauthenticationCancelledError) return;
      setAddError(tErrors(resolvePasskeyErrorKey(error)));
    }
  };

  return (
    <>
      <Card className="max-w-2xl">
        <CardHeader className="flex flex-col gap-4 space-y-0 sm:flex-row sm:items-start sm:justify-between">
          <div className="space-y-1.5">
            <CardTitle className="flex items-center gap-2">
              <Fingerprint aria-hidden="true" className="size-5 text-primary" />
              {t('title')}
            </CardTitle>
            <CardDescription>{t('description')}</CardDescription>
          </div>
          <Button
            size="sm"
            variant="outline"
            icon={<Plus aria-hidden="true" className="size-4" />}
            loading={addPasskey.isPending}
            onClick={() => void add()}
          >
            {t('add')}
          </Button>
        </CardHeader>
        <CardContent className="space-y-4">
          {addError ? (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertDescription>{addError}</AlertDescription>
            </Alert>
          ) : null}
          {passkeys.isPending ? (
            <p className="text-sm text-muted-foreground">{t('loading')}</p>
          ) : passkeys.isError ? (
            <Alert variant="destructive">
              <AlertCircle aria-hidden="true" className="size-4" />
              <AlertTitle>{t('loadErrorTitle')}</AlertTitle>
              <AlertDescription className="flex items-center justify-between gap-4">
                <span>{t('loadError')}</span>
                <Button
                  size="xs"
                  variant="outline"
                  icon={<RotateCw aria-hidden="true" className="size-3" />}
                  onClick={() => void passkeys.refetch()}
                >
                  {t('retry')}
                </Button>
              </AlertDescription>
            </Alert>
          ) : passkeys.data.length === 0 ? (
            <p className="text-sm text-muted-foreground">{t('empty')}</p>
          ) : (
            <ul className="divide-y divide-border">
              {passkeys.data.map(passkey => (
                <li
                  key={passkey.id}
                  className="flex items-center justify-between gap-4 py-3 first:pt-0 last:pb-0"
                >
                  <div className="min-w-0 space-y-1 text-sm">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium break-words">{passkey.name}</span>
                      {passkey.synced ? <Badge variant="outline">{t('synced')}</Badge> : null}
                    </div>
                    <p className="text-muted-foreground">
                      {passkey.last_used_at
                        ? t('timesUsed', {
                            created: dateFormatter.format(new Date(passkey.created_at)),
                            lastUsed: dateFormatter.format(new Date(passkey.last_used_at)),
                          })
                        : t('timesUnused', {
                            created: dateFormatter.format(new Date(passkey.created_at)),
                          })}
                    </p>
                  </div>
                  <div className="flex shrink-0 gap-1">
                    <Button
                      isIcon
                      size="sm"
                      variant="ghost"
                      aria-label={t('renamePasskey', { name: passkey.name })}
                      title={t('rename')}
                      onClick={() => setRenaming(passkey)}
                    >
                      <Pencil aria-hidden="true" className="size-4" />
                    </Button>
                    <Button
                      isIcon
                      size="sm"
                      variant="ghost"
                      aria-label={t('deletePasskey', { name: passkey.name })}
                      title={t('delete')}
                      onClick={() => setDeleting(passkey)}
                    >
                      <Trash2 aria-hidden="true" className="size-4" />
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      {renaming ? (
        <RenamePasskeyDialog passkey={renaming} onClose={() => setRenaming(null)} />
      ) : null}
      {deleting ? (
        <DeletePasskeyDialog
          passkey={deleting}
          last={passkeys.data?.length === 1}
          run={reauthentication.run}
          onClose={() => setDeleting(null)}
        />
      ) : null}
      {reauthentication.dialog}
    </>
  );
}

function RenamePasskeyDialog({ passkey, onClose }: { passkey: Passkey; onClose: () => void }) {
  const t = useT('settings.passkeys');
  const renamePasskey = useRenamePasskey();
  const [name, setName] = useState(passkey.name);
  const [error, setError] = useState<'nameRequired' | 'renameError' | null>(null);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setError('nameRequired');
      return;
    }
    setError(null);
    try {
      await renamePasskey.mutateAsync({ id: passkey.id, name: trimmed });
      onClose();
    } catch {
      setError('renameError');
    }
  };

  return (
    <Dialog open onOpenChange={open => !open && !renamePasskey.isPending && onClose()}>
      <DialogContent size="sm">
        <DialogHeader>
          <DialogTitle>{t('renameTitle')}</DialogTitle>
          <DialogDescription>{t('renameDescription')}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} noValidate>
          <DialogBody className="space-y-2">
            <Label htmlFor="passkey-name">{t('name')}</Label>
            <Input
              id="passkey-name"
              autoComplete="off"
              maxLength={64}
              value={name}
              disabled={renamePasskey.isPending}
              errorText={error ? t(error) : undefined}
              onChange={event => {
                setName(event.target.value);
                setError(null);
              }}
            />
          </DialogBody>
          <DialogFooter className="mt-4">
            <Button
              type="button"
              variant="outline"
              disabled={renamePasskey.isPending}
              onClick={onClose}
            >
              {t('cancel')}
            </Button>
            <Button type="submit" loading={renamePasskey.isPending}>
              {t('save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

interface DeletePasskeyDialogProps {
  passkey: Passkey;
  last: boolean;
  run: ReturnType<typeof useReauthentication>['run'];
  onClose: () => void;
}

function DeletePasskeyDialog({ passkey, last, run, onClose }: DeletePasskeyDialogProps) {
  const t = useT('settings.passkeys');
  const tAuth = useT('auth');
  const deletePasskey = useDeletePasskey();

  const confirmDelete = async () => {
    try {
      await run(() => deletePasskey.mutateAsync(passkey.id));
    } catch (error) {
      if (error instanceof ReauthenticationCancelledError) return;
      // Already deleted elsewhere is what the user asked for.
      if (getAuthErrorStatus(error) !== 404) {
        toast.error(
          getAuthErrorCode(error) === ApiErrorCode.AUTH_LAST_SIGN_IN_METHOD
            ? tAuth('lastSignInMethod')
            : t('deleteError')
        );
        return;
      }
    }
    toast.success(t('deleted'));
    onClose();
  };

  return (
    <Dialog open onOpenChange={open => !open && onClose()}>
      <DialogContent size="sm">
        <DialogHeader>
          <DialogTitle>{t('deleteTitle', { name: passkey.name })}</DialogTitle>
          <DialogDescription>
            {last ? t('deleteLastDescription') : t('deleteDescription')}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t('cancel')}
          </Button>
          <Button
            variant="destructive"
            loading={deletePasskey.isPending}
            onClick={() => void confirmDelete()}
          >
            {t('delete')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
