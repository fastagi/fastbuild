import { Button, Card, EmptyState, Input, Label } from '@fastbuild/ui';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { type FormEvent, useState } from 'react';
import { locale, t } from '@/i18n';
import { Failure, Row } from '@/layout.tsx';
import { api } from '@/lib/api.ts';

export function SecretsPage() {
  const client = useQueryClient();
  const [name, setName] = useState('');
  const [value, setValue] = useState('');
  const [confirming, setConfirming] = useState('');
  const refresh = () => client.invalidateQueries({ queryKey: ['secrets'] });

  const secrets = useQuery({ queryKey: ['secrets'], queryFn: () => api.secrets.list() });
  const save = useMutation({
    mutationFn: () => api.secrets.save(name.trim(), value),
    onSuccess: () => {
      setName('');
      setValue('');
      return refresh();
    },
  });
  const remove = useMutation({
    mutationFn: (target: string) => api.secrets.remove(target),
    onSuccess: refresh,
  });

  function submit(event: FormEvent) {
    event.preventDefault();
    remove.reset();
    save.mutate();
  }

  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-muted-foreground">{t('secrets.hint')}</p>
      <form onSubmit={submit} className="flex items-end gap-3">
        <div className="flex flex-1 flex-col gap-2">
          <Label htmlFor="secret-name">{t('secrets.name')}</Label>
          <Input
            id="secret-name"
            autoComplete="off"
            spellCheck={false}
            value={name}
            onChange={(event) => setName(event.target.value)}
          />
        </div>
        <div className="flex flex-1 flex-col gap-2">
          <Label htmlFor="secret-value">{t('secrets.value')}</Label>
          <Input
            id="secret-value"
            type="password"
            autoComplete="off"
            value={value}
            onChange={(event) => setValue(event.target.value)}
          />
        </div>
        <Button type="submit" loading={save.isPending} disabled={!name.trim() || !value}>
          {t('secrets.save')}
        </Button>
      </form>
      <Failure error={save.error ?? remove.error ?? secrets.error} />
      {secrets.data?.length === 0 ? (
        <EmptyState title={t('secrets.empty')} description={t('secrets.emptyHint')} />
      ) : null}
      {secrets.data?.length ? (
        <Card>
          {secrets.data.map((secret) => {
            const armed = confirming === secret.name;
            const action = t(armed ? 'secrets.confirm' : 'secrets.delete');
            return (
              <Row
                key={secret.name}
                label={secret.name}
                hint={`${t('secrets.updated')} ${new Date(secret.updated_at).toLocaleString(locale)}`}
              >
                <Button
                  size="sm"
                  variant={armed ? 'destructive' : 'outline'}
                  aria-label={`${action} ${secret.name}`}
                  loading={remove.isPending && remove.variables === secret.name}
                  onBlur={() => setConfirming('')}
                  onClick={() => (armed ? remove.mutate(secret.name) : setConfirming(secret.name))}
                >
                  {action}
                </Button>
              </Row>
            );
          })}
        </Card>
      ) : null}
    </div>
  );
}
