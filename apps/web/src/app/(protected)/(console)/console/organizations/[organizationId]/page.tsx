import { HydrationBoundary } from '@tanstack/react-query';
import { notFound } from 'next/navigation';

import { isWebFeatureEnabled } from '@/config/features';
import { OrganizationOverview } from '@/features/organization/components/organization-overview';
import { organizationRouteIdSchema } from '@/features/organization/schemas';
import { organizationContextQuery } from '@/features/organization/server/organization-prefetch';
import { prefetchRouteQueries } from '@/server/query/prefetch';

interface OrganizationPageProps {
  params: Promise<{ organizationId: string }>;
}

export default async function OrganizationPage({ params }: OrganizationPageProps) {
  if (!isWebFeatureEnabled('organization')) notFound();
  const result = organizationRouteIdSchema.safeParse((await params).organizationId);
  if (!result.success) notFound();
  // The first view is the profile tab, which only needs the verified organization context.
  const state = await prefetchRouteQueries([organizationContextQuery(result.data)]);

  return (
    <HydrationBoundary state={state}>
      <OrganizationOverview organizationId={result.data} />
    </HydrationBoundary>
  );
}
