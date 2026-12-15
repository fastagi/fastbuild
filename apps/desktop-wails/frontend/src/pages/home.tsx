import { Card, StatusDot } from '@fastbuild/ui';
import { useQuery } from '@tanstack/react-query';
import { t } from '@/i18n';
import { Failure, Row } from '@/layout.tsx';
import { api } from '@/lib/api.ts';

export function HomePage() {
  const { data, error } = useQuery({
    queryKey: ['system'],
    queryFn: () => api.system.info(),
    refetchInterval: 5000,
  });
  if (!data) return error ? <Failure error={error} /> : <p>{t('loading')}</p>;
  const running = data.server_address !== '';
  return (
    <Card>
      <Row
        label={t('home.server')}
        hint={running ? `http://${data.server_address}` : t('home.stopped')}
      >
        {running ? <StatusDot tone="success" label={t('home.running')} /> : null}
      </Row>
      <Row label={t('home.version')}>{data.version}</Row>
      <Row label={t('home.data')}>
        <span className="text-xs break-all text-muted-foreground select-text">{data.data_dir}</span>
      </Row>
    </Card>
  );
}
