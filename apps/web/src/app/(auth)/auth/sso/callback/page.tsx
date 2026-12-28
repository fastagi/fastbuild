import type { Metadata } from 'next';

import { SsoCallback } from '@/features/auth/components/sso-callback';
import { readSsoFlow } from '@/features/auth/server/sso-flow';

export const metadata: Metadata = {
  robots: { index: false, follow: false },
  referrer: 'no-referrer',
};

interface SsoCallbackPageProps {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

/**
 * Where every sign-in provider returns the browser. It learns the purpose from the cookie of the
 * browser that started the flow, never from the address.
 */
export default async function SsoCallbackPage({ searchParams }: SsoCallbackPageProps) {
  const [parameters, flow] = await Promise.all([searchParams, readSsoFlow()]);
  const single = (name: string) => {
    const value = parameters[name];
    return typeof value === 'string' && value ? value : null;
  };
  const state = single('state');
  const matching = flow && flow.state === state ? flow : null;

  return (
    <SsoCallback
      purpose={matching?.purpose ?? null}
      returnUrl={matching?.returnUrl ?? null}
      code={single('code')}
      state={state}
      providerError={single('error')}
    />
  );
}
