import { createFileRoute, redirect } from '@tanstack/react-router';
import * as z from 'zod/mini';
import { isOperatorFeatureEnabled } from '@/config/env';
import { OrganizationsPage } from '@/features/organizations/components/organizations-page';

const searchSchema = z.object({
  q: z.catch(z.optional(z.string().check(z.trim(), z.maxLength(100))), undefined),
  page: z.catch(z.optional(z.coerce.number().check(z.int(), z.minimum(1))), undefined),
});

export const Route = createFileRoute('/console/organizations/')({
  validateSearch: searchSchema,
  beforeLoad: () => {
    if (!isOperatorFeatureEnabled('organization')) {
      throw redirect({ to: '/console', replace: true });
    }
  },
  component: function OrganizationsRoute() {
    const search = Route.useSearch();
    const navigate = Route.useNavigate();
    return (
      <OrganizationsPage
        search={search}
        onSearchChange={(next) => void navigate({ search: next, replace: true })}
        onOpen={(organizationId) =>
          void navigate({
            to: '/console/organizations/$organizationId',
            params: { organizationId: String(organizationId) },
          })
        }
      />
    );
  },
});
