import 'server-only';

import { usageKeys } from '@/features/usage/query-keys';
import { parseUserUsage } from '@/features/usage/services/usage-service';
import { loadRouteData, type ServerQuery } from '@/server/query/prefetch';
import { userUsageRoute } from './usage-route';

/** Server counterpart of `useUserUsage()`. */
export function userUsageQuery(): ServerQuery {
  return {
    queryKey: usageKeys.user(),
    load: async () => parseUserUsage(await loadRouteData(userUsageRoute, '/api/usage/user')),
  };
}
