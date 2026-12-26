import 'server-only';

import { NextResponse } from 'next/server';

import { PRIVATE_EVENT_STREAM_CACHE_CONTROL } from '@/server/http/private-response';

/** A private server-sent event response that proxies pass on without buffering. */
export function eventStreamResponse(
  body: ReadableStream<Uint8Array>,
  requestId?: string
): NextResponse {
  return new NextResponse(body, {
    headers: {
      'cache-control': PRIVATE_EVENT_STREAM_CACHE_CONTROL,
      'content-type': 'text/event-stream',
      vary: 'Cookie',
      'x-accel-buffering': 'no',
      ...(requestId ? { 'x-request-id': requestId } : {}),
    },
  });
}
