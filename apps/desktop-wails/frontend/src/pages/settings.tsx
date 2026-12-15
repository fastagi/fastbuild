import { Button, Card, Switch } from '@fastbuild/ui';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { t } from '@/i18n';
import { Failure, Row } from '@/layout.tsx';
import { api, type Settings } from '@/lib/api.ts';

const themes = ['system', 'light', 'dark'] as const;

export function SettingsPage() {
  const client = useQueryClient();
  const { data, error } = useQuery({ queryKey: ['settings'], queryFn: () => api.settings.get() });
  const update = useMutation({
    mutationFn: (settings: Settings) => api.settings.update(settings),
    onSettled: () => client.invalidateQueries({ queryKey: ['settings'] }),
  });
  if (!data) return error ? <Failure error={error} /> : <p>{t('loading')}</p>;
  return (
    <div className="flex flex-col gap-4">
      <Card>
        <Row label={t('settings.theme')}>
          <div className="flex gap-2" role="group" aria-label={t('settings.theme')}>
            {themes.map((theme) => (
              <Button
                key={theme}
                size="sm"
                variant={data.theme === theme ? 'default' : 'outline'}
                aria-pressed={data.theme === theme}
                disabled={update.isPending}
                onClick={() => update.mutate({ ...data, theme })}
              >
                {t(`settings.theme.${theme}`)}
              </Button>
            ))}
          </div>
        </Row>
        <Row label={t('settings.keep')} hint={t('settings.keepHint')}>
          <Switch
            aria-label={t('settings.keep')}
            checked={data.keep_running}
            disabled={update.isPending}
            onCheckedChange={(checked) => update.mutate({ ...data, keep_running: checked })}
          />
        </Row>
      </Card>
      <Failure error={update.error} />
    </div>
  );
}
