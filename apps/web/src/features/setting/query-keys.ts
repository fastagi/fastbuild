/**
 * Query keys shared by the client hooks and the server prefetch. This module has no
 * `use client` directive so a Server Component reads the real key instead of a client reference.
 */
export const settingKeys = {
  all: ['settings'] as const,
  user: () => [...settingKeys.all, 'user'] as const,
  organization: (organizationId: number) =>
    [...settingKeys.all, 'organization', organizationId] as const,
};
