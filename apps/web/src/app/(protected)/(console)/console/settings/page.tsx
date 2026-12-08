import { lazy, Suspense } from 'react';
import { HydrationBoundary } from '@tanstack/react-query';
import { KeyRound, ShieldCheck, SlidersHorizontal } from 'lucide-react';

import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { isWebFeatureEnabled } from '@/config/features';
import { ApiKeyPanel } from '@/features/api-key';
import { userSettingsQuery } from '@/features/setting/server/setting-prefetch';
import { getT } from '@/i18n/server';
import { prefetchRouteQueries } from '@/server/query/prefetch';

const UserSettingPanel = lazy(async () => {
  const feature = await import('@/features/setting/components/user-setting-panel');
  return { default: feature.UserSettingPanel };
});

const MfaSecurityPanel = lazy(async () => {
  const feature = await import('@/features/auth/components/mfa-security-panel');
  return { default: feature.MfaSecurityPanel };
});

/**
 * Replaceable settings surface for the starter console.
 */
export default async function SettingsPage() {
  const settingEnabled = isWebFeatureEnabled('setting');
  // Only the tab that opens first is resolved on the server; the other tabs fetch when selected.
  const [t, state] = await Promise.all([
    getT('settings'),
    prefetchRouteQueries([settingEnabled && userSettingsQuery()]),
  ]);

  return (
    <div className="mx-auto w-full max-w-5xl flex-1 px-4 py-6 sm:px-6 lg:py-8">
      <h1 className="text-2xl font-semibold">{t('title')}</h1>

      <Tabs defaultValue={settingEnabled ? 'preferences' : 'api'} className="mt-5">
        <TabsList className="max-w-full overflow-x-auto">
          {settingEnabled ? (
            <TabsTrigger value="preferences">
              <SlidersHorizontal aria-hidden="true" />
              {t('tabs.preferences')}
            </TabsTrigger>
          ) : null}
          <TabsTrigger value="security">
            <ShieldCheck aria-hidden="true" />
            {t('tabs.security')}
          </TabsTrigger>
          <TabsTrigger value="api">
            <KeyRound aria-hidden="true" />
            {t('tabs.api')}
          </TabsTrigger>
        </TabsList>

        {settingEnabled ? (
          <TabsContent value="preferences" className="pt-5">
            <HydrationBoundary state={state}>
              <Suspense fallback={<UserSettingPanelFallback />}>
                <UserSettingPanel />
              </Suspense>
            </HydrationBoundary>
          </TabsContent>
        ) : null}

        <TabsContent value="security" className="pt-5">
          <Suspense fallback={<UserSettingPanelFallback />}>
            <MfaSecurityPanel />
          </Suspense>
        </TabsContent>

        <TabsContent value="api" className="pt-5">
          <ApiKeyPanel />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function UserSettingPanelFallback() {
  return (
    <div className="max-w-2xl space-y-5 py-2" aria-hidden="true">
      <Skeleton className="h-14 w-full" />
      <Skeleton className="h-20 w-full" />
      <Skeleton className="h-20 w-full" />
    </div>
  );
}
