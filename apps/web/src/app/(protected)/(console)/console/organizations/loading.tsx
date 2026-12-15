import { Skeleton } from '@/components/ui/skeleton';
import { getT } from '@/i18n/server';

/** Streams inside the console shell while the organization directory resolves its list. */
export default async function OrganizationsLoading() {
  const t = await getT('common');

  return (
    <div
      className="mx-auto w-full max-w-6xl px-4 py-6 sm:px-6 lg:px-8 lg:py-8"
      role="status"
      aria-busy="true"
    >
      <span className="sr-only">{t('loading')}</span>
      <div className="space-y-2 border-b pb-6">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-4 w-80 max-w-full" />
      </div>
      <div className="mt-6 space-y-3 rounded-md border p-4">
        <Skeleton className="h-8 w-full" />
        <Skeleton className="h-10 w-full" />
        <Skeleton className="h-10 w-full" />
      </div>
    </div>
  );
}
