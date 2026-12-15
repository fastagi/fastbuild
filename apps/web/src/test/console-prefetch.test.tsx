import type { ReactNode } from 'react';
import { HydrationBoundary, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import { NextIntlClientProvider, type AbstractIntlMessages } from 'next-intl';
import { afterAll, beforeEach, describe, expect, it, vi } from 'vitest';

const environment = vi.hoisted(() => {
  const keys = [
    'API_ADAPTER_ENABLED',
    'MOCK_BFF_ENABLED',
    'NEXT_PUBLIC_API_URL',
    'NEXT_PUBLIC_APP_URL',
    'NEXT_PUBLIC_OPTIONAL_FEATURES',
  ] as const;
  const original = Object.fromEntries(keys.map(key => [key, process.env[key]]));
  // The modules under test read their environment at import time: development mock BFF.
  delete process.env.API_ADAPTER_ENABLED;
  process.env.MOCK_BFF_ENABLED = 'true';
  process.env.NEXT_PUBLIC_API_URL = '/api';
  process.env.NEXT_PUBLIC_APP_URL = 'https://app.example.com';
  process.env.NEXT_PUBLIC_OPTIONAL_FEATURES = 'organization,notification';
  return { keys, original };
});
const getSessionUser = vi.hoisted(() => vi.fn());
const runtimeMode = vi.hoisted(() => ({ override: undefined as string | undefined }));

vi.mock('next/headers', () => ({
  cookies: async () => ({ get: vi.fn(), set: vi.fn() }),
  headers: async () => new Headers({ 'x-request-id': 'req_prefetch' }),
}));
vi.mock('@/features/auth/server/session', async importOriginal => {
  const original = await importOriginal<typeof import('@/features/auth/server/session')>();
  return { ...original, getSessionUser };
});
vi.mock('@/features/auth/server/auth-runtime', async importOriginal => {
  const original = await importOriginal<typeof import('@/features/auth/server/auth-runtime')>();
  return {
    ...original,
    getAuthRuntimeMode: () => runtimeMode.override ?? original.getAuthRuntimeMode(),
  };
});

import OrganizationPage from '@/app/(protected)/(console)/console/organizations/[organizationId]/page';
import OrganizationsPage from '@/app/(protected)/(console)/console/organizations/page';
import { createQueryClient } from '@/config/query-client';
import { OrganizationSwitcher } from '@/features/organization/components/organization-switcher';
import { organizationKeys } from '@/features/organization/query-keys';
import {
  organizationContextQuery,
  organizationListQuery,
} from '@/features/organization/server/organization-prefetch';
import * as organizationRoute from '@/features/organization/server/organization-route';
import request from '@/http/request';
import { messages } from '@/i18n/modules';
import { prefetchRouteQueries } from '@/server/query/prefetch';

const owner = { id: 'demo-admin', email: 'admin@example.com', name: 'Admin User' };
const stranger = { id: 'stranger', email: 'stranger@example.com', name: 'Stranger' };

/** Mounts a server-rendered tree in a fresh browser cache, as the protected layout does. */
function renderInBrowser(tree: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en-US" messages={messages as unknown as AbstractIntlMessages}>
      <QueryClientProvider client={createQueryClient()}>{tree}</QueryClientProvider>
    </NextIntlClientProvider>
  );
}

function spyOnBrowserRequests() {
  const pending = new Promise<never>(() => {});
  return [
    vi.spyOn(request, 'get').mockReturnValue(pending),
    vi.spyOn(request, 'getEnvelope').mockReturnValue(pending),
  ];
}

/** Lets a mount-time fetch start, if any query decided it needs one. */
async function settleMount() {
  await new Promise(resolve => setTimeout(resolve, 20));
}

describe('console server prefetch', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    getSessionUser.mockReset();
    runtimeMode.override = undefined;
  });

  afterAll(() => {
    for (const key of environment.keys) {
      const value = environment.original[key];
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  });

  it('renders the prefetched organization list without a browser request on mount', async () => {
    getSessionUser.mockResolvedValue(owner);
    const browserRequests = spyOnBrowserRequests();

    renderInBrowser(await OrganizationsPage());

    // Synchronous: the row is in the first render, not behind the pending skeleton.
    expect(screen.getByText('FastBuild Demo')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Open FastBuild Demo' })).toHaveAttribute(
      'href',
      '/console/organizations/1'
    );
    await settleMount();
    for (const spy of browserRequests) expect(spy).not.toHaveBeenCalled();
  });

  it('renders the prefetched organization context without a browser request on mount', async () => {
    getSessionUser.mockResolvedValue(owner);
    const browserRequests = spyOnBrowserRequests();

    renderInBrowser(await OrganizationPage({ params: Promise.resolve({ organizationId: '1' }) }));

    expect(screen.getByRole('heading', { level: 1, name: 'FastBuild Demo' })).toBeInTheDocument();
    await settleMount();
    for (const spy of browserRequests) expect(spy).not.toHaveBeenCalled();
  });

  it('feeds the console shell switcher from the same list key', async () => {
    getSessionUser.mockResolvedValue(owner);
    const browserRequests = spyOnBrowserRequests();
    const state = await prefetchRouteQueries([organizationListQuery()]);

    expect(state.queries.map(query => query.queryKey)).toEqual([organizationKeys.list()]);
    renderInBrowser(
      <HydrationBoundary state={state}>
        <OrganizationSwitcher />
      </HydrationBoundary>
    );
    await settleMount();
    for (const spy of browserRequests) expect(spy).not.toHaveBeenCalled();
  });

  it('falls back to the browser fetch when the request has no session', async () => {
    getSessionUser.mockResolvedValue(null);
    const [, getEnvelope] = spyOnBrowserRequests();

    const page = await OrganizationsPage();
    renderInBrowser(page);

    expect(screen.queryByText('FastBuild Demo')).not.toBeInTheDocument();
    await waitFor(() =>
      expect(getEnvelope).toHaveBeenCalledWith('/organizations', {
        params: { page: 1, per_page: 100 },
      })
    );
  });

  it('falls back when the route function throws instead of failing the page', async () => {
    getSessionUser.mockRejectedValue(new Error('cookie store unavailable'));

    await expect(
      prefetchRouteQueries([organizationListQuery(), organizationContextQuery(1)])
    ).resolves.toEqual({ mutations: [], queries: [] });
  });

  it('builds every result from the session of the request being rendered', async () => {
    getSessionUser.mockResolvedValue(owner);
    const ownerState = await prefetchRouteQueries([
      organizationListQuery(),
      organizationContextQuery(1),
    ]);
    expect(ownerState.queries).toHaveLength(2);

    // The next request belongs to someone else: nothing of the owner's may carry over.
    getSessionUser.mockResolvedValue(stranger);
    const strangerState = await prefetchRouteQueries([
      organizationListQuery(),
      organizationContextQuery(1),
    ]);

    expect(JSON.stringify(strangerState)).not.toContain('FastBuild Demo');
    expect(strangerState.queries.map(query => query.queryKey)).toEqual([organizationKeys.list()]);
    expect(strangerState.queries[0]?.state.data).toMatchObject({ items: [] });

    getSessionUser.mockResolvedValue(null);
    await expect(prefetchRouteQueries([organizationListQuery()])).resolves.toMatchObject({
      queries: [],
    });
  });

  it('does not prefetch when the browser owns the session against another API', async () => {
    getSessionUser.mockResolvedValue(owner);
    runtimeMode.override = 'client-session';
    const listRoute = vi.spyOn(organizationRoute, 'listOrganizationsRoute');

    await expect(prefetchRouteQueries([organizationListQuery()])).resolves.toMatchObject({
      queries: [],
    });
    expect(listRoute).not.toHaveBeenCalled();
    expect(getSessionUser).not.toHaveBeenCalled();
  });
});
