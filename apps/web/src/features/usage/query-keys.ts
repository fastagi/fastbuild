/**
 * Query keys shared by the client hooks and the server prefetch. This module has no
 * `use client` directive so a Server Component reads the real key instead of a client reference.
 */
export const usageKeys = {
  all: ['usage'] as const,
  user: () => [...usageKeys.all, 'user'] as const,
  organization: (organizationId: number) =>
    [...usageKeys.all, 'organization', organizationId] as const,
};
