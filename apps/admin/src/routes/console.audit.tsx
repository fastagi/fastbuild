import { createFileRoute, redirect } from '@tanstack/react-router';
import * as z from 'zod/mini';
import { isFeatureEnabled } from '@/config/env';
import { AuditPage } from '@/features/audit/components/audit-page';

const day = z.catch(z.optional(z.string().check(z.regex(/^\d{4}-\d{2}-\d{2}$/))), undefined);

const searchSchema = z.object({
  action: z.catch(z.optional(z.string().check(z.trim(), z.maxLength(120))), undefined),
  user_id: z.catch(z.optional(z.coerce.number().check(z.int(), z.positive())), undefined),
  from: day,
  to: day,
  cursor: z.catch(z.optional(z.string().check(z.maxLength(128))), undefined),
});

export const Route = createFileRoute('/console/audit')({
  validateSearch: searchSchema,
  beforeLoad: () => {
    if (!isFeatureEnabled('operator')) {
      throw redirect({ to: '/console', replace: true });
    }
  },
  component: function AuditRoute() {
    const search = Route.useSearch();
    const navigate = Route.useNavigate();
    return (
      <AuditPage
        search={search}
        onSearchChange={(next) => void navigate({ search: next, replace: true })}
      />
    );
  },
});
