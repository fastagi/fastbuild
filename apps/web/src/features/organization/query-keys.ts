/**
 * Query keys shared by the client hooks and the server prefetch. This module has no
 * `use client` directive so a Server Component reads the real key instead of a client reference.
 */
export const organizationKeys = {
  all: ['organizations'] as const,
  list: () => [...organizationKeys.all, 'list'] as const,
  detail: (organizationId: number) =>
    [...organizationKeys.all, 'detail', organizationId] as const,
  context: (organizationId: number) =>
    [...organizationKeys.all, 'context', organizationId] as const,
  members: (organizationId: number) =>
    [...organizationKeys.all, 'members', organizationId] as const,
  invitations: (organizationId: number) =>
    [...organizationKeys.all, 'invitations', organizationId] as const,
};
