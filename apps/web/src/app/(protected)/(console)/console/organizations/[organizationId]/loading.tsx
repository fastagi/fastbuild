import { Skeleton } from '@/components/ui/skeleton';
import { getT } from '@/i18n/server';

/** Streams inside the console shell while one organization resolves its verified context. */
export default async function OrganizationLoading() {
  const t = await getT('common');

  return (
    <div
      className="mx-auto w-full max-w-4xl space-y-5 px-4 py-8 sm:px-6"
      role="status"
      aria-busy="true"
    >
      <span className="sr-only">{t('loading')}</span>
      <Skeleton className="h-8 w-32" />
      <Skeleton className="h-20 w-full" />
      <Skeleton className="h-10 w-full max-w-xl" />
      <Skeleton className="h-10 w-full max-w-xl" />
    </div>
  );
}
