import type { PropsWithChildren } from 'react';
import { HydrationBoundary } from '@tanstack/react-query';
import { getMessages } from 'next-intl/server';

import { CLIENT_MESSAGE_NAMESPACES } from '@/i18n/client-message-namespaces';
import { selectMessageNamespaces } from '@/i18n/message-selection';
import { RouteMessagesProvider } from '@/i18n/route-messages-provider';
import { isWebFeatureEnabled } from '@/config/features';
import { notificationStatusQuery } from '@/features/notification/server/notification-prefetch';
import { organizationListQuery } from '@/features/organization/server/organization-prefetch';
import { prefetchRouteQueries } from '@/server/query/prefetch';

export default async function ConsoleRouteGroupLayout({ children }: PropsWithChildren) {
  const organizationEnabled = isWebFeatureEnabled('organization');
  const notificationEnabled = isWebFeatureEnabled('notification');
  const namespaces = [
    ...CLIENT_MESSAGE_NAMESPACES.console,
    ...(notificationEnabled ? CLIENT_MESSAGE_NAMESPACES.notification : []),
    ...(isWebFeatureEnabled('asset') ? CLIENT_MESSAGE_NAMESPACES.asset : []),
  ];
  // The console shell reads these two queries on every route: the organization switcher and the
  // notification badge. Resolving them here puts both in the first HTML response.
  const [allMessages, shellState] = await Promise.all([
    getMessages(),
    prefetchRouteQueries([
      organizationEnabled && organizationListQuery(),
      notificationEnabled && notificationStatusQuery(),
    ]),
  ]);
  const messages = selectMessageNamespaces(allMessages, namespaces);

  return (
    <RouteMessagesProvider additionalMessages={messages}>
      <HydrationBoundary state={shellState}>{children}</HydrationBoundary>
    </RouteMessagesProvider>
  );
}
