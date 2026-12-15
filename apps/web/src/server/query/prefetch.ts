import 'server-only';

import { headers } from 'next/headers';
import {
  dehydrate,
  QueryClient,
  type DehydratedState,
  type QueryKey,
} from '@tanstack/react-query';

import { env } from '@/config/env';
import { serverEnv } from '@/config/server-env';
import { getAuthRuntimeMode } from '@/features/auth/server/auth-runtime';

/** One client query a Server Component can resolve through a feature's server route function. */
export interface ServerQuery {
  /** Must equal the key the client hook passes to `useQuery`. */
  queryKey: QueryKey;
  /** Resolves the value the client `queryFn` would return, or throws. */
  load: () => Promise<unknown>;
}

type RouteFunction = (request: Request) => Promise<Response>;

interface RouteRequestOptions {
  headers?: Readonly<Record<string, string>>;
}

/**
 * Resolves console queries during the server render and returns them for `HydrationBoundary`.
 *
 * Every call creates its own `QueryClient`, and each `load` authenticates through the cookies of
 * the request being rendered, so no state is shared between requests or users. A query that fails
 * for any reason (no session, upstream error, invalid payload) is left out of the result; the
 * client hook then fetches it after hydration exactly as it does without a prefetch.
 */
export async function prefetchRouteQueries(
  queries: ReadonlyArray<ServerQuery | false | null | undefined>
): Promise<DehydratedState> {
  const queryClient = new QueryClient();
  const enabledQueries = queries.filter(query => !!query);

  // A client-owned session talks to an API this server cannot authenticate against.
  if (enabledQueries.length > 0 && getAuthRuntimeMode() !== 'client-session') {
    await Promise.all(
      enabledQueries.map(({ queryKey, load }) =>
        // `prefetchQuery` never rejects, and `dehydrate` only keeps successful queries.
        queryClient.prefetchQuery({ queryKey, queryFn: load, retry: false })
      )
    );
  }

  const state = dehydrate(queryClient);
  queryClient.clear();
  return state;
}

/** Calls a feature route function in-process and returns the `data` of its success envelope. */
export async function loadRouteData(
  route: RouteFunction,
  path: `/api/${string}`,
  options?: RouteRequestOptions
): Promise<unknown> {
  const envelope = await loadRouteEnvelope(route, path, options);
  return (envelope as { data?: unknown }).data;
}

/** Calls a feature route function in-process and returns its whole success envelope. */
export async function loadRouteEnvelope(
  route: RouteFunction,
  path: `/api/${string}`,
  options: RouteRequestOptions = {}
): Promise<unknown> {
  const response = await route(await routeRequest(path, options));
  if (!response.ok) {
    throw new Error(`Prefetch of ${path} failed with status ${response.status}`);
  }
  return response.json();
}

/**
 * Builds the request a route function would receive from the browser. Only the diagnostic headers
 * the Go API adapter reads are carried over; authentication comes from `cookies()`.
 */
async function routeRequest(path: string, options: RouteRequestOptions): Promise<Request> {
  const incoming = await headers();
  const forwarded = new Headers({ accept: 'application/json' });
  const forwardedNames = ['x-request-id', serverEnv.API_CLIENT_IP_HEADER].filter(name => !!name);

  for (const name of forwardedNames as string[]) {
    const value = incoming.get(name);
    if (value) forwarded.set(name, value);
  }
  for (const [name, value] of Object.entries(options.headers ?? {})) {
    forwarded.set(name, value);
  }

  return new Request(new URL(path, env.NEXT_PUBLIC_APP_URL), { headers: forwarded });
}
