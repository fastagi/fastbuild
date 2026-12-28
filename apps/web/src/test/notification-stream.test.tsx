import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { followNotificationStream } from '@/features/notification/hooks/use-notification-stream';
import { useNotificationStatus } from '@/features/notification/hooks/use-notifications';

const status = vi.hoisted(() => vi.fn());
vi.mock('@/features/notification/services/notification-service', () => ({
  notificationService: { status },
}));

class FakeEventSource extends EventTarget {
  static all: FakeEventSource[] = [];
  static get last(): FakeEventSource {
    return FakeEventSource.all[FakeEventSource.all.length - 1];
  }
  static get open(): number {
    return FakeEventSource.all.filter(source => !source.closed).length;
  }
  closed = false;

  constructor(readonly url: string) {
    super();
    FakeEventSource.all.push(this);
  }
  close(): void {
    this.closed = true;
  }
  message(type: string, data: unknown): void {
    this.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) }));
  }
  drop(): void {
    this.dispatchEvent(new Event('error'));
  }
}

let hidden = false;
function setHidden(value: boolean): void {
  hidden = value;
  document.dispatchEvent(new Event('visibilitychange'));
}

describe('notification stream', () => {
  let stop: () => void = () => undefined;
  const onChange = vi.fn();
  const onLiveChange = vi.fn();
  const follow = () => {
    stop = followNotificationStream({ onChange, onLiveChange });
  };

  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(Math, 'random').mockReturnValue(0.5);
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    vi.stubGlobal('EventSource', FakeEventSource);
    FakeEventSource.all = [];
    hidden = false;
    onChange.mockReset();
    onLiveChange.mockReset();
    status.mockReset();
    status.mockResolvedValue({ unread_count: 1 });
  });

  afterEach(() => {
    stop();
    stop = () => undefined;
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('opens one same-origin stream and refreshes once for a burst of events', () => {
    follow();
    expect(FakeEventSource.all).toHaveLength(1);
    expect(FakeEventSource.last.url).toMatch(/\/notification-events$/);
    expect(onLiveChange).not.toHaveBeenCalled();

    FakeEventSource.last.message('snapshot', { unread_count: 1 });
    expect(onLiveChange).toHaveBeenLastCalledWith(true);
    FakeEventSource.last.message('changed', { type: 'created', notification_id: 7 });
    FakeEventSource.last.message('changed', { type: 'added_by_a_newer_api' });
    expect(onChange).not.toHaveBeenCalled();
    vi.advanceTimersByTime(250);
    expect(onChange).toHaveBeenCalledTimes(1);

    FakeEventSource.last.message('changed', { type: 'updated', notification_id: 7 });
    vi.advanceTimersByTime(250);
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it('reconnects soon after a healthy stream reaches its maximum duration', () => {
    follow();
    FakeEventSource.last.message('snapshot', { unread_count: 1 });
    vi.advanceTimersByTime(14 * 60_000);
    FakeEventSource.last.drop();
    expect(onLiveChange).toHaveBeenLastCalledWith(false);
    expect(FakeEventSource.open).toBe(0);

    vi.advanceTimersByTime(1_500);
    expect(FakeEventSource.all).toHaveLength(2);
    expect(FakeEventSource.open).toBe(1);
  });

  it('backs off exponentially while the stream is unavailable', () => {
    follow();
    // Half of the jitter range: 75% of 5 s, 10 s, 20 s, and so on up to 5 minutes.
    for (const delay of [3_750, 7_500, 15_000, 30_000, 60_000, 120_000, 225_000, 225_000]) {
      const attempts = FakeEventSource.all.length;
      FakeEventSource.last.drop();
      vi.advanceTimersByTime(delay - 1);
      expect(FakeEventSource.all).toHaveLength(attempts);
      vi.advanceTimersByTime(1);
      expect(FakeEventSource.all).toHaveLength(attempts + 1);
    }
    expect(onLiveChange).not.toHaveBeenCalledWith(true);
  });

  it('counts a stream that dies right after its snapshot as a failure', () => {
    follow();
    for (const delay of [3_750, 7_500]) {
      FakeEventSource.last.message('snapshot', { unread_count: 1 });
      FakeEventSource.last.drop();
      const attempts = FakeEventSource.all.length;
      vi.advanceTimersByTime(delay - 1);
      expect(FakeEventSource.all).toHaveLength(attempts);
      vi.advanceTimersByTime(1);
      expect(FakeEventSource.all).toHaveLength(attempts + 1);
    }
  });

  it('refreshes when the API ends the stream, so a revoked session is noticed', () => {
    follow();
    FakeEventSource.last.message('snapshot', { unread_count: 1 });
    vi.advanceTimersByTime(60_000);
    onChange.mockReset();
    FakeEventSource.last.message('error', { error_code: 'AUTH.UNAUTHORIZED' });
    expect(FakeEventSource.open).toBe(0);
    vi.advanceTimersByTime(250);
    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it('holds no connection while the tab is hidden', () => {
    hidden = true;
    follow();
    expect(FakeEventSource.all).toHaveLength(0);

    setHidden(false);
    expect(FakeEventSource.open).toBe(1);
    FakeEventSource.last.message('snapshot', { unread_count: 1 });

    setHidden(true);
    expect(FakeEventSource.open).toBe(0);
    expect(onLiveChange).toHaveBeenLastCalledWith(false);
    vi.advanceTimersByTime(60 * 60_000);
    expect(FakeEventSource.open).toBe(0);

    setHidden(false);
    expect(FakeEventSource.open).toBe(1);
  });

  it('keeps the backoff when the tab is shown again', () => {
    follow();
    FakeEventSource.last.drop();
    setHidden(true);
    setHidden(false);
    setHidden(false);
    expect(FakeEventSource.all).toHaveLength(1);
    vi.advanceTimersByTime(3_750);
    expect(FakeEventSource.all).toHaveLength(2);
  });

  it('stops for good', () => {
    follow();
    FakeEventSource.last.message('snapshot', { unread_count: 1 });
    stop();
    expect(FakeEventSource.open).toBe(0);
    setHidden(false);
    vi.advanceTimersByTime(60 * 60_000);
    expect(FakeEventSource.all).toHaveLength(1);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('does nothing without EventSource', () => {
    vi.stubGlobal('EventSource', undefined);
    follow();
    expect(onLiveChange).not.toHaveBeenCalled();
  });

  it('polls every minute without a stream and rarely with one', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { unmount } = renderHook(() => useNotificationStatus(), { wrapper });
    const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    await advance(0);
    expect(status).toHaveBeenCalledTimes(1);
    await advance(60_000);
    expect(status).toHaveBeenCalledTimes(2);

    act(() => FakeEventSource.last.message('snapshot', { unread_count: 2 }));
    await advance(250);
    expect(status).toHaveBeenCalledTimes(3);
    await advance(4 * 60_000);
    expect(status).toHaveBeenCalledTimes(3);
    act(() => FakeEventSource.last.message('changed', { type: 'created', notification_id: 9 }));
    await advance(250);
    expect(status).toHaveBeenCalledTimes(4);

    act(() => FakeEventSource.last.drop());
    await advance(60_000);
    expect(status).toHaveBeenCalledTimes(5);

    unmount();
    expect(FakeEventSource.open).toBe(0);
    client.clear();
  });
});
