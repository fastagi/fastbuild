import { createFileRoute, redirect } from '@tanstack/react-router';
import * as z from 'zod/mini';
import { isFeatureEnabled } from '@/config/env';
import { UsersPage } from '@/features/users/components/users-page';
import { userStatusFilters } from '@/features/users/types';

const searchSchema = z.object({
  q: z.catch(z.optional(z.string().check(z.trim(), z.maxLength(100))), undefined),
  status: z.catch(z.optional(z.enum(userStatusFilters)), undefined),
  page: z.catch(z.optional(z.coerce.number().check(z.int(), z.minimum(1))), undefined),
});

export const Route = createFileRoute('/console/users')({
  validateSearch: searchSchema,
  beforeLoad: () => {
    if (!isFeatureEnabled('operator')) {
      throw redirect({ to: '/console', replace: true });
    }
  },
  component: function UsersRoute() {
    const search = Route.useSearch();
    const navigate = Route.useNavigate();
    return (
      <UsersPage
        search={search}
        onSearchChange={(next) => void navigate({ search: next, replace: true })}
      />
    );
  },
});
