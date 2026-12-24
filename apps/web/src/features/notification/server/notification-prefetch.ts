import 'server-only';

import { notificationKeys } from '@/features/notification/query-keys';
import { parseNotificationStatus } from '@/features/notification/services/notification-service';
import { loadRouteData, type ServerQuery } from '@/server/query/prefetch';
import { getNotificationStatusRoute } from './notification-route';

/** Server counterpart of `useNotificationStatus()`. */
export function notificationStatusQuery(): ServerQuery {
  return {
    queryKey: notificationKeys.status(),
    load: async () =>
      parseNotificationStatus(
        await loadRouteData(getNotificationStatusRoute, '/api/notification-status')
      ),
  };
}
