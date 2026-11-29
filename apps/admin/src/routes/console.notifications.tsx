import { createFileRoute, redirect } from '@tanstack/react-router';
import * as z from 'zod/mini';
import { isOperatorFeatureEnabled } from '@/config/env';
import { NotificationDeliveriesPage } from '@/features/notification-deliveries/components/notification-deliveries-page';
import {
  notificationChannels,
  notificationDeliveryStatuses,
} from '@/features/notification-deliveries/types';

const searchSchema = z.object({
  status: z.catch(z.optional(z.enum(notificationDeliveryStatuses)), undefined),
  channel: z.catch(z.optional(z.enum(notificationChannels)), undefined),
  user_id: z.catch(z.optional(z.coerce.number().check(z.int(), z.positive())), undefined),
  page: z.catch(z.optional(z.coerce.number().check(z.int(), z.minimum(1))), undefined),
});

export const Route = createFileRoute('/console/notifications')({
  validateSearch: searchSchema,
  beforeLoad: () => {
    if (!isOperatorFeatureEnabled('notification')) {
      throw redirect({ to: '/console', replace: true });
    }
  },
  component: function NotificationDeliveriesRoute() {
    const search = Route.useSearch();
    const navigate = Route.useNavigate();
    return (
      <NotificationDeliveriesPage
        search={search}
        onSearchChange={(next) => void navigate({ search: next, replace: true })}
      />
    );
  },
});
