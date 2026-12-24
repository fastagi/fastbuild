import 'server-only';

import { cache } from 'react';

import { organizationKeys } from '@/features/organization/query-keys';
import {
  parseOrganizationContextResponse,
  parseOrganizationPageResponse,
} from '@/features/organization/services/organization-service';
import { loadRouteData, loadRouteEnvelope, type ServerQuery } from '@/server/query/prefetch';
import { listOrganizationsRoute, resolveOrganizationContextRoute } from './organization-route';

// `cache` scopes each result to one server render, so the console shell and the page share one
// upstream call. The paging matches the `organizationService.list()` defaults.
const loadOrganizationPage = cache(async () =>
  parseOrganizationPageResponse(
    await loadRouteEnvelope(listOrganizationsRoute, '/api/organizations?page=1&per_page=100')
  )
);

const loadOrganizationContext = cache(async (organizationId: number) =>
  parseOrganizationContextResponse(
    await loadRouteData(resolveOrganizationContextRoute, '/api/organization-context', {
      headers: { 'organization-id': String(organizationId) },
    })
  )
);

/** Server counterpart of `useOrganizations()`. */
export function organizationListQuery(): ServerQuery {
  return { queryKey: organizationKeys.list(), load: loadOrganizationPage };
}

/** Server counterpart of `useOrganizationContext(organizationId)`. */
export function organizationContextQuery(organizationId: number): ServerQuery {
  return {
    queryKey: organizationKeys.context(organizationId),
    load: () => loadOrganizationContext(organizationId),
  };
}
