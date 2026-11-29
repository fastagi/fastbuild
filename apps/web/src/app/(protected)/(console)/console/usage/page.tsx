import { HydrationBoundary } from '@tanstack/react-query';
import { notFound } from 'next/navigation';

import { isWebFeatureEnabled } from '@/config/features';
import { UserUsagePanel } from '@/features/usage/components/usage-panel';
import { userUsageQuery } from '@/features/usage/server/usage-prefetch';
import { getT } from '@/i18n/server';
import { prefetchRouteQueries } from '@/server/query/prefetch';

export default async function UsagePage() {
  if (!isWebFeatureEnabled('usage')) notFound();
  const [t, state] = await Promise.all([getT('usage'), prefetchRouteQueries([userUsageQuery()])]);

  return (
    <div className="mx-auto w-full max-w-6xl px-4 py-6 sm:px-6 lg:py-8">
      <div className="border-b pb-5">
        <h1 className="text-2xl font-semibold">{t('title')}</h1>
        <p className="mt-1 text-sm text-muted-foreground">{t('description')}</p>
      </div>
      <div className="pt-5">
        <HydrationBoundary state={state}>
          <UserUsagePanel />
        </HydrationBoundary>
      </div>
    </div>
  );
}
