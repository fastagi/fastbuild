import 'server-only';

import type { AuthUser } from '@/features/auth/types';
import { mockNotificationStore } from '@/features/notification/server/mock-notification-store';

const keepAliveMs = 15_000;
const maxDurationMs = 14 * 60_000;

/** The development counterpart of the API's notification stream: same events, one process. */
export function mockNotificationEvents(
  user: AuthUser,
  signal: AbortSignal
): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder();
  let stop: () => void = () => undefined;

  return new ReadableStream<Uint8Array>({
    start(controller) {
      const send = (event: string, data: unknown) =>
        controller.enqueue(encoder.encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
      const unsubscribe = mockNotificationStore.subscribe(user, change => send('changed', change));
      const keepAlive = setInterval(
        () => controller.enqueue(encoder.encode(': keep-alive\n\n')),
        keepAliveMs
      );
      const end = () => {
        stop();
        controller.close();
      };
      const lifetime = setTimeout(end, maxDurationMs);
      stop = () => {
        unsubscribe();
        clearInterval(keepAlive);
        clearTimeout(lifetime);
        signal.removeEventListener('abort', end);
      };
      send('snapshot', mockNotificationStore.status(user));
      if (signal.aborted) end();
      else signal.addEventListener('abort', end);
    },
    cancel() {
      stop();
    },
  });
}
