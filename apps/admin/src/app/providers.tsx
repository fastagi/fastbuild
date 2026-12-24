import { lazy, Suspense, type ComponentProps, type ComponentType } from 'react';
import { QueryClientProvider } from '@tanstack/react-query';
import { RouterProvider } from '@tanstack/react-router';
import { queryClient } from '@/app/query-client';
import { router } from '@/app/router';
import { recoverCsrfToken } from '@/features/operator-session/hooks/use-operator-session';
import type { Toaster as ToasterComponent } from '@/components/ui/sonner';
import { ThemeSync } from '@/features/preferences/components/theme-sync';
import { useResolvedTheme } from '@/features/preferences/hooks/use-resolved-theme';
import { csrf } from '@/http/client';

csrf.onRejected(recoverCsrfToken);

// Nothing toasts before a route page has loaded, and sonner replays the toasts raised before its
// Toaster mounted, so the toast runtime stays out of the entry. A failed load only loses toasts.
const Toaster = lazy(
  (): Promise<{ default: ComponentType<ComponentProps<typeof ToasterComponent>> }> =>
    import('@/components/ui/sonner').then(
      (module) => ({ default: module.Toaster }),
      () => ({ default: () => null }),
    ),
);

export function AppProviders() {
  return (
    <QueryClientProvider client={queryClient}>
      <ThemeSync />
      <RouterProvider router={router} />
      <Suspense fallback={null}>
        <ThemedToaster />
      </Suspense>
    </QueryClientProvider>
  );
}

function ThemedToaster() {
  const dark = useResolvedTheme();
  return <Toaster theme={dark ? 'dark' : 'light'} position="bottom-right" />;
}
