import { HydrationBoundary } from '@tanstack/react-query';
import { notFound } from 'next/navigation';

import { isWebFeatureEnabled } from '@/config/features';
import { OrganizationDirectory } from '@/features/organization/components/organization-directory';
import { organizationListQuery } from '@/features/organization/server/organization-prefetch';
import { prefetchRouteQueries } from '@/server/query/prefetch';

export default async function OrganizationsPage() {
  if (!isWebFeatureEnabled('organization')) notFound();
  const state = await prefetchRouteQueries([organizationListQuery()]);

  return (
    <HydrationBoundary state={state}>
      <OrganizationDirectory />
    </HydrationBoundary>
  );
}
