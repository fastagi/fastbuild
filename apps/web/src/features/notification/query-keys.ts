/**
 * Query keys shared by the client hooks and the server prefetch. This module has no
 * `use client` directive so a Server Component reads the real key instead of a client reference.
 */
export const notificationKeys = {
  all: ['notifications'] as const,
  list: () => [...notificationKeys.all, 'list'] as const,
  status: () => [...notificationKeys.all, 'status'] as const,
  preference: () => [...notificationKeys.all, 'preference'] as const,
};
