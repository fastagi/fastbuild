'use client';

import { useEffect, useRef, useState } from 'react';

import { env } from '@/config/env';

/** A burst of events, such as a bulk import, causes one refresh per window. */
const refreshWindowMs = 250;
/** A connection that lasted this long was healthy; losing it is not counted as a failure. */
const healthyConnectionMs = 30_000;
const healthyReconnectSpreadMs = 3_000;
const firstRetryMs = 5_000;
const maxRetryMs = 5 * 60_000;

interface NotificationStreamHandlers {
  /** The notifications changed, or may have changed while no stream was open. */
  onChange: () => void;
  /** Whether changes currently arrive through the stream. */
  onLiveChange: (live: boolean) => void;
}

/**
 * Follow the signed-in user's notification stream until the returned function is called.
 *
 * Reconnecting is done here rather than by EventSource, which gives up after an HTTP error and
 * otherwise retries at a fixed interval. A hidden tab holds no connection.
 */
export function followNotificationStream({
  onChange,
  onLiveChange,
}: NotificationStreamHandlers): () => void {
  if (typeof EventSource === 'undefined') return () => undefined;

  let source: EventSource | undefined;
  let openedAt = 0;
  let failures = 0;
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  let refreshTimer: ReturnType<typeof setTimeout> | undefined;

  const refresh = () => {
    refreshTimer ??= setTimeout(() => {
      refreshTimer = undefined;
      onChange();
    }, refreshWindowMs);
  };

  const disconnect = () => {
    clearTimeout(reconnectTimer);
    reconnectTimer = undefined;
    if (!source) return;
    source.close();
    source = undefined;
    onLiveChange(false);
  };

  const connect = () => {
    openedAt = 0;
    source = new EventSource(`${env.NEXT_PUBLIC_API_URL.replace(/\/+$/, '')}/notification-events`);
    // The first event of every connection, and proof that nothing on the way buffers the stream.
    source.addEventListener('snapshot', () => {
      openedAt ||= Date.now();
      onLiveChange(true);
      refresh();
    });
    source.addEventListener('changed', refresh);
    // Both a lost connection and the API's own terminal `error` event arrive here.
    source.addEventListener('error', event => {
      const healthy = openedAt > 0 && Date.now() - openedAt >= healthyConnectionMs;
      failures = healthy ? 0 : failures + 1;
      disconnect();
      // The API ended the stream, for example because the session was revoked. An ordinary request
      // finds out and takes the usual sign-in path.
      if ('data' in event) refresh();
      scheduleReconnect();
    });
  };

  const scheduleReconnect = () => {
    if (document.hidden) return;
    reconnectTimer = setTimeout(connect, reconnectDelay(failures));
  };

  const onVisibilityChange = () => {
    if (document.hidden) disconnect();
    else if (!source && reconnectTimer === undefined) {
      // Showing the tab repeatedly must not get around the backoff.
      if (failures > 0) scheduleReconnect();
      else connect();
    }
  };

  document.addEventListener('visibilitychange', onVisibilityChange);
  if (!document.hidden) connect();
  return () => {
    document.removeEventListener('visibilitychange', onVisibilityChange);
    disconnect();
    clearTimeout(refreshTimer);
  };
}

function reconnectDelay(failures: number): number {
  if (failures === 0) return Math.random() * healthyReconnectSpreadMs;
  const ceiling = Math.min(firstRetryMs * 2 ** (failures - 1), maxRetryMs);
  return ceiling * (0.5 + Math.random() / 2);
}

/** Returns whether changes arrive through the stream. Each mounted caller opens one connection. */
export function useNotificationStream(onChange: () => void): boolean {
  const [live, setLive] = useState(false);
  const latestOnChange = useRef(onChange);
  useEffect(() => {
    latestOnChange.current = onChange;
  });
  useEffect(
    () =>
      followNotificationStream({
        onChange: () => latestOnChange.current(),
        onLiveChange: setLive,
      }),
    []
  );
  return live;
}
