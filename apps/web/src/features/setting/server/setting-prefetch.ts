import 'server-only';

import { settingKeys } from '@/features/setting/query-keys';
import { parseUserSettings } from '@/features/setting/services/setting-service';
import { loadRouteData, type ServerQuery } from '@/server/query/prefetch';
import { userSettingsRoute } from './setting-route';

/** Server counterpart of `useUserSettings()`. */
export function userSettingsQuery(): ServerQuery {
  return {
    queryKey: settingKeys.user(),
    load: async () => parseUserSettings(await loadRouteData(userSettingsRoute, '/api/settings/user')),
  };
}
